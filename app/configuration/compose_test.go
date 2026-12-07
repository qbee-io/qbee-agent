// Copyright 2026 qbee.io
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
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.qbee.io/agent/app/utils/assert"
)

func Test_parseComposeContainers(t *testing.T) {
	output := "p-web-1\tweb\tabc\tFalse\t/p/compose.resolved.json\trunning\tUp 2 minutes\n" +
		"p-redis-1\tredis\tdef\tFalse\t/p/compose.resolved.json\texited\tExited (137) 1 second ago\n" +
		"p-web-run-1\tweb\tabc\tTrue\t/p/compose.resolved.json\texited\tExited (0) 1 minute ago\n"

	containers, err := parseComposeContainers(output)
	assert.NoError(t, err)
	assert.Equal(t, containers, []composeContainer{
		{Name: "p-web-1", Service: "web", ConfigHash: "abc", ConfigFiles: "/p/compose.resolved.json",
			State: "running", Status: "Up 2 minutes"},
		{Name: "p-redis-1", Service: "redis", ConfigHash: "def", ConfigFiles: "/p/compose.resolved.json",
			State: "exited", Status: "Exited (137) 1 second ago"},
		{Name: "p-web-run-1", Service: "web", ConfigHash: "abc", OneOff: true, ConfigFiles: "/p/compose.resolved.json",
			State: "exited", Status: "Exited (0) 1 minute ago"},
	})

	containers, err = parseComposeContainers("")
	assert.NoError(t, err)
	assert.Length(t, containers, 0)

	_, err = parseComposeContainers("too\tfew\tfields\n")
	assert.NotEmpty(t, err)
}

func Test_newComposeDeployedState(t *testing.T) {
	containers := []composeContainer{
		{Name: "p-web-1", Service: "web", ConfigHash: "hash-web"},
		{Name: "p-web-2", Service: "web", ConfigHash: "hash-web"},
		{Name: "p-web-run-1", Service: "web", ConfigHash: "hash-web", OneOff: true},
		{Name: "p-redis-2", Service: "redis", ConfigHash: "hash-redis-b"},
		{Name: "p-redis-1", Service: "redis", ConfigHash: "hash-redis-a"},
		{Name: "p-tool-run-1", Service: "tool", ConfigHash: "hash-tool", OneOff: true},
	}

	assert.Equal(t, newComposeDeployedState("sum", containers), &composeDeployedState{
		ResolvedChecksum: "sum",
		Services: map[string]composeDeployedService{
			"web":   {ConfigHashes: []string{"hash-web"}, Containers: 2},
			"redis": {ConfigHashes: []string{"hash-redis-a", "hash-redis-b"}, Containers: 2},
		},
	})

	assert.Equal(t, newComposeDeployedState("sum", nil), &composeDeployedState{
		ResolvedChecksum: "sum",
		Services:         map[string]composeDeployedService{},
	})
}

func Test_Compose_deployedState(t *testing.T) {
	service := &Service{cacheDirectory: t.TempDir()}
	c := Compose{Name: "p"}

	// no state recorded
	state, err := c.loadDeployedState(service)
	assert.NoError(t, err)
	assert.True(t, state == nil)

	deployed := newComposeDeployedState("sum", []composeContainer{{Name: "p-web-1", Service: "web", ConfigHash: "hash"}})
	assert.NoError(t, c.saveDeployedState(service, deployed))

	state, err = c.loadDeployedState(service)
	assert.NoError(t, err)
	assert.Equal(t, state, deployed)

	info, err := os.Stat(filepath.Join(service.cacheDirectory, DockerComposeDirectory, "p", composeStateFile))
	assert.NoError(t, err)
	assert.Equal(t, info.Mode().Perm(), os.FileMode(0600))

	// a state which can't be parsed is loaded as an empty state, so that the project is re-applied
	assert.NoError(t, writeFileAnchored(c.deployedStatePath(service), []byte("garbage"), 0700, 0600))

	state, err = c.loadDeployedState(service)
	assert.NoError(t, err)
	assert.Equal(t, state, &composeDeployedState{})
}

