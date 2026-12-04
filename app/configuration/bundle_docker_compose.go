// Copyright 2024 qbee.io
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// SPDX-License-Identifier: Apache-2.0

package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"go.qbee.io/agent/app/utils"
)

// Example payload:
//
//	{
//		"items": [
//		  {
//	     "name": "project-a",
//	     "compose_file": "/path/to/docker-compose.yml",
//		  }
//		],
//	}

// DockerComposeBundle controls docker compose projects running in the system.
type DockerComposeBundle struct {
	Metadata

	// DockerCompose projects to be running in the system.
	Projects []Compose `json:"items"`

	// RegistryAuths contains credentials to private docker registries.
	RegistryAuths []RegistryAuth `json:"registry_auths"`

	// Clean removes all docker compose projects that are not defined in the bundle.
	Clean bool `json:"clean,omitempty"`

	// KeepVolumes keeps the volumes of projects removed by Clean, so their data is preserved
	// (e.g. if the project is added again). By default, the volumes are removed with the project.
	KeepVolumes bool `json:"keep_volumes,omitempty"`
}

var dockerComposeVersionRE = regexp.MustCompile(`Docker Compose version v?([0-9.]+)`)

// DockerComposeMinimumVersion is the minimum version of docker compose that is supported.
const dockerComposeMinimumVersion = "2.0.0"

