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
	"encoding/json"
	"slices"
	"testing"

	"go.qbee.io/agent/app/utils/assert"
)

func Test_parseComposeConfigHashes(t *testing.T) {
	hashes, err := parseComposeConfigHashes("web abc123\nredis def456\n\n")
	assert.NoError(t, err)
	assert.Equal(t, hashes, map[string]string{"web": "abc123", "redis": "def456"})

	_, err = parseComposeConfigHashes("garbage\n")
	assert.NotEmpty(t, err)
}

func Test_parseComposeContainers(t *testing.T) {
	output := "p-web-1\tweb\tabc\tFalse\trunning\tUp 2 minutes\n" +
		"p-redis-1\tredis\tdef\tFalse\texited\tExited (137) 1 second ago\n" +
		"p-web-run-1\tweb\tabc\tTrue\texited\tExited (0) 1 minute ago\n"

	containers, err := parseComposeContainers(output)
	assert.NoError(t, err)
	assert.Equal(t, containers, []composeContainer{
		{Name: "p-web-1", Service: "web", ConfigHash: "abc", State: "running", Status: "Up 2 minutes"},
		{Name: "p-redis-1", Service: "redis", ConfigHash: "def", State: "exited", Status: "Exited (137) 1 second ago"},
		{Name: "p-web-run-1", Service: "web", ConfigHash: "abc", OneOff: true, State: "exited", Status: "Exited (0) 1 minute ago"},
	})

	containers, err = parseComposeContainers("")
	assert.NoError(t, err)
	assert.Length(t, containers, 0)

	_, err = parseComposeContainers("too\tfew\tfields\n")
	assert.NotEmpty(t, err)
}

