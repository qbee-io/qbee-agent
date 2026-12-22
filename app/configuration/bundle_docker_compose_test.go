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

package configuration_test

import (
	"strings"
	"testing"

	"go.qbee.io/agent/app/configuration"
	"go.qbee.io/agent/app/utils"
	"go.qbee.io/agent/app/utils/assert"
	"go.qbee.io/agent/app/utils/runner"
)

func Test_Version_Parse(t *testing.T) {

	tests := []struct {
		name     string
		input    string
		expected string
		isCompat bool
	}{
		{
			name:     "v2.0.0",
			input:    "Docker Compose version v2.0.0",
			expected: "2.0.0",
			isCompat: true,
		},
		{
			name:     "2.0.0",
			input:    "Docker Compose version 2.0.0",
			expected: "2.0.0",
			isCompat: true,
		},
		{
			name:     "2.0.0",
			input:    "Docker Compose version 2.24.6+ds1-0ubuntu1~22.04.1",
			expected: "2.24.6",
			isCompat: true,
		},
		{
			name:     "1.1.1",
			input:    "Docker Compose version 1.1.1",
			expected: "1.1.1",
			isCompat: false,
		},
	}

	conf := configuration.DockerComposeBundle{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			version, err := conf.ParseVersion(tt.input)
			assert.Empty(t, err)
			assert.Equal(t, version, tt.expected)
			assert.Equal(t, utils.IsNewerVersionOrEqual(version, conf.GetMinimumVersion()), tt.isCompat)
		})
	}
}

func Test_Simple_Docker_Compose(t *testing.T) {

	r := runner.New(t)

	dockerComposeBundle := configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name: "project-a",
				File: "file:///docker-compose/compose-nobuild.yml",
			},
		},
	}

	dockerComposeBundle.Enabled = true

	config := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports := []string{
		"[INFO] Successfully downloaded file file:///docker-compose/compose-nobuild.yml to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/project-a/compose.yml",
		"[INFO] Started compose project project-a",
	}

	assert.Equal(t, reports, expectedReports)

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)

	assert.Empty(t, reports)

	dockerComposeBundle = configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name: "project-b",
				File: "file:///docker-compose/compose-nobuild.yml",
			},
		},
		Clean: true,
	}

	dockerComposeBundle.Enabled = true

	config = configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports = []string{
		"[INFO] Successfully downloaded file file:///docker-compose/compose-nobuild.yml to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/project-b/compose.yml",
		"[INFO] Started compose project project-b",
	}

	assert.Equal(t, reports, expectedReports)
	r.MustExec("docker", "compose", "-p", "project-b", "down", "--remove-orphans", "--volumes", "--timeout", "60", "--rmi", "all")
}

func Test_ComposeWithParams(t *testing.T) {

	r := runner.New(t)

	dockerComposeBundle := configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name: "project-a",
				File: "file:///docker-compose/compose-nobuild.yml.template",
				Parameters: []configuration.TemplateParameter{
					{
						Key:   "param1",
						Value: "value1",
					},
				},
			},
		},
	}

	dockerComposeBundle.Enabled = true

	config := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports := []string{
		"[INFO] Successfully rendered template file file:///docker-compose/compose-nobuild.yml.template to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/project-a/compose.yml",
		"[INFO] Started compose project project-a",
	}

	assert.Equal(t, reports, expectedReports)

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)

	assert.Empty(t, reports)
	r.MustExec("docker", "compose", "-p", "project-a", "down", "--remove-orphans", "--volumes", "--timeout", "60", "--rmi", "all")
}

func Test_ComposeWithBuildContext(t *testing.T) {
	for _, version := range composeVersions {
		t.Run(composeVersionName(version), func(t *testing.T) {
			testComposeWithBuildContext(t, version)
		})
	}
}

