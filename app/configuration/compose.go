package configuration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.qbee.io/agent/app/utils"
)

// Compose controls docker compose projects running in the system.
type Compose struct {
	// Name of the project.
	Name string `json:"name"`

	// File to the docker-compose file.
	File string `json:"file"`

	// ComposeContent is the content any build context (tarball) that is needed for the compose file.
	// NB: It is not recommend using build context in production environments as it will not create
	// immutable deployments. Use it only for development purposes.
	Context string `json:"context,omitempty"`

	// PreCondition is a shell command that needs to be true before starting the container.
	PreCondition string `json:"pre_condition,omitempty"`

	// SkipRestart skips the restart of containers which are not running (e.g. exited or created)
	// and the re-creation of missing containers.
	// Configuration drift (changed or orphaned containers) is still corrected.
	SkipRestart bool `json:"skip_restart,omitempty"`

	// Parameters are the parameters that can be used in the compose file.
	Parameters []TemplateParameter `json:"parameters,omitempty"`

	// UseContext defines if build context should be used.
	UseContext bool `json:"use_context,omitempty"`

	// Recreate defines which containers are recreated when the project is applied:
	//  - "force" (default): all containers are recreated (docker compose up --force-recreate).
	//  - "changed": only containers whose configuration or image changed are recreated.
	Recreate string `json:"recreate,omitempty"`
}

const composeFile = "compose.yml"
const composeResolvedFile = "compose.resolved.json"
const composeContext = "context"
const dockerComposeTimeout = "60"

// Recreate policies accepted by Compose.Recreate.
const (
	composeRecreateForce   = "force"
	composeRecreateChanged = "changed"
)

// validate checks that the project options are valid.
func (c Compose) validate() error {
	switch c.Recreate {
	case "", composeRecreateForce, composeRecreateChanged:
		return nil
	default:
		return fmt.Errorf("unsupported recreate policy %q (supported: %s, %s)",
			c.Recreate, composeRecreateForce, composeRecreateChanged)
	}
}

const composeStateFile = "compose.state.json"

// Detecting drift
//
// After deploying a project, the agent records the state docker compose deployed it in (composeDeployedState):
// the checksum of the resolved compose file it was deployed from, and the containers of each service with their
// config hash labels (com.docker.compose.config-hash). On later runs, the project is re-applied when:
//   - the resolved compose file changed, e.g. a changed env_file or variable (see resolve)
//   - a container has a different config hash label, i.e. it was recreated with a different configuration
//     outside the agent
//   - a container belongs to a service that wasn't deployed (orphan)
//   - a service has a different number of containers, e.g. a container was removed
//   - a container is not running
//
// Containers of services in inactive profiles (e.g. started manually with --profile) are not part of the deployed
// project, so they are ignored (see projectContainers).
//
// The config hash labels are compared with the labels docker compose set when deploying the project, rather than
// with `docker compose config --hash`, as that hash can't be reproduced reliably: it ignores env_file on docker
// compose v2.22.0 - v5.4.x (docker/compose#14001), and docker compose changes the configuration of many services
// before calculating the label (e.g. references to other services, image volumes, providers, models). Comparing
// the labels with themselves only relies on a container's labels not changing while the container exists.
//
// Projects without a recorded state are handled by compareWithoutDeployedState: containers deployed by earlier
// versions of the agent are adopted, other projects are re-applied.

// resolve renders the downloaded compose file into composeResolvedFile and returns the checksum of the result.
//
// composeResolvedFile is the file deployed by upCommand. It's the output of `docker compose config`, which has
// variables interpolated and env_file contents merged into the service environment. A change to any of these
// therefore changes the checksum, even if the downloaded compose file didn't change.
//
// Services of all profiles are included, with their profiles. Otherwise, services in inactive profiles would be
// missing from the resolved file, and `up --remove-orphans` would remove their containers (e.g. started manually
// with --profile), which isn't done when deploying the downloaded compose file. Which profiles are active is still
// decided by `up` (COMPOSE_PROFILES).
func (c Compose) resolve(ctx context.Context, service *Service) (string, error) {
	resolved, err := c.writeResolvedFile(ctx, service)
	if err != nil {
		return "", err
	}

	checksum := sha256.Sum256(resolved)

	return hex.EncodeToString(checksum[:]), nil
}