func Test_Compose_compareWithoutDeployedState(t *testing.T) {
	const checksum = "sum"

	container := func(name, svc, file, state string) composeContainer {
		return composeContainer{
			Name: name, Service: svc, ConfigHash: "hash-" + svc, ConfigFiles: file, State: state, Status: state,
		}
	}

	tests := []struct {
		name        string
		skipRestart bool
		// containers are deployed from the downloaded (legacy) or resolved compose file (see file below)
		containers []func(projectDir string) composeContainer
		expected   []string
		adopted    bool
	}{
		{
			name:     "not deployed",
			expected: []string{"project is not deployed"},
		},
		{
			name:        "not deployed with skip restart",
			skipRestart: true,
			expected:    []string{},
		},
		{
			name: "only one-off containers",
			containers: []func(string) composeContainer{
				func(dir string) composeContainer {
					c := container("p-web-run-1", "web", dir+"/compose.yml", "exited")
					c.OneOff = true
					return c
				},
			},
			expected: []string{"project is not deployed"},
		},
		{
			name: "deployed by an earlier agent",
			containers: []func(string) composeContainer{
				func(dir string) composeContainer { return container("p-web-1", "web", dir+"/compose.yml", "running") },
				func(dir string) composeContainer {
					return container("p-redis-1", "redis", dir+"/compose.yml", "running")
				},
			},
			expected: []string{},
			adopted:  true,
		},
		{
			name: "deployed by an earlier agent with a stopped container",
			containers: []func(string) composeContainer{
				func(dir string) composeContainer { return container("p-web-1", "web", dir+"/compose.yml", "exited") },
			},
			expected: []string{"container p-web-1 is not running (exited)"},
			adopted:  true,
		},
		{
			name: "deployed by this agent, state lost",
			containers: []func(string) composeContainer{
				func(dir string) composeContainer {
					return container("p-web-1", "web", dir+"/compose.resolved.json", "running")
				},
			},
			expected: []string{"no deployed state is recorded for the project"},
		},
		{
			name: "partially deployed by this agent",
			containers: []func(string) composeContainer{
				func(dir string) composeContainer { return container("p-web-1", "web", dir+"/compose.yml", "running") },
				func(dir string) composeContainer {
					return container("p-redis-1", "redis", dir+"/compose.resolved.json", "running")
				},
			},
			expected: []string{"no deployed state is recorded for the project"},
		},
		{
			name: "deployed from another compose file",
			containers: []func(string) composeContainer{
				func(dir string) composeContainer {
					return container("p-web-1", "web", "/elsewhere/compose.yml", "running")
				},
			},
			expected: []string{"no deployed state is recorded for the project"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &Service{cacheDirectory: t.TempDir()}
			c := Compose{Name: "p", SkipRestart: tt.skipRestart}

			containers := make([]composeContainer, 0, len(tt.containers))
			for _, newContainer := range tt.containers {
				containers = append(containers, newContainer(c.getProjectDirectory(service)))
			}

			drift, err := c.compareWithoutDeployedState(service, checksum, containers)
			assert.NoError(t, err)
			assert.Equal(t, drift, tt.expected)

			state, err := c.loadDeployedState(service)
			assert.NoError(t, err)

			if tt.adopted {
				assert.Equal(t, state, newComposeDeployedState(checksum, containers))
			} else {
				assert.True(t, state == nil)
			}
		})
	}
}

