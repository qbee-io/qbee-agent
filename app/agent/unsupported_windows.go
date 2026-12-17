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

package agent

import (
	"errors"
	"fmt"
	"os"
)

// notifyUpdateSignal does nothing, as Windows has no counterpart of SIGUSR1.
func notifyUpdateSignal(_ chan<- os.Signal) {}

// SealSecret is not supported on Windows.
func (agent *Agent) SealSecret(_ []byte) ([]byte, error) {
	return nil, fmt.Errorf("TPM is not supported on Windows: %w", errors.ErrUnsupported)
}

// UnsealSecret is not supported on Windows.
func (agent *Agent) UnsealSecret(_ []byte) ([]byte, error) {
	return nil, fmt.Errorf("TPM is not supported on Windows: %w", errors.ErrUnsupported)
}