func testComposeWithBuildContext(t *testing.T, composeVersion string) {
	r := runner.New(t)
	useComposeVersion(t, r, composeVersion)

	defer r.MustExec("docker", "compose", "-p", "project-a", "down", "--remove-orphans", "--volumes", "--timeout", "60", "--rmi", "all")

	dockerComposeBundle := configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name:       "project-a",
				File:       "file:///docker-compose/compose-build.yml",
				Context:    "file:///docker-compose/context.tar.gz",
				UseContext: true,
			},
		},
	}

	dockerComposeBundle.Enabled = true

	config := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports := []string{
		"[INFO] Successfully downloaded file file:///docker-compose/compose-build.yml to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/project-a/compose.yml",
		"[INFO] Successfully downloaded file file:///docker-compose/context.tar.gz to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/project-a/_tmp/context.tar.gz",
		"[INFO] Started compose project project-a",
	}

	assert.Equal(t, reports, expectedReports)

	// try again, should not download the context again
	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)

	dockerComposeBundle = configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name:       "project-a",
				File:       "file:///docker-compose/compose-build.yml",
				Context:    "file:///docker-compose/context.tar.bz2",
				UseContext: true,
			},
		},
	}

	dockerComposeBundle.Enabled = true

	config = configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)

	expectedReports = []string{
		"[INFO] Successfully downloaded file file:///docker-compose/context.tar.bz2 to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/project-a/_tmp/context.tar.bz2",
		"[INFO] Started compose project project-a",
	}
	assert.Equal(t, reports, expectedReports)
}

func Test_ComposeWithPreCondition(t *testing.T) {

	r := runner.New(t)

	dockerComposeBundle := configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name:         "project-a",
				File:         "file:///docker-compose/compose-nobuild.yml",
				PreCondition: "/bin/false",
			},
		},
	}

	dockerComposeBundle.Enabled = true

	config := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)

	assert.Empty(t, reports)
}

func Test_ComposeWithSkipRestart(t *testing.T) {

	r := runner.New(t)

	dockerComposeBundle := configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name:        "project-a",
				File:        "file:///docker-compose/compose-nobuild.yml",
				SkipRestart: true,
			},
		},
	}

	dockerComposeBundle.Enabled = true

	config := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports := []string{
		"[INFO] Successfully downloaded file file:///docker-compose/compose-nobuild.yml to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/project-a/compose.yml",
		"[INFO] Started compose project project-a",
	}
	assert.Equal(t, reports, expectedReports)

	r.MustExec("docker", "kill", "project-a-web-1")

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)

	assert.Empty(t, reports)

	dockerComposeBundle.Projects[0].SkipRestart = false

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports = []string{
		"[WARN] Compose project project-a is not in the desired state. Re-applying project",
		"[INFO] Started compose project project-a",
	}

	assert.Equal(t, reports, expectedReports)
	r.MustExec("docker", "compose", "-p", "project-a", "down", "--remove-orphans", "--volumes", "--timeout", "60", "--rmi", "all")

}

func Test_ComposeWithClean(t *testing.T) {
	for _, version := range composeVersions {
		t.Run(composeVersionName(version), func(t *testing.T) {
			testComposeWithClean(t, version)
		})
	}
}

func testComposeWithClean(t *testing.T, composeVersion string) {
	r := runner.New(t)
	useComposeVersion(t, r, composeVersion)

	dockerComposeBundle := configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name: "project-a",
				File: "file:///docker-compose/compose-nobuild.yml",
			},
		},
	}

	dockerComposeBundle.Enabled = true

	config := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports := []string{
		"[INFO] Successfully downloaded file file:///docker-compose/compose-nobuild.yml to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/project-a/compose.yml",
		"[INFO] Started compose project project-a",
	}
	assert.Equal(t, reports, expectedReports)

	statePath := composeStatePath(r, "project-a")
	r.MustExec("test", "-f", statePath)

	dockerComposeBundle.Clean = true
	dockerComposeBundle.Projects = []configuration.Compose{}

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)

	output := r.MustExec("docker", "compose", "ls", "--all")

	exists := strings.Contains(string(output), "project-a")

	assert.False(t, exists)

	// the deployed state is removed with the project
	_, err := r.Exec("test", "-e", statePath)
	assert.True(t, err != nil)
}