func Test_Compose_compareState(t *testing.T) {
	hashes := map[string]string{"web": "hash-web", "redis": "hash-redis"}

	running := func(name, svc, hash string) composeContainer {
		return composeContainer{Name: name, Service: svc, ConfigHash: hash, State: "running", Status: "Up"}
	}

	tests := []struct {
		name          string
		skipRestart   bool
		replicas      map[string]int
		notComparable map[string]bool
		notCounted    map[string]bool
		containers    []composeContainer
		expected      []string
	}{
		{
			name: "in sync",
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{},
		},
		{
			name:     "scaled service in sync",
			replicas: map[string]int{"web": 2},
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-web-2", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{},
		},
		{
			name:       "project not deployed",
			containers: nil,
			expected:   []string{"service redis has 0 of 1 containers", "service web has 0 of 1 containers"},
		},
		{
			name: "outdated configuration",
			containers: []composeContainer{
				running("p-web-1", "web", "old-hash"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"container p-web-1 has outdated configuration for service web"},
		},
		{
			name: "missing service container",
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
			},
			expected: []string{"service redis has 0 of 1 containers"},
		},
		{
			name: "orphan container",
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
				running("p-old-1", "old", "hash-old"),
			},
			expected: []string{"container p-old-1 belongs to service old, which is not defined"},
		},
		{
			name: "one-off containers are ignored",
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
				{Name: "p-old-run-1", Service: "old", ConfigHash: "x", OneOff: true, State: "exited"},
			},
			expected: []string{},
		},
		{
			name: "stopped container",
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				{Name: "p-redis-1", Service: "redis", ConfigHash: "hash-redis", State: "exited", Status: "Exited (137)"},
			},
			expected: []string{"container p-redis-1 is not running (Exited (137))"},
		},
		{
			name:        "stopped container with skip restart",
			skipRestart: true,
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				{Name: "p-redis-1", Service: "redis", ConfigHash: "hash-redis", State: "exited", Status: "Exited (137)"},
			},
			expected: []string{},
		},
		{
			name:        "skip restart still detects configuration drift",
			skipRestart: true,
			containers: []composeContainer{
				{Name: "p-web-1", Service: "web", ConfigHash: "old-hash", State: "exited", Status: "Exited (0)"},
			},
			expected: []string{"container p-web-1 has outdated configuration for service web"},
		},
		{
			name:        "skip restart ignores missing containers",
			skipRestart: true,
			replicas:    map[string]int{"web": 2},
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
			},
			expected: []string{},
		},
		{
			name: "paused container",
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				{Name: "p-redis-1", Service: "redis", ConfigHash: "hash-redis", State: "paused", Status: "Up 2 minutes (Paused)"},
			},
			expected: []string{},
		},
		{
			name:          "config hash is not compared when not comparable",
			notComparable: map[string]bool{"web": true},
			containers: []composeContainer{
				running("p-web-1", "web", "container-specific-hash"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{},
		},
		{
			name:          "services with a non-comparable config hash are still checked for state",
			notComparable: map[string]bool{"web": true},
			containers: []composeContainer{
				{Name: "p-web-1", Service: "web", ConfigHash: "container-specific-hash", State: "exited", Status: "Exited (1)"},
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"container p-web-1 is not running (Exited (1))"},
		},
		{
			name:     "missing replica",
			replicas: map[string]int{"web": 2},
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"service web has 1 of 2 containers"},
		},
		{
			name: "too many replicas",
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
				running("p-web-2", "web", "hash-web"),
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"service web has 2 of 1 containers"},
		},
		{
			name:     "service scaled to zero",
			replicas: map[string]int{"redis": 0},
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
			},
			expected: []string{},
		},
		{
			name: "containers without any label are outdated",
			containers: []composeContainer{
				{Name: "p-web-1", Service: "web", State: "running"},
				running("p-redis-1", "redis", "hash-redis"),
			},
			expected: []string{"container p-web-1 has outdated configuration for service web"},
		},
		{
			name:          "number of containers is not compared for provider services",
			notComparable: map[string]bool{"redis": true},
			notCounted:    map[string]bool{"redis": true},
			containers: []composeContainer{
				running("p-web-1", "web", "hash-web"),
			},
			expected: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desired := make(composeDesiredState)
			for name, hash := range hashes {
				replicas, ok := tt.replicas[name]
				if !ok {
					replicas = 1
				}
				desired[name] = composeServiceState{
					configHash:        hash,
					replicas:          replicas,
					compareReplicas:   !tt.notCounted[name],
					compareConfigHash: !tt.notComparable[name],
				}
			}

			c := Compose{Name: "p", SkipRestart: tt.skipRestart}
			assert.Equal(t, c.compareState(desired, tt.containers), tt.expected)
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

const testComposeProject = `{
  "name": "p",
  "services": {
    "web": {
      "image": "nginx:alpine",
      "deploy": {"replicas": 2, "resources": {"limits": {"memory": "134217728"}}}
    },
    "worker": {
      "image": "alpine:3.20",
      "scale": 3
    },
    "redis": {
      "image": "redis:alpine",
      "deploy": {"resources": {}}
    },
    "disabled": {
      "image": "alpine:3.20",
      "deploy": {"replicas": 0}
    },
    "sidecar": {
      "image": "alpine:3.20",
      "network_mode": "service:web"
    },
    "debugger": {
      "image": "alpine:3.20",
      "pid": "service:web",
      "ipc": "host"
    },
    "backup": {
      "image": "alpine:3.20",
      "volumes_from": ["redis:ro"]
    },
    "external": {
      "image": "alpine:3.20",
      "network_mode": "container:some-container"
    },
    "external-volumes": {
      "image": "alpine:3.20",
      "volumes_from": ["container:other-container"]
    },
    "tools": {
      "image": "alpine:3.20",
      "volumes": [
        {"type": "bind", "source": "/tmp", "target": "/host-tmp", "bind": {}},
        {"type": "image", "source": "busybox:latest", "target": "/bb"}
      ]
    },
    "db": {
      "provider": {"type": "some-plugin"}
    },
    "api": {
      "image": "alpine:3.20",
      "volumes": [{"type": "volume", "source": "data", "target": "/data"}],
      "depends_on": {"db": {"condition": "service_started", "required": true}}
    },
    "frontend": {
      "image": "alpine:3.20",
      "depends_on": {"web": {"condition": "service_started", "required": true}}
    }
  }
}`

func Test_newComposeDesiredState(t *testing.T) {
	services, err := parseComposeProject([]byte(testComposeProject))
	assert.NoError(t, err)

	hashes := make(map[string]string)
	for name := range services {
		hashes[name] = "hash-" + name
	}

	desired, err := newComposeDesiredState(services, hashes)
	assert.NoError(t, err)

	// network_mode referencing a container outside the project (external) doesn't affect the config hash,
	// volumes_from always does (external-volumes). Depending on a provider service (api) affects the config hash,
	// depending on a regular service (frontend) doesn't.
	assert.Equal(t, desired, composeDesiredState{
		"web":              {configHash: "hash-web", replicas: 2, compareReplicas: true, compareConfigHash: true},
		"worker":           {configHash: "hash-worker", replicas: 3, compareReplicas: true, compareConfigHash: true},
		"redis":            {configHash: "hash-redis", replicas: 1, compareReplicas: true, compareConfigHash: true},
		"disabled":         {configHash: "hash-disabled", replicas: 0, compareReplicas: true, compareConfigHash: true},
		"sidecar":          {configHash: "hash-sidecar", replicas: 1, compareReplicas: true, compareConfigHash: false},
		"debugger":         {configHash: "hash-debugger", replicas: 1, compareReplicas: true, compareConfigHash: false},
		"backup":           {configHash: "hash-backup", replicas: 1, compareReplicas: true, compareConfigHash: false},
		"external":         {configHash: "hash-external", replicas: 1, compareReplicas: true, compareConfigHash: true},
		"external-volumes": {configHash: "hash-external-volumes", replicas: 1, compareReplicas: true, compareConfigHash: false},
		"tools":            {configHash: "hash-tools", replicas: 1, compareReplicas: true, compareConfigHash: false},
		"db":               {configHash: "hash-db", replicas: 1, compareReplicas: false, compareConfigHash: false},
		"api":              {configHash: "hash-api", replicas: 1, compareReplicas: true, compareConfigHash: false},
		"frontend":         {configHash: "hash-frontend", replicas: 1, compareReplicas: true, compareConfigHash: true},
	})

	delete(hashes, "web")
	_, err = newComposeDesiredState(services, hashes)
	assert.NotEmpty(t, err)

	_, err = parseComposeProject([]byte("not json"))
	assert.NotEmpty(t, err)
}

func Test_composeService(t *testing.T) {
	tests := []struct {
		name           string
		config         string
		replicas       int
		hashComparable bool
	}{
		{name: "default", config: `{}`, replicas: 1, hashComparable: true},
		{name: "scale", config: `{"scale": 3}`, replicas: 3, hashComparable: true},
		{name: "deploy replicas", config: `{"deploy": {"replicas": 2}}`, replicas: 2, hashComparable: true},
		{name: "zero replicas", config: `{"deploy": {"replicas": 0}}`, replicas: 0, hashComparable: true},
		{name: "deploy without replicas", config: `{"deploy": {"resources": {}}}`, replicas: 1, hashComparable: true},
		{name: "network_mode service", config: `{"network_mode": "service:vpn"}`, replicas: 1},
		{name: "ipc service", config: `{"ipc": "service:app"}`, replicas: 1},
		{name: "pid service", config: `{"pid": "service:app"}`, replicas: 1},
		{name: "volumes_from service", config: `{"volumes_from": ["app"]}`, replicas: 1},
		{name: "network_mode host", config: `{"network_mode": "host"}`, replicas: 1, hashComparable: true},
		{name: "network_mode container", config: `{"network_mode": "container:vpn"}`, replicas: 1, hashComparable: true},
		{name: "volumes_from container", config: `{"volumes_from": ["container:app"]}`, replicas: 1},
		{name: "image volume", config: `{"volumes": [{"type": "image", "source": "busybox"}]}`, replicas: 1},
		{name: "named volume", config: `{"volumes": [{"type": "volume", "source": "data"}]}`, replicas: 1, hashComparable: true},
		{name: "provider", config: `{"provider": {"type": "some-plugin"}}`, replicas: 1},
		{name: "use_api_socket", config: `{"use_api_socket": true}`, replicas: 1},
		{name: "use_api_socket disabled", config: `{"use_api_socket": false}`, replicas: 1, hashComparable: true},
		{name: "models", config: `{"models": {"llm": null}}`, replicas: 1},
		{name: "models with variables", config: `{"models": {"llm": {"endpoint_var": "AI_URL"}}}`, replicas: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var service composeService
			assert.NoError(t, json.Unmarshal([]byte(tt.config), &service))

			assert.Equal(t, service.replicas(), tt.replicas)
			assert.Equal(t, service.configHashComparable(nil), tt.hashComparable)
		})
	}
}
