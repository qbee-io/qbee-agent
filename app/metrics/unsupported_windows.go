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

package metrics

import (
	"context"
	"errors"
	"fmt"
)

// CollectCPU is not implemented on Windows yet.
func CollectCPU(_ context.Context) (*CPUValues, error) {
	return nil, fmt.Errorf("CPU metrics are not supported on Windows: %w", errors.ErrUnsupported)
}

// CollectFilesystem is not implemented on Windows yet.
func CollectFilesystem(_ context.Context) ([]Metric, error) {
	return nil, fmt.Errorf("filesystem metrics are not supported on Windows: %w", errors.ErrUnsupported)
}

// CollectLoadAverage is not available on Windows.
func CollectLoadAverage(_ context.Context) ([]Metric, error) {
	return nil, fmt.Errorf("load average metrics are not supported on Windows: %w", errors.ErrUnsupported)
}

// CollectMemory is not implemented on Windows yet.
func CollectMemory(_ context.Context) ([]Metric, error) {
	return nil, fmt.Errorf("memory metrics are not supported on Windows: %w", errors.ErrUnsupported)
}

// CollectNetwork is not implemented on Windows yet.
func CollectNetwork(_ context.Context) ([]Metric, error) {
	return nil, fmt.Errorf("network metrics are not supported on Windows: %w", errors.ErrUnsupported)
}

// CollectTemperature is not available on Windows.
func CollectTemperature(_ context.Context) ([]Metric, error) {
	return nil, fmt.Errorf("temperature metrics are not supported on Windows: %w", errors.ErrUnsupported)
}
