package configuration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// baseCommand returns the docker compose command prefix for the project, using the given compose file
// (relative to the project directory).
func (c Compose) baseCommand(service *Service, file string) []string {
	return []string{
		"docker",
		"compose",
		"--project-name",
		c.Name,
		"--project-directory",
		filepath.Join(c.getProjectDirectory(service), composeContext),
		"--file",
		filepath.Join(c.getProjectDirectory(service), file),
	}
}

// upCommand returns the command which brings the project into the desired state.
func (c Compose) upCommand(service *Service) []string {
	cmd := append(c.baseCommand(service, composeFile),
		"up",
		"--build",
		"--remove-orphans",
		"--wait",
		"--timeout",
		dockerComposeTimeout,
		"--timestamps",
	)

	if c.Recreate != composeRecreateChanged {
		cmd = append(cmd, "--force-recreate")
	}

	return cmd
}

// Detecting drift
//
// After deploying a project, the agent records the state docker compose deployed it in (composeDeployedState):
// the checksum of the resolved configuration it was deployed with, and the containers of each service with their
// config hash labels (com.docker.compose.config-hash). On later runs, the project is re-applied when:
//   - the resolved configuration changed, e.g. a changed env_file or variable (see resolve)
//   - a container has a different config hash label, i.e. it was recreated with a different configuration
//     outside the agent
//   - a container belongs to a service that wasn't deployed (orphan)
//   - a service has a different number of containers, e.g. a container was removed (not with skip_restart)
//   - a container is not running (not with skip_restart)
//
// The config hash labels are compared with the labels docker compose set when deploying the project, rather than
// with `docker compose config --hash`, as that hash can't be reproduced reliably: it ignores env_file on docker
// compose v2.22.0 - v5.4.x (docker/compose#14001), and docker compose changes the configuration of many services
// before calculating the label (e.g. references to other services, image volumes, providers, models). Comparing
// the labels with themselves only relies on a container's labels not changing while the container exists.
//
// Projects without a recorded state are handled by compareWithRecordedState: containers deployed from the downloaded
// compose file (e.g. by earlier versions of the agent) are adopted, other projects are applied.
//
// Containers started with `docker compose run` (one-off containers) are not part of the deployed project, and are
// ignored (see listContainers).

// resolve returns the checksum of the resolved configuration of the downloaded compose file.
//
// The resolved configuration is the output of `docker compose config`, which has variables interpolated and env_file
// contents merged into the service environment. A change to any of these therefore changes the checksum, even if the
// downloaded compose file didn't change. The output is only used for the checksum: it may contain secrets from
// env_file, so it isn't written to disk, and the project is deployed from the downloaded compose file (see
// upCommand). If an env_file changes between resolving and deploying the project, the next run re-applies it.
//
// The output of docker compose is not included in errors: it can contain values from env_file (e.g. a value with an
// unterminated quote is repeated in the error), which may be secrets.
func (c Compose) resolve(ctx context.Context, service *Service) (string, error) {
	cmd := append(c.baseCommand(service, composeFile), "config", "--format", "json")

	output, err := utils.NewCommand(ctx, cmd).Output()
	if err != nil {
		// exec.ExitError doesn't include the output of the command in its message
		return "", fmt.Errorf("docker compose config failed (run it on the device for details): %w", err)
	}

	return resolvedChecksum(output), nil
}

// resolvedChecksum returns the checksum of the output of `docker compose config`.
//
// The checksum is taken over a canonical form of the output (see canonicalJSON), as docker compose versions order the
// keys differently. Otherwise, upgrading docker compose would change the checksum, and re-apply the project, even
// when the configuration is the same. Docker compose v2.25.0 renders YAML even with `--format json`, so output which
// isn't JSON is used as it is. It's still the same on every run, so only an upgrade from that version re-applies the
// project once.
func resolvedChecksum(output []byte) string {
	resolved, err := canonicalJSON(output)
	if err != nil {
		resolved = output
	}

	checksum := sha256.Sum256(resolved)

	return hex.EncodeToString(checksum[:])
}

// canonicalJSON returns the JSON document in a canonical form: object keys sorted, without insignificant whitespace.
// Numbers are kept as they are (not converted to floating point).
func canonicalJSON(data []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}

	// the input must end after the document (decoder.More doesn't detect a trailing ']' or '}')
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after JSON document")
	}

	// encoding/json sorts the keys of maps
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(document); err != nil {
		return nil, err
	}

	return bytes.TrimSuffix(canonical.Bytes(), []byte("\n")), nil
}