func Test_Compose_compareState(t *testing.T) {
	running := func(name, svc, hash string) composeContainer {
		return composeContainer{Name: name, Service: svc, ConfigHash: hash, State: "running", Status: "Up"}
	}

	deployedState := func(checksum string, webContainers int) *composeDeployedState {
		return &composeDeployedState{
			ResolvedChecksum: checksum,
			Services: map[string]composeDeployedService{
				"web":   {ConfigHashes: []string{"hash-web"}, Containers: webContainers},
				"redis": {ConfigHashes: []string{"hash-redis"}, Containers: 1},
			},
		}
	}

	tests := []struct {
		name        string
		skipRestart bool
		deployed    *composeDeployedState
		containers  []composeContainer
		expected    []string
	}{
		{
			name:     "in sync",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{},
		},
		{
			name:     "scaled service in sync",
			deployed: deployedState("sum", 2),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-web-2", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{},
		},
		{
			name:     "changed configuration",
			deployed: deployedState("old-sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"compose configuration changed since the project was deployed"},
		},
		{
			name:     "incomplete deployment",
			deployed: &composeDeployedState{},
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
			},
			expected: []string{
				"the last deployment of the project didn't complete",
				"container p-web-1 belongs to service web, which was not deployed",
			},
		},
		{
			name:     "container recreated with a different configuration",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "other-hash"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"container p-web-1 of service web has a different configuration than deployed"},
		},
		{
			name:     "containers without labels",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				{Name: "p-web-1", Service: "web", State: "running"},
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"container p-web-1 of service web has a different configuration than deployed"},
		},
		{
			name:     "missing container",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
			},
			expected: []string{"service redis has 0 of 1 containers"},
		},
		{
			name:     "missing replica",
			deployed: deployedState("sum", 2),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"service web has 1 of 2 containers"},
		},
		{
			name:     "too many containers",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-web-2", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"service web has 2 of 1 containers"},
		},
		{
			name:     "orphan container",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
				running("p-old-1", "old", "hash-old"),
			},
			expected: []string{"container p-old-1 belongs to service old, which was not deployed"},
		},
		{
			name:     "one-off containers are ignored",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
				{Name: "p-old-run-1", Service: "old", ConfigHash: "x", OneOff: true, State: "exited"},
			},
			expected: []string{},
		},
		{
			name:     "stopped container",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				{Name: "p-redis-1", Service: "redis", ConfigHash: "hash-redis", State: "exited", Status: "Exited (137)"},
			},
			expected: []string{"container p-redis-1 is not running (Exited (137))"},
		},
		{
			name:     "paused container",
			deployed: deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				{Name: "p-redis-1", Service: "redis", ConfigHash: "hash-redis", State: "paused", Status: "Up 2 minutes (Paused)"},
			},
			expected: []string{},
		},
		{
			name:        "stopped container with skip restart",
			skipRestart: true,
			deployed:    deployedState("sum", 1),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				{Name: "p-redis-1", Service: "redis", ConfigHash: "hash-redis", State: "exited", Status: "Exited (137)"},
			},
			expected: []string{},
		},
		{
			name:        "skip restart ignores missing containers",
			skipRestart: true,
			deployed:    deployedState("sum", 2),
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
			},
			expected: []string{},
		},
		{
			name:        "skip restart still detects configuration drift",
			skipRestart: true,
			deployed:    deployedState("old-sum", 1),
			containers: []composeContainer{
				{Name: "p-web-1", Service: "web", ConfigHash: "other-hash", State: "exited", Status: "Exited (0)"},
			},
			expected: []string{
				"compose configuration changed since the project was deployed",
				"container p-web-1 of service web has a different configuration than deployed",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Compose{Name: "p", SkipRestart: tt.skipRestart}
			assert.Equal(t, c.compareState("sum", tt.deployed, tt.containers), tt.expected)
		})
	}
}

func Test_Compose_upCommand(t *testing.T) {
	service := &Service{cacheDirectory: "/cache"}

	c := Compose{Name: "p"}
	cmd := c.upCommand(service)

	assert.Equal(t, cmd[:8], []string{
		"docker", "compose",
		"--project-name", "p",
		"--project-directory", "/cache/" + DockerComposeDirectory + "/p/context",
		"--file", "/cache/" + DockerComposeDirectory + "/p/compose.resolved.json",
	})
	// force recreate is the default, for backwards compatibility
	assert.True(t, slices.Contains(cmd, "--force-recreate"))

	c = Compose{Name: "p", Recreate: "force"}
	assert.True(t, slices.Contains(c.upCommand(service), "--force-recreate"))

	c = Compose{Name: "p", Recreate: "changed"}
	cmd = c.upCommand(service)
	assert.False(t, slices.Contains(cmd, "--force-recreate"))
}

func Test_Compose_validate(t *testing.T) {
	for _, recreate := range []string{"", "force", "changed"} {
		assert.NoError(t, Compose{Recreate: recreate}.validate())
	}
	assert.NotEmpty(t, Compose{Recreate: "never"}.validate())
}

func Test_inactiveServices(t *testing.T) {
	resolved := []byte(`{"services": {
		"web": {"image": "nginx"},
		"debug": {"image": "nginx", "profiles": ["debug"]},
		"tools": {"image": "nginx", "profiles": ["debug", "tools"]}
	}}`)

	tests := []struct {
		activeProfiles string
		expected       []string
	}{
		{activeProfiles: "", expected: []string{"debug", "tools"}},
		{activeProfiles: "tools", expected: []string{"debug"}},
		{activeProfiles: "other,debug", expected: []string{}},
		{activeProfiles: "*", expected: nil},
	}

	for _, tt := range tests {
		t.Run(tt.activeProfiles, func(t *testing.T) {
			inactive, err := inactiveServices(resolved, tt.activeProfiles)
			assert.NoError(t, err)
			assert.Equal(t, inactive, tt.expected)
		})
	}

	_, err := inactiveServices([]byte("garbage"), "")
	assert.True(t, err != nil)
}
