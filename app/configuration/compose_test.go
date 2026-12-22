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
	"slices"
	"testing"

	"go.qbee.io/agent/app/utils/assert"
	"go.qbee.io/agent/app/utils/state"
)

func Test_parseComposeContainers(t *testing.T) {
	// trimmed output of docker inspect (docker 29.10.1)
	dockerOutput := `[{
		"Id": "4f2a",
		"Name": "/p-web-1",
		"State": {"Status": "running", "Running": true, "ExitCode": 0},
		"Config": {"Image": "nginx:alpine", "Labels": {
			"com.docker.compose.project": "p",
			"com.docker.compose.service": "web",
			"com.docker.compose.config-hash": "abc",
			"com.docker.compose.oneoff": "False",
			"com.docker.compose.project.config_files": "/p/a.yml,/p/b.yml"
		}}
	}, {
		"Id": "9c1d",
		"Name": "/p-redis-1",
		"State": {"Status": "exited", "Running": false, "ExitCode": 137},
		"Config": {"Labels": {"com.docker.compose.service": "redis", "com.docker.compose.config-hash": "def"}}
	}]`

	containers, err := parseComposeContainers([]byte(dockerOutput))
	assert.NoError(t, err)
	assert.Equal(t, containers, []composeContainer{
		{Name: "p-web-1", Service: "web", ConfigHash: "abc", ConfigFiles: "/p/a.yml,/p/b.yml", State: "running"},
		{Name: "p-redis-1", Service: "redis", ConfigHash: "def", State: "exited", ExitCode: 137},
	})

	// trimmed output of podman inspect (podman 4.3.1), which doesn't prefix names with a slash
	podmanOutput := `[{
		"Id": "7e3b",
		"Name": "p-web-1",
		"State": {"OciVersion": "1.0.2", "Status": "created", "Running": false, "ExitCode": 0},
		"Config": {"Labels": {"com.docker.compose.service": "web", "com.docker.compose.config-hash": "abc"}}
	}]`

	containers, err = parseComposeContainers([]byte(podmanOutput))
	assert.NoError(t, err)
	assert.Equal(t, containers, []composeContainer{
		{Name: "p-web-1", Service: "web", ConfigHash: "abc", State: "created"},
	})

	// containers without labels
	containers, err = parseComposeContainers([]byte(`[{"Name": "/p-web-1", "State": {"Status": "running"}}]`))
	assert.NoError(t, err)
	assert.Equal(t, containers, []composeContainer{{Name: "p-web-1", State: "running"}})

	// containers of scheduled jobs (docker compose v5.8+) are skipped
	jobOutput := `[{
		"Name": "/p-web-1", "State": {"Status": "running"},
		"Config": {"Labels": {"com.docker.compose.service": "web", "com.docker.compose.oneoff": "False"}}
	}, {
		"Name": "/p-backup-1a2b", "State": {"Status": "exited"},
		"Config": {"Labels": {"com.docker.compose.service": "backup", "com.docker.compose.oneoff": "False",
			"com.docker.job.id": "backup-1a2b"}}
	}]`

	containers, err = parseComposeContainers([]byte(jobOutput))
	assert.NoError(t, err)
	assert.Equal(t, containers, []composeContainer{{Name: "p-web-1", Service: "web", State: "running"}})

	_, err = parseComposeContainers([]byte("p-web-1\tweb\n"))
	assert.NotEmpty(t, err)
}

func Test_composeContainer_status(t *testing.T) {
	assert.Equal(t, composeContainer{State: "exited", ExitCode: 137}.status(), "exited with code 137")
	assert.Equal(t, composeContainer{State: "created"}.status(), "created")
}