// writeResolvedFile writes the output of `docker compose config` for the downloaded compose file to
// composeResolvedFile and returns it.
func (c Compose) writeResolvedFile(ctx context.Context, service *Service) ([]byte, error) {
	cmd := append(c.baseCommand(service, composeFile), "--profile", "*", "config", "--format", "json")

	resolved, err := utils.RunCommand(ctx, cmd)
	if err != nil {
		return nil, err
	}

	resolvedPath := filepath.Join(c.getProjectDirectory(service), composeResolvedFile)

	// avoid unnecessary writes when nothing has changed
	current, err := os.ReadFile(resolvedPath)
	if err == nil && bytes.Equal(current, resolved) {
		return resolved, nil
	}

	// the resolved file may contain secrets from env_file, so it's only readable by the agent
	if err := writeFileAnchored(resolvedPath, resolved, 0700, 0600); err != nil {
		return nil, err
	}

	return resolved, nil
}

// composeDeployedState is the state of a compose project after it was deployed by the agent.
type composeDeployedState struct {
	// ResolvedChecksum is the checksum of the resolved compose file the project was deployed from (see resolve).
	// It's empty while a deployment is in progress, so that a failed deployment is retried.
	ResolvedChecksum string `json:"resolved_checksum"`

	// Services contains the deployed containers of each service. Services without containers are not included.
	Services map[string]composeDeployedService `json:"services"`
}

// composeDeployedService contains the deployed containers of a compose service.
type composeDeployedService struct {
	// ConfigHashes contains the distinct config hash labels of the containers (usually one).
	ConfigHashes []string `json:"config_hashes"`

	// Containers is the number of containers.
	Containers int `json:"containers"`
}

// newComposeDeployedState returns the deployed state of a project with the given containers.
func newComposeDeployedState(resolvedChecksum string, containers []composeContainer) *composeDeployedState {
	state := &composeDeployedState{
		ResolvedChecksum: resolvedChecksum,
		Services:         make(map[string]composeDeployedService),
	}

	for _, container := range containers {
		// containers started with `docker compose run` are not part of the deployed project
		if container.OneOff {
			continue
		}

		deployedService := state.Services[container.Service]
		deployedService.Containers++

		if !slices.Contains(deployedService.ConfigHashes, container.ConfigHash) {
			deployedService.ConfigHashes = append(deployedService.ConfigHashes, container.ConfigHash)
			slices.Sort(deployedService.ConfigHashes)
		}

		state.Services[container.Service] = deployedService
	}

	return state
}

// deployedStatePath returns the path of the file the deployed state of the project is recorded in.
func (c Compose) deployedStatePath(service *Service) string {
	return filepath.Join(c.getProjectDirectory(service), composeStateFile)
}

// loadDeployedState returns the recorded state of the project, or nil if no state was recorded (i.e. the project
// wasn't deployed by this version of the agent). A state which can't be parsed is returned as an empty state, so
// that the project is re-applied.
func (c Compose) loadDeployedState(service *Service) (*composeDeployedState, error) {
	data, err := os.ReadFile(c.deployedStatePath(service))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	state := new(composeDeployedState)
	if err := json.Unmarshal(data, state); err != nil {
		return &composeDeployedState{}, nil
	}

	return state, nil
}

// saveDeployedState records the deployed state of the project.
func (c Compose) saveDeployedState(service *Service, state *composeDeployedState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}

	return writeFileAnchored(c.deployedStatePath(service), data, 0700, 0600)
}

// recordPendingDeployment records an empty state until the deployment completes, so that a recorded state always
// means the last deployment succeeded. Usually the previous state would also detect a failed deployment (its
// checksum or containers no longer match), but not when there is no previous state:
//   - after an agent upgrade, the containers deployed by the earlier agent would be adopted with the new checksum,
//     and the changed configuration would never be applied
//   - with skip_restart, a project without containers is not seen as drift, and would never be deployed
func (c Compose) recordPendingDeployment(service *Service) error {
	return c.saveDeployedState(service, &composeDeployedState{})
}

// recordDeployedState records the current containers of the project as its deployed state.
func (c Compose) recordDeployedState(ctx context.Context, service *Service, resolvedChecksum string) error {
	containers, err := c.projectContainers(ctx, service)
	if err != nil {
		return err
	}

	return c.saveDeployedState(service, newComposeDeployedState(resolvedChecksum, containers))
}

// Labels set by docker compose on containers it manages (all present since docker compose v2.0.0).
const (
	composeProjectLabel    = "com.docker.compose.project"
	composeServiceLabel    = "com.docker.compose.service"
	composeConfigHashLabel = "com.docker.compose.config-hash"
	composeOneOffLabel     = "com.docker.compose.oneoff"
	composeConfigFiles     = "com.docker.compose.project.config_files"
)