// composeStatePath returns the path of the file the deployed state of the project is recorded in (see package state).
func composeStatePath(r *runner.Runner, project string) string {
	return r.GetStateDirectory() + "/app_workdir/state/docker_compose/" + project + ".json"
}

func Test_ComposeWithCleanKeepVolumes(t *testing.T) {
	tests := []struct {
		name        string
		keepVolumes bool
	}{
		{name: "volumes removed by default"},
		{name: "volumes kept", keepVolumes: true},
	}

	for _, version := range composeVersions {
		for _, tt := range tests {
			t.Run(composeVersionName(version)+"/"+tt.name, func(t *testing.T) {
				r := runner.New(t)
				useComposeVersion(t, r, version)

				const project = "project-volumes"
				const volume = project + "_data"

				config := newComposeTestConfig(configuration.Compose{
					Name: project,
					File: "file:///docker-compose/compose-volume.yml",
				})

				reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
				assert.Length(t, reports, 2)

				// remove the project from the configuration
				config.BundleData.DockerCompose.Projects = []configuration.Compose{}
				config.BundleData.DockerCompose.Clean = true
				config.BundleData.DockerCompose.KeepVolumes = tt.keepVolumes

				reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
				assert.Empty(t, reports)

				output := r.MustExec("docker", "compose", "ls", "--all")
				assert.False(t, strings.Contains(string(output), project))

				_, err := r.Exec("docker", "volume", "inspect", volume)
				volumeExists := err == nil
				assert.Equal(t, volumeExists, tt.keepVolumes)

				if volumeExists {
					r.MustExec("docker", "volume", "rm", volume)
				}
			})
		}
	}
}

func newComposeTestConfig(projects ...configuration.Compose) configuration.CommittedConfig {
	dockerComposeBundle := configuration.DockerComposeBundle{Projects: projects}
	dockerComposeBundle.Enabled = true

	return configuration.CommittedConfig{
		Bundles: []string{configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			DockerCompose: &dockerComposeBundle,
		},
	}
}

func containerID(r *runner.Runner, name string) string {
	return strings.TrimSpace(string(r.MustExec("docker", "inspect", "--format", "{{.Id}}", name)))
}

// legacyComposeVersion is an older docker compose version installed in the test image next to the latest one
// (see Dockerfile). It's the version shipped with Yocto scarthgap.
const legacyComposeVersion = "2.26.0"

// composeVersions are the docker compose versions the compose tests are run with ("" is the latest version).
var composeVersions = []string{"", legacyComposeVersion}

// composeVersionName returns the subtest name for the given docker compose version.
func composeVersionName(version string) string {
	if version == "" {
		return "latest"
	}
	return "v" + version
}

// useComposeVersion switches docker compose in the runner container to the given version ("" is the latest
// version). This only affects the given runner, as each runner has its own container.
func useComposeVersion(t *testing.T, r *runner.Runner, version string) {
	if version == "" {
		return
	}

	r.MustExec("ln", "-sf", "/usr/local/lib/docker-compose/"+version+"/docker-compose",
		"/usr/libexec/docker/cli-plugins/docker-compose")

	assert.Equal(t, strings.TrimSpace(string(r.MustExec("docker", "compose", "version", "--short"))), version)
}

// Test_ComposeStateDrift verifies that the running state is compared with the deployed compose file,
// including services using env_file (see https://github.com/docker/compose/issues/14001).
func Test_ComposeStateDrift(t *testing.T) {
	for _, version := range composeVersions {
		t.Run(composeVersionName(version), func(t *testing.T) {
			testComposeStateDrift(t, version)
		})
	}
}

