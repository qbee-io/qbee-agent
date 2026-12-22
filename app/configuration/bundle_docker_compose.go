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
	"go.qbee.io/agent/app/utils/state"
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

	runningProjects, err := d.getLocalStatus(ctx)
	if err != nil {
		ReportError(ctx, err, "Cannot get list of running compose projects")
		return err
	}

	// clean projects first to release resources
	if err := d.clean(ctx, service, configuredProjects, runningProjects); err != nil {
		ReportError(ctx, err, "Cannot clean up compose projects")
		return err
	}

	// Projects are independent, so a failing project (e.g. a missing env_file) doesn't stop the others from being
	// deployed. Each project reports its own errors, and the first error is returned.
	var firstErr error
	for _, project := range projects {
		if !CheckCondition(ctx, project.PreCondition) {
			continue
		}

		if err := project.apply(ctx, service, runningProjects); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	return firstErr
}

// apply downloads the project's compose file and deploys the project when the file changed or the project needs to
// be restarted.
func (c Compose) apply(ctx context.Context, service *Service, runningProjects map[string]projectStatus) error {
	created, err := c.getResources(ctx, service)
	if err != nil {
		ReportError(ctx, err, "Cannot get resources for compose project %s", c.Name)
		return err
	}

	restart := false
	if runningProject, ok := runningProjects[c.Name]; ok {
		restart = c.needsRestart(runningProject) && !c.SkipRestart
	} else {
		// if project is not running, we should start it
		restart = !c.SkipRestart
	}

	if restart && !created {
		ReportWarning(ctx, nil, "One or more containers in exited state for project %s. Restart scheduled", c.Name)
	}

	if !created && !restart {
		return nil
	}

	resolvedChecksum, err := c.resolve(ctx, service)
	if err != nil {
		ReportError(ctx, err, "Cannot resolve compose file for project %s", c.Name)
		return err
	}

	output, err := utils.RunCommand(ctx, c.upCommand(service))
	if err != nil {
		ReportError(ctx, err, "Cannot start compose project %s", c.Name)
		return err
	}

	ReportInfo(ctx, output, "Started compose project %s", c.Name)

	if err := c.recordDeployedState(ctx, service, resolvedChecksum); err != nil {
		ReportError(ctx, err, "Cannot record state of compose project %s", c.Name)
		return err
	}

	return nil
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

// projectStatus is a project that is running in the system.
type projectStatus struct {
	Name   string `json:"Name"`
	Status string `json:"Status"`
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

func (d DockerComposeBundle) getLocalStatus(ctx context.Context) (map[string]projectStatus, error) {
	projectListingCmd := []string{"docker", "compose", "ls", "--all", "--format", "json"}
	output, err := utils.RunCommand(ctx, projectListingCmd)

	if err != nil {
		return nil, fmt.Errorf("cannot get list of running compose projects: %w", err)
	}

	var runningProjects []projectStatus
	if err := json.Unmarshal(output, &runningProjects); err != nil {
		return nil, fmt.Errorf("cannot parse list of running compose projects: %w", err)
	}

	projects := make(map[string]projectStatus)
	for _, project := range runningProjects {
		projects[project.Name] = project
	}

	return projects, nil
}

func (d DockerComposeBundle) clean(
	ctx context.Context,
	service *Service,
	configuredProjects map[string]Compose,
	runningProjects map[string]projectStatus,
) error {
	if !d.Clean {
		return nil
	}

	for _, project := range runningProjects {
		if _, ok := configuredProjects[project.Name]; ok {
			continue
		}

		// skip projects not deployed by the agent
		if !composeProjectDeployed(service, project.Name) {
			continue
		}

		if err := removeComposeProject(ctx, service, project.Name); err != nil {
			return fmt.Errorf("cannot stop compose project %s: %w", project.Name, err)
		}
	}

	return nil
}

func (c Compose) needsRestart(project projectStatus) bool {
	return strings.Contains(project.Status, "exited")
}

// removeComposeProject removes the project's deployed state, containers, images and volumes, and its directory.
// The state is deleted first: if that fails, the project's containers and directory are left, so the next cleanup
// finds the project and retries, while a state left behind by a later step would never be deleted.
func removeComposeProject(ctx context.Context, service *Service, projectName string) error {
	dockerComposeStop := []string{
		"docker",
		"compose",
		"--project-name",
		projectName,
		"down",
		"--remove-orphans",
		"--volumes",
		"--timeout",
		"60",
		"--rmi",
		"all",
	}

	if err := state.DeleteState(service.stateDirectory, deployedStateID(projectName)); err != nil {
		return err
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
