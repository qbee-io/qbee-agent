package configuration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

// Detecting drift
//
// A compose project is re-applied when the containers in the system don't match the compose file. This is
// determined in three steps:
//
//  1. resolve renders the compose file with `docker compose config` and derives the desired state of each
//     service: its config hash, its number of containers and whether its config hash can be compared.
//  2. listContainers lists the containers of the project, using the labels docker compose sets on them.
//  3. compareState compares the two.
//
// docker compose labels every container with the config hash of its service (com.docker.compose.config-hash),
// which is the same hash `docker compose config --hash` prints. Comparing these is how docker compose itself
// decides whether to recreate a container, so we can rely on it with these exceptions, all handled below:
//   - `config --hash` ignores env_file on docker compose v2.22.0 - v5.4.x (docker/compose#14001).
//   - for some services docker compose rewrites the configuration before labeling the container, so the label
//     can't be reproduced with `config --hash` (see composeService.configHashComparable).
//   - services with a provider are managed by a provider plugin instead of as containers, so their number of
//     containers can't be checked.

// composeServiceState is the desired state of a compose service.
type composeServiceState struct {
	// configHash is the expected value of the com.docker.compose.config-hash label of the service's containers.
	configHash string

	// replicas is the number of containers the service should have.
	replicas int

	// compareReplicas is false when the number of containers can't be compared with replicas
	// (see composeService.managedByProvider).
	compareReplicas bool

	// compareConfigHash is false when configHash can't be compared with the containers' label
	// (see composeService.configHashComparable).
	compareConfigHash bool
}

// composeDesiredState is the desired state of a compose project, by service name.
type composeDesiredState map[string]composeServiceState

// resolve renders the downloaded compose file into composeResolvedFile and returns the desired state of the project.
//
// composeResolvedFile is the file deployed by upCommand. It's the output of `docker compose config`, which has
// variables interpolated and env_file contents merged into the service environment. Deploying and hashing this
// file instead of the downloaded one works around docker/compose#14001: as the env_file contents are part of the
// file, a change to them changes the config hash, regardless of the docker compose version.
func (c Compose) resolve(ctx context.Context, service *Service) (composeDesiredState, error) {
	resolved, err := c.writeResolvedFile(ctx, service)
	if err != nil {
		return nil, err
	}

	services, err := parseComposeProject(resolved)
	if err != nil {
		return nil, err
	}

	configHashes, err := c.configHashes(ctx, service)
	if err != nil {
		return nil, err
	}

	return newComposeDesiredState(services, configHashes)
}

// writeResolvedFile writes the output of `docker compose config` for the downloaded compose file to
// composeResolvedFile and returns it.
func (c Compose) writeResolvedFile(ctx context.Context, service *Service) ([]byte, error) {
	cmd := append(c.baseCommand(service, composeFile), "config", "--format", "json")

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

// configHashes returns the docker compose config hash of each service in composeResolvedFile.
func (c Compose) configHashes(ctx context.Context, service *Service) (map[string]string, error) {
	cmd := append(c.baseCommand(service, composeResolvedFile), "config", "--hash", "*")

	output, err := utils.RunCommand(ctx, cmd)
	if err != nil {
		return nil, err
	}

	return parseComposeConfigHashes(string(output))
}

// parseComposeConfigHashes parses output of `docker compose config --hash` (one "<service> <hash>" per line).
func parseComposeConfigHashes(output string) (map[string]string, error) {
	hashes := make(map[string]string)

	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("unexpected config hash output: %q", line)
		}

		hashes[fields[0]] = fields[1]
	}

	return hashes, nil
}

// composeProject is the part of a resolved (JSON) compose project needed to determine its desired state.
type composeProject struct {
	Services map[string]composeService `json:"services"`
}

// composeService is the part of a resolved (JSON) compose service needed to determine its desired state.
type composeService struct {
	NetworkMode string   `json:"network_mode"`
	Ipc         string   `json:"ipc"`
	Pid         string   `json:"pid"`
	VolumesFrom []string `json:"volumes_from"`
	Scale       *int     `json:"scale"`
	Deploy      *struct {
		Replicas *int `json:"replicas"`
	} `json:"deploy"`
	Volumes []struct {
		Type string `json:"type"`
	} `json:"volumes"`
	DependsOn    map[string]json.RawMessage `json:"depends_on"`
	Provider     json.RawMessage            `json:"provider"`
	UseAPISocket bool                       `json:"use_api_socket"`
	Models       map[string]json.RawMessage `json:"models"`
}

// replicas returns the number of containers the service should have (deploy.replicas or scale, default 1).
func (s composeService) replicas() int {
	switch {
	case s.Deploy != nil && s.Deploy.Replicas != nil:
		return *s.Deploy.Replicas
	case s.Scale != nil:
		return *s.Scale
	default:
		return 1
	}
}

// managedByProvider returns whether the service is managed by a provider plugin (provider: type: <plugin>).
// Such services don't run as regular containers.
func (s composeService) managedByProvider() bool {
	return len(s.Provider) > 0 && string(s.Provider) != "null"
}