func testComposeStateDrift(t *testing.T, composeVersion string) {
	r := runner.New(t)
	useComposeVersion(t, r, composeVersion)

	const project = "project-drift"
	defer r.MustExec("docker", "compose", "-p", project, "down", "--remove-orphans", "--volumes", "--timeout", "60")

	config := newComposeTestConfig(configuration.Compose{
		Name:     project,
		File:     "file:///docker-compose/compose-envfile.yml",
		Recreate: "changed",
	})

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports := []string{
		"[INFO] Successfully downloaded file file:///docker-compose/compose-envfile.yml to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/" + project + "/compose.yml",
		"[INFO] Started compose project " + project,
	}
	assert.Equal(t, reports, expectedReports)

	// escaped dollar signs are deployed unescaped
	env := r.MustExec("docker", "inspect", "--format", "{{.Config.Env}}", project+"-web-1")
	assert.True(t, strings.Contains(string(env), "ESCAPED=pa$word"))

	// the resolved configuration contains the env_file contents, which may be secrets, so it isn't written to disk
	projectDirectory := r.GetStateDirectory() + "/app_workdir/cache/docker_compose/" + project
	r.MustExec("test", "!", "-e", projectDirectory+"/compose.resolved.json")

	// running state matches the deployed configuration, so nothing should happen
	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)

	// one-off containers (docker compose run) are not part of the deployed project
	composeFile := r.GetStateDirectory() + "/app_workdir/cache/docker_compose/" + project + "/compose.yml"
	r.MustExec("docker", "compose", "-p", project, "-f", composeFile, "run", "-d", "--name", project+"-oneoff", "web")

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)

	r.MustExec("docker", "rm", "--force", project+"-oneoff")

	redisID := containerID(r, project+"-redis-1")

	// changing env_file content changes the desired configuration of the web service only
	// the file must be readable by the agent when running unprivileged
	r.CreateFileWithPerms("/docker-compose/app.env", []byte("DEBUG=2\n"), 0644)

	expectedReports = []string{
		"[WARN] Compose project " + project + " is not in the desired state. Re-applying project",
		"[INFO] Started compose project " + project,
	}

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Equal(t, reports, expectedReports)

	env = r.MustExec("docker", "inspect", "--format", "{{.Config.Env}}", project+"-web-1")
	assert.True(t, strings.Contains(string(env), "DEBUG=2"))
	assert.Equal(t, containerID(r, project+"-redis-1"), redisID)

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)

	// removed containers are re-created
	r.MustExec("docker", "rm", "--force", project+"-redis-1")

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Equal(t, reports, expectedReports)

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)

	// removed replicas are re-created, even if other replicas of the service are running
	r.MustExec("docker", "rm", "--force", project+"-web-2")

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Equal(t, reports, expectedReports)
	r.MustExec("docker", "inspect", project+"-web-2")

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)
}

// Test_ComposeUpgrade verifies that upgrading docker compose doesn't re-apply a project whose configuration didn't
// change, although docker compose versions render the resolved configuration differently (see canonicalJSON).
func Test_ComposeUpgrade(t *testing.T) {
	r := runner.New(t)

	const project = "project-upgrade"
	defer r.MustExec("docker", "compose", "-p", project, "down", "--remove-orphans", "--volumes", "--timeout", "60")

	// keep the latest version, as useComposeVersion replaces it
	const latestCompose = "/usr/local/lib/docker-compose/latest/docker-compose"
	r.MustExec("install", "-D", "/usr/libexec/docker/cli-plugins/docker-compose", latestCompose)

	useComposeVersion(t, r, legacyComposeVersion)

	config := newComposeTestConfig(configuration.Compose{
		Name: project,
		File: "file:///docker-compose/compose-envfile.yml",
	})

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	assert.Length(t, reports, 2)

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)

	r.MustExec("ln", "-sf", latestCompose, "/usr/libexec/docker/cli-plugins/docker-compose")
	assert.NotEqual(t, strings.TrimSpace(string(r.MustExec("docker", "compose", "version", "--short"))),
		legacyComposeVersion)

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)
}

func Test_ComposeRecreate(t *testing.T) {
	for _, version := range composeVersions {
		t.Run(composeVersionName(version), func(t *testing.T) {
			testComposeRecreate(t, version)
		})
	}
}