// Execute docker compose configuration bundle on the system.
func (d DockerComposeBundle) Execute(ctx context.Context, service *Service) error {

	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		ReportError(ctx, nil, "Docker compose configuration configured, but no docker executable found on system")
		return fmt.Errorf("docker compose not supported: %v", err)
	}

	output, err := utils.RunCommand(ctx, []string{"docker", "compose", "version"})
	if err != nil {
		ReportError(ctx, err, "Docker Compose is not installed")
		return err
	}

	version, err := d.ParseVersion(string(output))
	if err != nil {
		ReportError(ctx, err, "Cannot parse Docker Compose version")
		return err
	}

	if !utils.IsNewerVersionOrEqual(version, dockerComposeMinimumVersion) {
		ReportError(ctx, err, "Docker Compose version %s is not supported. Minimum version is %s", version, dockerComposeMinimumVersion)
		return err
	}

	// populate all registry credentials
	for _, auth := range d.RegistryAuths {
		auth.ContainerRuntime = dockerRuntimeType
		auth.Server = resolveParameters(ctx, auth.Server)
		auth.Username = resolveParameters(ctx, auth.Username)
		auth.Password = resolveParameters(ctx, auth.Password)

		if err = auth.execute(ctx, dockerBin); err != nil {
			ReportError(ctx, err, "Unable to authenticate with %s repository.", auth.URL())
			return err
		}
	}

	configuredProjects := make(map[string]Compose)
	projects := make([]Compose, 0, len(d.Projects))
	for _, project := range d.Projects {
		project.Name = resolveParameters(ctx, project.Name)
		project.File = resolveParameters(ctx, project.File)
		project.Context = resolveParameters(ctx, project.Context)
		project.PreCondition = resolveParameters(ctx, project.PreCondition)

		configuredProjects[project.Name] = project
		projects = append(projects, project)
	}

	// clean projects first to release resources
	if err := d.clean(ctx, service, configuredProjects); err != nil {
		ReportError(ctx, err, "Cannot clean up compose projects")
		return err
	}

	for _, project := range projects {
		if !CheckCondition(ctx, project.PreCondition) {
			continue
		}

		if err := project.validate(); err != nil {
			ReportError(ctx, err, "Invalid configuration for compose project %s", project.Name)
			return err
		}

		created, err := project.getResources(ctx, service)
		if err != nil {
			ReportError(ctx, err, "Cannot get resources for compose project %s", project.Name)
			return err
		}

		// render the compose file into the file that is deployed (see resolve)
		resolvedChecksum, err := project.resolve(ctx, service)
		if err != nil {
			ReportError(ctx, err, "Cannot resolve compose file for project %s", project.Name)
			return err
		}

		// A changed compose file or context (created) is always applied. Otherwise, the project is only re-applied
		// when it has drifted from the deployed state (e.g. changed env_file, stopped or removed containers).
		if !created {
			drift, err := project.detectDrift(ctx, service, resolvedChecksum)
			if err != nil {
				ReportError(ctx, err, "Cannot determine state of compose project %s", project.Name)
				return err
			}

			if len(drift) == 0 {
				continue
			}

			// If the project has drifted and no new resources were created, report a warning before re-applying. This
			// helps to inform the user that the project is not in the desired state and will be corrected.
			ReportWarning(ctx, strings.Join(drift, "\n"),
				"Compose project %s is not in the desired state. Re-applying project", project.Name)
		}

		// Record an empty state until the deployment completes, so that a recorded state always means the
		// last deployment succeeded. Usually the previous state would also detect a failed deployment (its
		// checksum or containers no longer match), but not when there is no previous state:
		//  - after an agent upgrade, the containers deployed by the earlier agent would be adopted with
		//    the new checksum, and the changed configuration would never be applied
		//  - with skip_restart, a project without containers is not seen as drift, and would never be deployed
		if err := project.saveDeployedState(service, &composeDeployedState{}); err != nil {
			ReportError(ctx, err, "Cannot record state of compose project %s", project.Name)
			return err
		}

		output, err := utils.RunCommand(ctx, project.upCommand(service))
		if err != nil {
			ReportError(ctx, err, "Cannot start compose project %s", project.Name)
			return err
		}

		ReportInfo(ctx, output, "Started compose project %s", project.Name)

		if err := project.recordDeployedState(ctx, service, resolvedChecksum); err != nil {
			ReportError(ctx, err, "Cannot record state of compose project %s", project.Name)
			return err
		}
	}

	return nil
}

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
// It deploys the resolved compose file (see resolve).
func (c Compose) upCommand(service *Service) []string {
	cmd := append(c.baseCommand(service, composeResolvedFile),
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

// SecretsList returns a list of all secrets.
func (d DockerComposeBundle) SecretsList(ctx context.Context) []string {
	var secrets []string

	for _, registry := range d.RegistryAuths {
		if registry.Password != "" {
			secrets = append(secrets, resolveParameters(ctx, registry.Password))
		}
	}

	return secrets
}

// GetMinimumVersion returns the minimum version of docker compose that is supported.
func (d DockerComposeBundle) GetMinimumVersion() string {
	return dockerComposeMinimumVersion
}

// ParseVersion parses the version of docker compose from the output.
func (d DockerComposeBundle) ParseVersion(output string) (string, error) {

	matches := dockerComposeVersionRE.FindStringSubmatch(string(output))
	if len(matches) < 2 {
		return "", fmt.Errorf("cannot determine docker compose version")
	}

	return matches[1], nil
}

func (c Compose) getResources(ctx context.Context, service *Service) (bool, error) {
	downloadedComposeFile, err := c.getComposeFile(ctx, service)
	if err != nil {
		return false, err
	}

	downloadedContextFile, err := c.getContext(ctx, service)
	if err != nil {
		return false, err
	}

	return downloadedComposeFile || downloadedContextFile, nil
}

func (c Compose) getComposeFile(ctx context.Context, service *Service) (bool, error) {

	// directory for the compose project is created anchored, by downloadFile/downloadTemplateFile below
	composeFilePath := filepath.Join(c.getProjectDirectory(service), composeFile)

	parameters := templateParametersMap(c.Parameters)

	if len(parameters) > 0 {
		return service.downloadTemplateFile(ctx, "", c.File, composeFilePath, File{}, parameters)
	}
	return service.downloadFile(ctx, "", c.File, composeFilePath, File{})
}

func (c Compose) getProjectDirectory(service *Service) string {
	return filepath.Join(service.cacheDirectory, DockerComposeDirectory, c.Name)
}

func (c Compose) getContext(ctx context.Context, service *Service) (bool, error) {

	if !c.UseContext {
		return false, nil
	}

	if c.Context == "" {
		return false, nil
	}

	if !utils.IsSupportedTarExtension(c.Context) {
		return false, fmt.Errorf("unsupported context file extension %s", c.Context)
	}

	contextState := filepath.Join(c.getProjectDirectory(service), "context-metadata.json")

	contextTmpFilename := strings.Join([]string{composeContext, utils.GetTarExtension(c.Context)}, ".")
	contextDst := filepath.Join(c.getProjectDirectory(service), "_tmp", contextTmpFilename)

	downloaded, err := downloadStateFileCompare(ctx, service, contextState, c.Context, contextDst)

	if err != nil {
		return false, err
	}

	if !downloaded {
		return false, nil
	}

	contextUnpackDir := filepath.Join(c.getProjectDirectory(service), composeContext)

	if err := utils.UnpackTar(contextDst, contextUnpackDir); err != nil {
		return false, err
	}

	if err := os.Remove(contextDst); err != nil {
		return false, err
	}

	return true, nil
}

// listComposeProjects returns the names of all compose projects in the system (in any state).
func listComposeProjects(ctx context.Context) ([]string, error) {
	output, err := utils.RunCommand(ctx, []string{"docker", "compose", "ls", "--all", "--format", "json"})
	if err != nil {
		return nil, fmt.Errorf("cannot get list of compose projects: %w", err)
	}

	var projects []struct {
		Name string `json:"Name"`
	}
	if err := json.Unmarshal(output, &projects); err != nil {
		return nil, fmt.Errorf("cannot parse list of compose projects: %w", err)
	}

	names := make([]string, 0, len(projects))
	for _, project := range projects {
		names = append(names, project.Name)
	}

	return names, nil
}

// clean removes compose projects deployed by the agent which are no longer configured.
func (d DockerComposeBundle) clean(ctx context.Context, service *Service, configuredProjects map[string]Compose) error {
	if !d.Clean {
		return nil
	}

	projectNames, err := listComposeProjects(ctx)
	if err != nil {
		return err
	}

	for _, projectName := range projectNames {
		if _, ok := configuredProjects[projectName]; ok {
			continue
		}

		// skip projects not deployed by the agent
		if !composeProjectDeployed(service, projectName) {
			continue
		}

		if err := removeComposeProject(ctx, service, projectName, d.KeepVolumes); err != nil {
			return fmt.Errorf("cannot stop compose project %s: %w", projectName, err)
		}
	}

	return nil
}

// removeComposeProject removes the project's containers and images, its volumes unless keepVolumes is set,
// and its directory.
func removeComposeProject(ctx context.Context, service *Service, projectName string, keepVolumes bool) error {
	dockerComposeStop := []string{
		"docker",
		"compose",
		"--project-name",
		projectName,
		"down",
		"--remove-orphans",
		"--timeout",
		"60",
		"--rmi",
		"all",
	}

	if !keepVolumes {
		dockerComposeStop = append(dockerComposeStop, "--volumes")
	}

	if _, err := utils.RunCommand(ctx, dockerComposeStop); err != nil {
		return err
	}

	return os.RemoveAll(filepath.Join(service.cacheDirectory, DockerComposeDirectory, projectName))
}

// composeProjectDeployed returns whether the project was deployed by the agent (i.e. it has a project directory).
func composeProjectDeployed(service *Service, projectName string) bool {
	_, err := os.Stat(filepath.Join(service.cacheDirectory, DockerComposeDirectory, projectName))
	return err == nil
}

func downloadStateFileCompare(
	ctx context.Context,
	service *Service,
	stateFilePath,
	src,
	dst string,
) (bool, error) {

	fileMetadata, err := service.getFileMetadata(ctx, src)
	if err != nil {
		return false, err
	}

	doDownload := false
	if _, err := os.Stat(stateFilePath); os.IsNotExist(err) {
		doDownload = true
	} else {
		stateBytes, err := os.ReadFile(stateFilePath)
		if err != nil {
			return false, err
		}

		var stateData FileMetadata
		if err := json.Unmarshal(stateBytes, &stateData); err != nil {
			return false, err
		}

		if stateData.SHA256() != fileMetadata.SHA256() {
			doDownload = true
		}
	}

	if doDownload {
		if _, err := service.downloadMetadataCompare(ctx, "", src, dst, fileMetadata); err != nil {
			return false, err
		}

		stateBytes, err := json.Marshal(fileMetadata)
		if err != nil {
			return false, err
		}

		if err := writeFileAnchored(stateFilePath, stateBytes, 0700, 0600); err != nil {
			return false, err
		}
	}

	if _, err := os.Stat(dst); os.IsNotExist(err) {
		return false, nil
	}
	return doDownload, nil
}