// composeDeployedState is the state of a compose project after it was deployed by the agent.
type composeDeployedState struct {
	// ResolvedChecksum is the checksum of the resolved configuration the project was deployed with (see resolve).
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
// wasn't deployed by this version of the agent, or its state file was removed). A state which can't be parsed is returned as
// an empty state, so that the project is re-applied.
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

	return writeFileAtomic(c.deployedStatePath(service), data, 0700, 0600)
}

// recordPendingDeployment records an empty state until the deployment completes, so that a recorded state always
// means the last deployment succeeded. Usually the previous state would also detect a failed deployment (its
// checksum or containers no longer match), but not when there is no previous state:
//   - the containers deployed from the compose file (e.g. by an earlier agent, or partially by the failed deployment)
//     would be adopted with the new checksum, and the changed configuration would never be applied
//   - with skip_restart, a project without containers is not seen as drift, and would never be deployed
func (c Compose) recordPendingDeployment(service *Service) error {
	return c.saveDeployedState(service, &composeDeployedState{})
}

// recordDeployedState records the current containers of the project as its deployed state.
func (c Compose) recordDeployedState(ctx context.Context, service *Service, resolvedChecksum string) error {
	containers, err := c.listContainers(ctx)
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

	// composeJobLabel marks containers of scheduled jobs (docker compose v5.8+). They are labeled as regular (not
	// one-off) containers of a service named after the job, which isn't a service of the project.
	composeJobLabel = "com.docker.job.id"
)

// composeContainer is a container belonging to a compose project.
type composeContainer struct {
	Name       string
	Service    string
	ConfigHash string

	// ConfigFiles are the compose files the container was deployed from (comma separated).
	ConfigFiles string

	// State is the state of the container (e.g. running, exited), with the exit code of its last run.
	State    string
	ExitCode int

	// job is set for containers of scheduled jobs, which aren't part of the deployed project.
	job bool
}

// status describes the state of the container, e.g. "exited with code 137".
func (c composeContainer) status() string {
	if c.State == "exited" {
		return fmt.Sprintf("exited with code %d", c.ExitCode)
	}

	return c.State
}