func testComposeRecreate(t *testing.T, composeVersion string) {
	r := runner.New(t)
	useComposeVersion(t, r, composeVersion)

	const project = "project-recreate"
	defer r.MustExec("docker", "compose", "-p", project, "down", "--remove-orphans", "--volumes", "--timeout", "60")

	compose := configuration.Compose{
		Name:       project,
		File:       "file:///docker-compose/compose-nobuild.yml.template",
		Parameters: []configuration.TemplateParameter{{Key: "param1", Value: "value1"}},
		Recreate:   "changed",
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, newComposeTestConfig(compose))
	assert.Length(t, reports, 2)

	webID := containerID(r, project+"-web-1")
	redisID := containerID(r, project+"-redis-1")

	// with recreate policy "changed", only services with changed configuration are recreated
	compose.Parameters[0].Value = "value2"
	reports, _ = configuration.ExecuteTestConfigInDocker(r, newComposeTestConfig(compose))
	assert.Length(t, reports, 2)

	assert.NotEqual(t, containerID(r, project+"-web-1"), webID)
	assert.Equal(t, containerID(r, project+"-redis-1"), redisID)

	webID = containerID(r, project+"-web-1")

	// with the default recreate policy ("force"), all services are recreated when the project is applied
	compose.Parameters[0].Value = "value3"
	compose.Recreate = ""
	reports, _ = configuration.ExecuteTestConfigInDocker(r, newComposeTestConfig(compose))
	assert.Length(t, reports, 2)

	assert.NotEqual(t, containerID(r, project+"-web-1"), webID)
	assert.NotEqual(t, containerID(r, project+"-redis-1"), redisID)
}

// Test_ComposeMissingEnvFile verifies that a new project which can't be resolved yet (its env_file is missing) is
// deployed once the env_file appears, even with skip_restart and without changes to the compose file.
func Test_ComposeMissingEnvFile(t *testing.T) {
	for _, version := range composeVersions {
		t.Run(composeVersionName(version), func(t *testing.T) {
			r := runner.New(t)
			useComposeVersion(t, r, version)

			const project = "project-missing-env"
			defer r.MustExec("docker", "compose", "-p", project, "down", "--remove-orphans", "--volumes", "--timeout", "60")

			config := newComposeTestConfig(configuration.Compose{
				Name:        project,
				File:        "file:///docker-compose/compose-envfile.yml",
				SkipRestart: true,
			})

			r.MustExec("rm", "/docker-compose/app.env")

			reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
			assert.Length(t, reports, 2)
			assert.True(t, strings.HasPrefix(reports[1], "[ERR] Cannot resolve compose file for project "+project))

			// errors of docker compose config aren't reported, as they can contain values from env_file
			r.CreateFileWithPerms("/docker-compose/app.env", []byte("SECRET=\"top-secret\n"), 0644)

			reports, logs := configuration.ExecuteTestConfigInDocker(r, config)
			assert.Length(t, reports, 1)
			assert.True(t, strings.HasPrefix(reports[0], "[ERR] Cannot resolve compose file for project "+project))
			assert.False(t, strings.Contains(strings.Join(append(reports, logs...), "\n"), "top-secret"))

			r.CreateFileWithPerms("/docker-compose/app.env", []byte("DEBUG=1\n"), 0644)

			reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
			assert.Equal(t, reports, []string{
				"[WARN] Compose project " + project + " is not in the desired state. Re-applying project",
				"[INFO] Started compose project " + project,
			})

			reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
			assert.Empty(t, reports)
		})
	}
}

// Test_ComposeIndependentProjects verifies that a failing project doesn't prevent other projects from being deployed.
func Test_ComposeIndependentProjects(t *testing.T) {
	r := runner.New(t)

	const failing, working = "project-failing", "project-working"
	defer r.MustExec("docker", "compose", "-p", working, "down", "--remove-orphans", "--volumes", "--timeout", "60")

	config := newComposeTestConfig(
		configuration.Compose{Name: failing, File: "file:///docker-compose/compose-envfile.yml"},
		configuration.Compose{Name: working, File: "file:///docker-compose/compose-nobuild.yml"},
	)

	r.MustExec("rm", "/docker-compose/app.env")

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	assert.Length(t, reports, 4)
	assert.True(t, strings.HasPrefix(reports[1], "[ERR] Cannot resolve compose file for project "+failing))
	assert.Equal(t, reports[3], "[INFO] Started compose project "+working)
}