// composeContainer is a container belonging to a compose project.
type composeContainer struct {
	Name       string
	Service    string
	ConfigHash string
	OneOff     bool

	// ConfigFiles are the compose files the container was deployed from (comma separated).
	ConfigFiles string

	State  string
	Status string
}

// composeContainerFormat is the docker ps format used to list compose containers (tab separated fields).
var composeContainerFormat = strings.Join([]string{
	"{{.Names}}",
	fmt.Sprintf(`{{.Label "%s"}}`, composeServiceLabel),
	fmt.Sprintf(`{{.Label "%s"}}`, composeConfigHashLabel),
	fmt.Sprintf(`{{.Label "%s"}}`, composeOneOffLabel),
	fmt.Sprintf(`{{.Label "%s"}}`, composeConfigFiles),
	"{{.State}}",
	"{{.Status}}",
}, "\t")

// listContainers returns all containers (in any state) belonging to the compose project.
func (c Compose) listContainers(ctx context.Context) ([]composeContainer, error) {
	cmd := []string{
		"docker",
		"ps",
		"--all",
		"--no-trunc",
		"--filter",
		fmt.Sprintf("label=%s=%s", composeProjectLabel, c.Name),
		"--format",
		composeContainerFormat,
	}

	output, err := utils.RunCommand(ctx, cmd)
	if err != nil {
		return nil, err
	}

	return parseComposeContainers(string(output))
}

// projectContainers returns the containers belonging to the deployed project, i.e. all containers of the project
// except those of services in inactive profiles.
func (c Compose) projectContainers(ctx context.Context, service *Service) ([]composeContainer, error) {
	containers, err := c.listContainers(ctx)
	if err != nil {
		return nil, err
	}

	resolved, err := os.ReadFile(filepath.Join(c.getProjectDirectory(service), composeResolvedFile))
	if err != nil {
		return nil, err
	}

	inactive, err := inactiveServices(resolved, os.Getenv("COMPOSE_PROFILES"))
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(containers, func(container composeContainer) bool {
		return slices.Contains(inactive, container.Service)
	}), nil
}

// inactiveServices returns the services of the resolved compose file which are only in profiles that are not
// active. activeProfiles is a comma separated list of profiles (COMPOSE_PROFILES), where "*" activates all.
func inactiveServices(resolved []byte, activeProfiles string) ([]string, error) {
	var project struct {
		Services map[string]struct {
			Profiles []string `json:"profiles"`
		} `json:"services"`
	}

	if err := json.Unmarshal(resolved, &project); err != nil {
		return nil, fmt.Errorf("cannot parse resolved compose file: %w", err)
	}

	active := strings.Split(activeProfiles, ",")
	if slices.Contains(active, "*") {
		return nil, nil
	}

	inactive := make([]string, 0)
	for name, composeService := range project.Services {
		if len(composeService.Profiles) == 0 {
			continue
		}

		if !slices.ContainsFunc(composeService.Profiles, func(profile string) bool {
			return slices.Contains(active, profile)
		}) {
			inactive = append(inactive, name)
		}
	}

	slices.Sort(inactive)

	return inactive, nil
}

// parseComposeContainers parses output of docker ps using composeContainerFormat.
func parseComposeContainers(output string) ([]composeContainer, error) {
	containers := make([]composeContainer, 0)

	for line := range strings.SplitSeq(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}

		fields := strings.Split(line, "\t")
		if len(fields) != 7 {
			return nil, fmt.Errorf("unexpected container listing output: %q", line)
		}

		containers = append(containers, composeContainer{
			Name:        fields[0],
			Service:     fields[1],
			ConfigHash:  fields[2],
			OneOff:      strings.EqualFold(fields[3], "true"),
			ConfigFiles: fields[4],
			State:       strings.ToLower(fields[5]),
			Status:      fields[6],
		})
	}

	return containers, nil
}

// detectDrift compares the recorded state of the project with the containers present in the system.
// It returns a human-readable list of differences, which is empty when the project is in the deployed state.
func (c Compose) detectDrift(ctx context.Context, service *Service, resolvedChecksum string) ([]string, error) {
	containers, err := c.projectContainers(ctx, service)
	if err != nil {
		return nil, err
	}

	deployed, err := c.loadDeployedState(service)
	if err != nil {
		return nil, err
	}

	if deployed == nil {
		return c.compareWithoutDeployedState(service, resolvedChecksum, containers)
	}

	return c.compareState(resolvedChecksum, deployed, containers), nil
}

