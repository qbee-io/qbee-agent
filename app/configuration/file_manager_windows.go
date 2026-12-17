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

package configuration

import (
	"errors"
	"fmt"
	"os"
)

// errFileManagerUnsupported is returned by the parts of the file manager which are not implemented on Windows yet.
var errFileManagerUnsupported = fmt.Errorf("file management is not supported on Windows: %w", errors.ErrUnsupported)

// installPartialDownload is not implemented on Windows yet.
func installPartialDownload(_, _ *os.Root, _ *os.File, _ string, _ *fileCreateData) error {
	return errFileManagerUnsupported
}

// createFile is not implemented on Windows yet.
func createFile(_ string, _ *fileCreateData, _ os.FileMode, _ bool) (*os.File, error) {
	return nil, errFileManagerUnsupported
}

// writeFileAnchored is not implemented on Windows yet.
func writeFileAnchored(_ string, _ []byte, _, _ os.FileMode) error {
	return errFileManagerUnsupported
}

// determineFileCreateData is not implemented on Windows yet.
func determineFileCreateData(_ string) (*fileCreateData, error) {
	return nil, errFileManagerUnsupported
}

// diskSpaceAvailable is not implemented on Windows yet.
func diskSpaceAvailable(_ string) (int64, error) {
	return 0, errFileManagerUnsupported
}

// verifyOwnedByAgent is not implemented on Windows yet.
func verifyOwnedByAgent(_ *os.Root) error {
	return errFileManagerUnsupported
}