// Test_ComposeFailedDeployment verifies that a deployment which failed in `docker compose up` is retried, even with
// skip_restart and without changes to the compose file, until it succeeds.
func Test_ComposeFailedDeployment(t *testing.T) {
	for _, version := range composeVersions {
		t.Run(composeVersionName(version), func(t *testing.T) {
			r := runner.New(t)
			useComposeVersion(t, r, version)

			const project = "project-failed"
			const network = "qbee-test-compose-external"
			defer func() {
				r.MustExec("docker", "compose", "-p", project, "down", "--remove-orphans", "--volumes", "--timeout", "60")
				_, _ = r.Exec("docker", "network", "rm", network)
			}()

			config := newComposeTestConfig(configuration.Compose{
				Name:        project,
				File:        "file:///docker-compose/compose-external-network.yml",
				SkipRestart: true,
			})

			// the external network doesn't exist, so the deployment fails
			reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
			assert.Length(t, reports, 2)
			assert.HasPrefix(t, reports[1], "[ERR] Cannot start compose project "+project)

			// the deployment is retried, although the compose file didn't change and skip_restart is set
			reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
			assert.Length(t, reports, 2)
			assert.Equal(t, reports[0], "[WARN] Compose project "+project+" is not in the desired state. Re-applying project")
			assert.HasPrefix(t, reports[1], "[ERR] Cannot start compose project "+project)

			r.MustExec("docker", "network", "create", network)

			reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
			assert.Equal(t, reports, []string{
				"[WARN] Compose project " + project + " is not in the desired state. Re-applying project",
				"[INFO] Started compose project " + project,
			})

			reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
			assert.Empty(t, reports)
		})
	}
}

// Test_ComposeLegacyContainers verifies that containers deployed from the downloaded compose file without a recorded
// state (by earlier agent versions, or after the state was removed) are adopted, so upgrading the agent doesn't
// re-apply them, and that drift is detected after they are adopted.
func Test_ComposeLegacyContainers(t *testing.T) {
	tests := []struct {
		name string
		file string
	}{
		{
			name: "without env_file",
			file: "compose-nobuild.yml",
		},
		{
			name: "with env_file and service references",
			file: "compose-envfile.yml",
		},
	}

	for _, version := range composeVersions {
		for _, tt := range tests {
			t.Run(composeVersionName(version)+"/"+tt.name, func(t *testing.T) {
				r := runner.New(t)
				useComposeVersion(t, r, version)

				const project = "project-legacy"
				defer r.MustExec("docker", "compose", "-p", project, "down", "--remove-orphans", "--volumes", "--timeout", "60")

				config := newComposeTestConfig(configuration.Compose{
					Name: project,
					File: "file:///docker-compose/" + tt.file,
				})

				reapplied := []string{
					"[WARN] Compose project " + project + " is not in the desired state. Re-applying project",
					"[INFO] Started compose project " + project,
				}

				reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
				assert.Length(t, reports, 2)

				// containers deployed by this agent version are adopted when the state was removed
				projectDir := r.GetStateDirectory() + "/app_workdir/cache/docker_compose/" + project
				r.MustExec("rm", composeStatePath(r, project))

				reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
				assert.Empty(t, reports)

				// re-deploy the project from the downloaded compose file without a recorded state,
				// as earlier agent versions did
				r.MustExec("rm", composeStatePath(r, project))
				r.MustExec("docker", "compose",
					"--project-name", project,
					"--project-directory", projectDir+"/context",
					"--file", projectDir+"/compose.yml",
					"up", "--remove-orphans", "--wait", "--timeout", "60", "--force-recreate")

				reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
				assert.Empty(t, reports)

				// the adopted containers are checked for drift
				r.MustExec("docker", "rm", "--force", project+"-redis-1")

				reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
				assert.Equal(t, reports, reapplied)

				reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
				assert.Empty(t, reports)
			})
		}
	}
}