// UnmarshalJSON reads the container from the output of `docker inspect`, which podman (e.g. as the docker command)
// produces in the same format.
func (c *composeContainer) UnmarshalJSON(data []byte) error {
	var inspection struct {
		Name   string `json:"Name"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		State struct {
			Status   string `json:"Status"`
			ExitCode int    `json:"ExitCode"`
		} `json:"State"`
	}

	if err := json.Unmarshal(data, &inspection); err != nil {
		return err
	}

	labels := inspection.Config.Labels

	*c = composeContainer{
		// docker prefixes container names with a slash, podman doesn't
		Name:        strings.TrimPrefix(inspection.Name, "/"),
		Service:     labels[composeServiceLabel],
		ConfigHash:  labels[composeConfigHashLabel],
		ConfigFiles: labels[composeConfigFiles],
		State:       strings.ToLower(inspection.State.Status),
		ExitCode:    inspection.State.ExitCode,
		job:         labels[composeJobLabel] != "",
	}

	return nil
}

// listContainers returns all containers (in any state) belonging to the compose project, except one-off containers
// (started with `docker compose run`), which are not part of the deployed project.
//
// The containers are read with `docker inspect`, which is plain JSON with the labels as a map, rather than with
// templates for `docker ps --format`. Template fields differ between versions (e.g. .State requires docker 20.10 and
// .Label requires podman 5.0), and the JSON output of `docker ps` has all labels in one comma separated string,
// while label values can contain commas (e.g. composeConfigFiles).
func (c Compose) listContainers(ctx context.Context) ([]composeContainer, error) {
	listCommand := []string{
		"docker",
		"ps",
		"--all",
		"--quiet",
		"--no-trunc",
		"--filter",
		fmt.Sprintf("label=%s=%s", composeProjectLabel, c.Name),
		"--filter",
		fmt.Sprintf("label=%s=False", composeOneOffLabel),
	}

	output, err := utils.RunCommand(ctx, listCommand)
	if err != nil {
		return nil, err
	}

	containerIDs := strings.Fields(string(output))
	if len(containerIDs) == 0 {
		return []composeContainer{}, nil
	}

	output, err = utils.RunCommand(ctx, append([]string{"docker", "inspect", "--type", "container"}, containerIDs...))
	if err != nil {
		return nil, err
	}

	return parseComposeContainers(output)
}

// parseComposeContainers parses the output of `docker inspect` for compose containers (see UnmarshalJSON).
func parseComposeContainers(output []byte) ([]composeContainer, error) {
	inspected := make([]composeContainer, 0)
	if err := json.Unmarshal(output, &inspected); err != nil {
		return nil, fmt.Errorf("cannot parse container inspection: %w", err)
	}

	// containers of scheduled jobs come and go on their own schedule, so they aren't part of the project's state
	containers := make([]composeContainer, 0, len(inspected))
	for _, container := range inspected {
		if !container.job {
			containers = append(containers, container)
		}
	}

	return containers, nil
}

// detectDrift compares the recorded state of the project with the containers present in the system.
// It returns a human-readable list of differences, which is empty when the project is in the deployed state.
func (c Compose) detectDrift(ctx context.Context, service *Service, resolvedChecksum string) ([]string, error) {
	containers, err := c.listContainers(ctx)
	if err != nil {
		return nil, err
	}

	return c.compareWithRecordedState(service, resolvedChecksum, containers)
}

// compareWithRecordedState compares the recorded state of the project with the containers, like detectDrift.
//
// A project without a recorded state is either not deployed, deployed by an earlier version of the agent, or its
// state file was removed. Containers deployed from the downloaded compose file are adopted as the deployed state, so
// that upgrading the agent doesn't re-apply all projects. They are still checked for their state (e.g. stopped).
// Other projects without a state are applied, except projects without containers with skip_restart (see
// missingStateDrift). An interrupted deployment always has a recorded (pending) state (see recordPendingDeployment).
func (c Compose) compareWithRecordedState(
	service *Service,
	resolvedChecksum string,
	containers []composeContainer,
) ([]string, error) {
	deployed, err := c.loadDeployedState(service)
	if err != nil {
		return nil, err
	}

	if deployed == nil {
		if len(containers) == 0 || !c.deployedFromComposeFile(service, containers) {
			return c.missingStateDrift(containers), nil
		}

		deployed = newComposeDeployedState(resolvedChecksum, containers)
		if err := c.saveDeployedState(service, deployed); err != nil {
			return nil, err
		}
	}

	composeFilePath := filepath.Join(c.getProjectDirectory(service), composeFile)

	return c.compareState(composeFilePath, resolvedChecksum, deployed, containers), nil
}

// missingStateDrift returns why a project without a recorded state, which isn't adopted, needs to be applied.
func (c Compose) missingStateDrift(containers []composeContainer) []string {
	if len(containers) == 0 {
		// missing containers are not created with SkipRestart, just like stopped containers are not restarted
		if c.SkipRestart {
			return []string{}
		}

		return []string{"project is not deployed"}
	}

	// the containers were deployed from another compose file (e.g. manually), so they don't match the configuration
	return []string{"no deployed state is recorded for the project"}
}

// deployedFromComposeFile returns whether all containers were deployed from the downloaded compose file.
func (c Compose) deployedFromComposeFile(service *Service, containers []composeContainer) bool {
	downloadedFile := filepath.Join(c.getProjectDirectory(service), composeFile)

	for _, container := range containers {
		if container.ConfigFiles != downloadedFile {
			return false
		}
	}

	return true
}

// compareState returns a human-readable list of differences between the deployed state and the containers.
// composeFilePath is the downloaded compose file, which the agent deploys the project from.
func (c Compose) compareState(
	composeFilePath string,
	resolvedChecksum string,
	deployed *composeDeployedState,
	containers []composeContainer,
) []string {
	drift := make([]string, 0)

	// a pending deployment has no services recorded, so comparing the containers would only list them all
	if deployed.ResolvedChecksum == "" {
		return []string{"the last deployment of the project didn't complete"}
	}

	if deployed.ResolvedChecksum != resolvedChecksum {
		drift = append(drift, "compose configuration changed since the project was deployed")
	}

	containerCount := make(map[string]int)

	for _, container := range containers {
		containerCount[container.Service]++

		if difference := c.compareContainer(composeFilePath, deployed, container); difference != "" {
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
func (c Compose) compareContainer(
	composeFilePath string,
	deployed *composeDeployedState,
	container composeContainer,
) string {
	deployedService, ok := deployed.Services[container.Service]
	if !ok {
		return fmt.Sprintf("container %s belongs to service %s, which was not deployed", container.Name, container.Service)
	}

	// A container recreated from another compose file can have the same config hash, but e.g. other volumes, as the
	// hash only covers the service's own configuration.
	if container.ConfigFiles != "" && container.ConfigFiles != composeFilePath {
		return fmt.Sprintf("container %s of service %s was deployed from another compose file (%s)",
			container.Name, container.Service, container.ConfigFiles)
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
		return fmt.Sprintf("container %s is not running (%s)", container.Name, container.status())
	}
}
