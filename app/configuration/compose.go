package configuration

import "path/filepath"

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

	// SkipRestart skips the restart of the container.
	SkipRestart bool `json:"skip_restart,omitempty"`

	// Parameters are the parameters that can be used in the compose file.
	Parameters []TemplateParameter `json:"parameters,omitempty"`

	// UseContext defines if build context should be used.
	UseContext bool `json:"use_context,omitempty"`
}

const composeFile = "compose.yml"
const composeContext = "context"
const dockerComposeTimeout = "60"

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
	return append(c.baseCommand(service, composeFile),
		"up",
		"--build",
		"--remove-orphans",
		"--wait",
		"--timeout",
		dockerComposeTimeout,
		"--timestamps",
		"--force-recreate",
	)
}