// releasedAgent is the path of a released agent in the test image (see Dockerfile).
const releasedAgent = "/usr/local/lib/qbee-agent/2026.49/qbee-agent"

// Test_ComposeAgentUpgrade verifies that projects deployed by a released agent, which doesn't record the deployed
// state, are not re-applied after upgrading the agent: their containers are adopted as the deployed state.
func Test_ComposeAgentUpgrade(t *testing.T) {
	tests := []struct {
		name string
		file string
	}{
		{
			name: "without env_file",
			file: "compose-nobuild.yml",
		},
		{
			name: "with env_file and service references",
			file: "compose-envfile.yml",
		},
	}

	for _, version := range composeVersions {
		for _, tt := range tests {
			t.Run(composeVersionName(version)+"/"+tt.name, func(t *testing.T) {
				r := runner.New(t)
				useComposeVersion(t, r, version)

				const project = "project-upgrade"
				defer r.MustExec("docker", "compose", "-p", project, "down", "--remove-orphans", "--volumes", "--timeout", "60")

				config := newComposeTestConfig(configuration.Compose{
					Name: project,
					File: "file:///docker-compose/" + tt.file,
				})

				// containers returns the IDs of the project's containers, which change when they are recreated
				containers := func() string {
					return string(r.MustExec("docker", "ps", "--all", "--quiet", "--no-trunc",
						"--filter", "label=com.docker.compose.project="+project))
				}

				// deploy with the released agent, which doesn't record a deployed state
				reports, _ := configuration.ExecuteTestConfigInDockerWithAgent(r, releasedAgent, config)
				assert.Equal(t, reports, []string{
					"[INFO] Successfully downloaded file file:///docker-compose/" + tt.file + " to " +
						r.GetStateDirectory() + "/app_workdir/cache/docker_compose/" + project + "/compose.yml",
					"[INFO] Started compose project " + project,
				})

				statePath := composeStatePath(r, project)
				_, err := r.Exec("test", "-e", statePath)
				assert.True(t, err != nil)

				deployedContainers := containers()

				// the upgraded agent adopts the containers without re-applying the project, and records their state
				reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
				assert.Empty(t, reports)
				assert.Equal(t, containers(), deployedContainers)
				r.MustExec("test", "-f", statePath)

				reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
				assert.Empty(t, reports)
				assert.Equal(t, containers(), deployedContainers)

				// drift is detected against the recorded state
				r.MustExec("docker", "rm", "--force", project+"-redis-1")

				reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
				assert.Equal(t, reports, []string{
					"[WARN] Compose project " + project + " is not in the desired state. Re-applying project",
					"[INFO] Started compose project " + project,
				})
			})
		}
	}
}

func Test_ComposeWithParameterizedProject(t *testing.T) {
	r := runner.New(t)

	const project = "project-param"
	defer r.MustExec("docker", "compose", "-p", project, "down", "--remove-orphans", "--volumes", "--timeout", "60")

	dockerComposeBundle := configuration.DockerComposeBundle{
		Projects: []configuration.Compose{
			{
				Name: "$(project_name)",
				File: "file:///docker-compose/$(compose_file)",
			},
		},
	}
	dockerComposeBundle.Enabled = true

	config := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleParameters, configuration.BundleDockerCompose},
		BundleData: configuration.BundleData{
			Parameters: &configuration.ParametersBundle{
				Metadata: configuration.Metadata{Enabled: true},
				Parameters: []configuration.Parameter{
					{Key: "project_name", Value: project},
					{Key: "compose_file", Value: "compose-nobuild.yml"},
				},
			},
			DockerCompose: &dockerComposeBundle,
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, config)
	expectedReports := []string{
		"[INFO] Successfully downloaded file file:///docker-compose/compose-nobuild.yml to " + r.GetStateDirectory() + "/app_workdir/cache/docker_compose/" + project + "/compose.yml",
		"[INFO] Started compose project " + project,
	}
	assert.Equal(t, reports, expectedReports)

	reports, _ = configuration.ExecuteTestConfigInDocker(r, config)
	assert.Empty(t, reports)
}
