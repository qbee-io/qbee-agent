// Copyright 2023 qbee.io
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

//go:build linux

package metrics

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"go.qbee.io/agent/app/inventory/linux"
	"go.qbee.io/agent/app/utils/files"
)

// CollectCPU returns CPU metrics.
func CollectCPU(ctx context.Context) (*CPUValues, error) {
	filePath := filepath.Join(linux.ProcFS, "stat")

	buf, err := files.Read(ctx, files.KernelVirtualFSReadTimeout, 512, filePath)
	if err != nil {
		return nil, fmt.Errorf("error reading %s: %w", filePath, err)
	}

	// since we are reading limited number of bytes, we need to check that we have newline
	newline := bytes.IndexByte(buf, '\n')
	if newline == -1 {
		newline = len(buf)
	}
	firstLine := string(buf[:newline])

	lineFields := strings.Fields(firstLine)
	fields := []string{"user", "nice", "system", "idle", "iowait", "irq"}
	fieldValues := make(map[string]uint64)

	for i, field := range fields {
		if fieldValues[field], err = strconv.ParseUint(lineFields[i+1], 10, 64); err != nil {
			return nil, fmt.Errorf("error parsing %s field in %s: %w", field, filePath, err)
		}
	}

	return &CPUValues{
		User:   float64(fieldValues["user"]),
		Nice:   float64(fieldValues["nice"]),
		System: float64(fieldValues["system"]),
		Idle:   float64(fieldValues["idle"]),
		IOWait: float64(fieldValues["iowait"]),
		IRQ:    float64(fieldValues["irq"]),
	}, nil
}
