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
)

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