// configHashComparable returns whether the config hash on the service's containers can be compared with
// `config --hash`. services contains all services of the project.
//
// When creating a container, docker compose rewrites some fields before calculating the config hash it labels
// the container with, so the label doesn't match `config --hash` for services which:
//   - set network_mode, ipc or pid to service:<name> (replaced with container:<ID of the referenced container>)
//   - use volumes_from: references to services are replaced with the ID of the referenced container, and
//     container:<name>[:mode] is replaced with <name>
//   - mount an image volume (type: image): the source is replaced with the image ID (docker compose < v5.5),
//     or with the image name of the referenced service
//   - depend on a service managed by a provider: variables published by the provider are added to the
//     environment
//   - are managed by a provider: the containers, if any, are created by the provider plugin
//   - set use_api_socket: the docker socket is mounted and, if the user running docker compose has registry
//     credentials, DOCKER_CONFIG and a config file with the credentials are added
//   - use models: the model name and endpoint (from Docker Model Runner) are added to the environment
func (s composeService) configHashComparable(services map[string]composeService) bool {
	if s.managedByProvider() {
		return false
	}

	for _, mode := range []string{s.NetworkMode, s.Ipc, s.Pid} {
		if strings.HasPrefix(mode, "service:") {
			return false
		}
	}

	if len(s.VolumesFrom) > 0 || s.UseAPISocket || len(s.Models) > 0 {
		return false
	}

	for _, volume := range s.Volumes {
		if volume.Type == "image" {
			return false
		}
	}

	for dependency := range s.DependsOn {
		if services[dependency].managedByProvider() {
			return false
		}
	}

	return true
}

// parseComposeProject returns the services of a resolved (JSON) compose project.
func parseComposeProject(resolved []byte) (map[string]composeService, error) {
	var project composeProject
	if err := json.Unmarshal(resolved, &project); err != nil {
		return nil, fmt.Errorf("cannot parse compose configuration: %w", err)
	}

	return project.Services, nil
}

// newComposeDesiredState combines the services of a project with their config hashes.
func newComposeDesiredState(services map[string]composeService, configHashes map[string]string) (
	composeDesiredState, error) {
	desired := make(composeDesiredState, len(services))

	for name, service := range services {
		configHash, ok := configHashes[name]
		if !ok {
			// without a hash the service's containers would be reported as outdated on every run
			return nil, fmt.Errorf("no config hash for service %s", name)
		}

		desired[name] = composeServiceState{
			configHash:        configHash,
			replicas:          service.replicas(),
			compareReplicas:   !service.managedByProvider(),
			compareConfigHash: service.configHashComparable(services),
		}
	}

	return desired, nil
}

// Labels set by docker compose on containers it manages (all present since docker compose v2.0.0).
const (
	composeProjectLabel    = "com.docker.compose.project"
	composeServiceLabel    = "com.docker.compose.service"
	composeConfigHashLabel = "com.docker.compose.config-hash"
	composeOneOffLabel     = "com.docker.compose.oneoff"
)

// composeContainer is a container belonging to a compose project.
type composeContainer struct {
	Name       string
	Service    string
	ConfigHash string
	OneOff     bool
	State      string
	Status     string
}

// composeContainerFormat is the docker ps format used to list compose containers (tab separated fields).
var composeContainerFormat = strings.Join([]string{
	"{{.Names}}",
	fmt.Sprintf(`{{.Label "%s"}}`, composeServiceLabel),
	fmt.Sprintf(`{{.Label "%s"}}`, composeConfigHashLabel),
	fmt.Sprintf(`{{.Label "%s"}}`, composeOneOffLabel),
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

// parseComposeContainers parses output of docker ps using composeContainerFormat.
func parseComposeContainers(output string) ([]composeContainer, error) {
	containers := make([]composeContainer, 0)

	for line := range strings.SplitSeq(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}

		fields := strings.Split(line, "\t")
		if len(fields) != 6 {
			return nil, fmt.Errorf("unexpected container listing output: %q", line)
		}

		containers = append(containers, composeContainer{
			Name:       fields[0],
			Service:    fields[1],
			ConfigHash: fields[2],
			OneOff:     strings.EqualFold(fields[3], "true"),
			State:      strings.ToLower(fields[4]),
			Status:     fields[5],
		})
	}

	return containers, nil
}

// detectDrift compares the desired state of the project with the containers present in the system.
// It returns a human-readable list of differences, which is empty when the project is in the desired state.
func (c Compose) detectDrift(ctx context.Context, desired composeDesiredState) ([]string, error) {
	containers, err := c.listContainers(ctx)
	if err != nil {
		return nil, err
	}

	return c.compareState(desired, containers), nil
}

// compareState returns a human-readable list of differences between the desired state and the containers.
func (c Compose) compareState(desired composeDesiredState, containers []composeContainer) []string {
	drift := make([]string, 0)
	containerCount := make(map[string]int)

	for _, container := range containers {
		// containers started with `docker compose run` are not part of the deployed project
		if container.OneOff {
			continue
		}

		containerCount[container.Service]++

		if difference := c.compareContainer(desired, container); difference != "" {
			drift = append(drift, difference)
		}
	}

	// missing containers are not re-created with SkipRestart, just like stopped containers are not restarted
	if c.SkipRestart {
		return drift
	}

	// detects containers that were removed, as well as changed replicas
	for _, serviceName := range slices.Sorted(maps.Keys(desired)) {
		serviceState := desired[serviceName]
		if !serviceState.compareReplicas {
			continue
		}

		count, replicas := containerCount[serviceName], serviceState.replicas
		if count != replicas {
			drift = append(drift, fmt.Sprintf("service %s has %d of %d containers", serviceName, count, replicas))
		}
	}

	return drift
}

// compareContainer returns how the container differs from the desired state, or an empty string if it doesn't.
func (c Compose) compareContainer(desired composeDesiredState, container composeContainer) string {
	serviceState, ok := desired[container.Service]
	if !ok {
		// the service was removed from the compose file (orphan)
		return fmt.Sprintf("container %s belongs to service %s, which is not defined", container.Name, container.Service)
	}

	if serviceState.compareConfigHash && container.ConfigHash != serviceState.configHash {
		return fmt.Sprintf("container %s has outdated configuration for service %s", container.Name, container.Service)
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
