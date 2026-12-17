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

//go:build windows

package inventory

import (
	"context"
	"errors"
	"fmt"
)

// CollectPortsInventory is not implemented on Windows yet.
func CollectPortsInventory(_ context.Context) (*Ports, error) {
	return nil, fmt.Errorf("ports inventory is not supported on Windows: %w", errors.ErrUnsupported)
}

// CollectProcessesInventory is not implemented on Windows yet.
func CollectProcessesInventory(_ context.Context) (*Processes, error) {
	return nil, fmt.Errorf("processes inventory is not supported on Windows: %w", errors.ErrUnsupported)
}

// CollectSystemInventory is not implemented on Windows yet.
func CollectSystemInventory(_ context.Context) (*System, error) {
	return nil, fmt.Errorf("system inventory is not supported on Windows: %w", errors.ErrUnsupported)
}

// CollectUsersInventory is not implemented on Windows yet.
func CollectUsersInventory() (*Users, error) {
	return nil, fmt.Errorf("users inventory is not supported on Windows: %w", errors.ErrUnsupported)
}