// compareWithoutDeployedState handles a project without a recorded state, which is either deployed by an earlier
// version of the agent, not deployed at all, or its recorded state was lost (e.g. a power loss before the state file
// was written to disk). It returns a human-readable list of differences, like compareState.
func (c Compose) compareWithoutDeployedState(
	service *Service,
	resolvedChecksum string,
	containers []composeContainer,
) ([]string, error) {
	deployedContainers := slices.DeleteFunc(slices.Clone(containers), func(container composeContainer) bool {
		return container.OneOff
	})

	if len(deployedContainers) == 0 {
		// missing containers are not created with SkipRestart, just like stopped containers are not restarted
		if c.SkipRestart {
			return []string{}, nil
		}

		return []string{"project is not deployed"}, nil
	}

	// Containers deployed by this version of the agent (from the resolved compose file) can't be trusted without a
	// recorded state, as the deployment may not have completed.
	if !c.deployedByEarlierAgent(service, deployedContainers) {
		return []string{"no deployed state is recorded for the project"}, nil
	}

	// Earlier versions of the agent didn't record the deployed state. Their containers are adopted as they are, so
	// that upgrading the agent doesn't re-apply all projects. They are still checked for their state (e.g. stopped).
	deployed := newComposeDeployedState(resolvedChecksum, containers)
	if err := c.saveDeployedState(service, deployed); err != nil {
		return nil, err
	}

	return c.compareState(resolvedChecksum, deployed, containers), nil
}

// deployedByEarlierAgent returns whether all containers were deployed from the downloaded compose file, as
// earlier versions of the agent did, instead of from the resolved compose file.
func (c Compose) deployedByEarlierAgent(service *Service, containers []composeContainer) bool {
	downloadedFile := filepath.Join(c.getProjectDirectory(service), composeFile)

	for _, container := range containers {
		if container.ConfigFiles != downloadedFile {
			return false
		}
	}

	return true
}

// compareState returns a human-readable list of differences between the deployed state and the containers.
func (c Compose) compareState(
	resolvedChecksum string,
	deployed *composeDeployedState,
	containers []composeContainer,
) []string {
	drift := make([]string, 0)

	switch deployed.ResolvedChecksum {
	case resolvedChecksum:
	case "":
		drift = append(drift, "the last deployment of the project didn't complete")
	default:
		drift = append(drift, "compose configuration changed since the project was deployed")
	}

	containerCount := make(map[string]int)

	for _, container := range containers {
		// containers started with `docker compose run` are not part of the deployed project
		if container.OneOff {
			continue
		}

		containerCount[container.Service]++

		if difference := c.compareContainer(deployed, container); difference != "" {
			drift = append(drift, difference)
		}
	}

	// missing containers are not re-created with SkipRestart, just like stopped containers are not restarted
	if c.SkipRestart {
		return drift
	}

	// detects removed containers
	for _, serviceName := range slices.Sorted(maps.Keys(deployed.Services)) {
		count, deployedCount := containerCount[serviceName], deployed.Services[serviceName].Containers
		if count != deployedCount {
			drift = append(drift, fmt.Sprintf("service %s has %d of %d containers", serviceName, count, deployedCount))
		}
	}

	return drift
}

// compareContainer returns how the container differs from the deployed state, or an empty string if it doesn't.
func (c Compose) compareContainer(deployed *composeDeployedState, container composeContainer) string {
	deployedService, ok := deployed.Services[container.Service]
	if !ok {
		return fmt.Sprintf("container %s belongs to service %s, which was not deployed", container.Name, container.Service)
	}

	if !slices.Contains(deployedService.ConfigHashes, container.ConfigHash) {
		return fmt.Sprintf("container %s of service %s has a different configuration than deployed",
			container.Name, container.Service)
	}

	// configuration drift is corrected, but containers are left in the state they are in
	if c.SkipRestart {
		return ""
	}

	switch container.State {
	case "running", "restarting":
		return ""
	case "paused":
		// Paused containers were paused deliberately (docker pause), so they are left alone. Re-applying the project
		// wouldn't unpause them either: `up` fails on paused containers, or recreates them with --force-recreate.
		return ""
	default:
		return fmt.Sprintf("container %s is not running (%s)", container.Name, container.Status)
	}
}