func Test_canonicalJSON(t *testing.T) {
	// the same document with differently ordered keys and whitespace, as produced by different compose versions
	a := []byte(`{"services": {"web": {"image": "nginx", "command": null, "cpus": 0.5}}, "name": "p"}`)
	b := []byte("{\n  \"name\": \"p\",\n  \"services\": {\n    \"web\": {\"cpus\": 0.5, \"command\": null, \"image\": \"nginx\"}\n  }\n}\n")

	canonicalA, err := canonicalJSON(a)
	assert.NoError(t, err)
	canonicalB, err := canonicalJSON(b)
	assert.NoError(t, err)

	assert.Equal(t, string(canonicalA), `{"name":"p","services":{"web":{"command":null,"cpus":0.5,"image":"nginx"}}}`)
	assert.Equal(t, string(canonicalB), string(canonicalA))

	// numbers keep their precision, list order and special characters are kept
	canonical, err := canonicalJSON([]byte(`{"mem": 12345678901234567890, "cmd": ["b", "a"], "env": "a<b&c>d=$$"}`))
	assert.NoError(t, err)
	assert.Equal(t, string(canonical), `{"cmd":["b","a"],"env":"a<b&c>d=$$","mem":12345678901234567890}`)

	_, err = canonicalJSON([]byte(`{"a": 1`))
	assert.True(t, err != nil)

	for _, input := range []string{`{"a": 1} {"b": 2}`, `{"a": 1}]`, `{"a": 1}}`} {
		_, err = canonicalJSON([]byte(input))
		assert.True(t, err != nil)
	}

	// whitespace after the document is allowed
	_, err = canonicalJSON([]byte("{\"a\": 1}\n"))
	assert.NoError(t, err)
}

func Test_resolvedChecksum(t *testing.T) {
	// JSON output of different compose versions with the same content has the same checksum
	a := resolvedChecksum([]byte(`{"services": {"web": {"image": "nginx"}}, "name": "p"}`))
	b := resolvedChecksum([]byte("{\n  \"name\": \"p\",\n  \"services\": {\"web\": {\"image\": \"nginx\"}}\n}\n"))
	assert.Equal(t, a, b)

	// docker compose v2.25.0 renders YAML even with --format json, which is used as it is
	yaml := []byte("name: p\nservices:\n  web:\n    image: nginx\n")
	assert.Equal(t, resolvedChecksum(yaml), resolvedChecksum(yaml))
	assert.NotEqual(t, resolvedChecksum(yaml), resolvedChecksum([]byte("name: p\nservices:\n  web:\n    image: redis\n")))
	assert.NotEqual(t, resolvedChecksum(yaml), a)
}

func Test_newComposeDeployedState(t *testing.T) {
	containers := []composeContainer{
		{Name: "p-web-1", Service: "web", ConfigHash: "hash-web"},
		{Name: "p-web-2", Service: "web", ConfigHash: "hash-web"},
		{Name: "p-redis-2", Service: "redis", ConfigHash: "hash-redis-b"},
		{Name: "p-redis-1", Service: "redis", ConfigHash: "hash-redis-a"},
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
	service := &Service{cacheDirectory: t.TempDir(), stateDirectory: t.TempDir()}
	c := Compose{Name: "p"}

	// no state recorded
	recorded, err := c.loadDeployedState(service)
	assert.NoError(t, err)
	assert.True(t, recorded == nil)

	deployed := newComposeDeployedState("sum", []composeContainer{{Name: "p-web-1", Service: "web", ConfigHash: "hash"}})
	assert.NoError(t, c.saveDeployedState(service, deployed))

	recorded, err = c.loadDeployedState(service)
	assert.NoError(t, err)
	assert.Equal(t, recorded, deployed)

	// a state which can't be decoded is loaded as an empty state, so that the project is re-applied
	assert.NoError(t, state.WriteState(service.stateDirectory, deployedStateID("p"), "garbage"))

	recorded, err = c.loadDeployedState(service)
	assert.NoError(t, err)
	assert.Equal(t, recorded, &composeDeployedState{})
}

func Test_Compose_upCommand(t *testing.T) {
	service := &Service{cacheDirectory: "/cache"}

	c := Compose{Name: "p"}
	cmd := c.upCommand(service)

	assert.Equal(t, cmd[:8], []string{
		"docker", "compose",
		"--project-name", "p",
		"--project-directory", "/cache/" + DockerComposeDirectory + "/p/context",
		"--file", "/cache/" + DockerComposeDirectory + "/p/compose.yml",
	})
	assert.Equal(t, cmd[8], "up")
	assert.True(t, slices.Contains(cmd, "--force-recreate"))
}
