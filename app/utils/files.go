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

package utils

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// StaleLockAge is the age after which a lock file of WriteFileAtomic is considered left by an interrupted write.
// Writing a lock file takes milliseconds, so a lock file older than this isn't held by a running write.
const StaleLockAge = time.Minute

// ErrLocked is returned by WriteFileAtomic when the file is being written by another process.
var ErrLocked = errors.New("file is locked by another write")

// WriteFileAtomic replaces the file at path with data, so that the file has either its previous or its new contents,
// also after a crash or a power loss. The directory of path must exist.
//
// See WriteFileAtomicRoot for details.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("error opening directory for %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()

	if err := WriteFileAtomicRoot(root, filepath.Base(path), data, perm); err != nil {
		return fmt.Errorf("error writing file %s: %w", path, err)
	}

	return nil
}

// WriteFileAtomicRoot replaces the file name in root with data, so that the file has either its previous or its new
// contents, also after a crash or a power loss.
//
// It follows git's lockfile API (https://git-scm.com/docs/api-lockfile):
//  1. "<name>.lock" is created exclusively (O_EXCL), which locks the file against concurrent writes.
//  2. The data is written to the lock file and synced to disk.
//  3. The lock file is renamed over the file, and the directory is synced, so that the rename is durable as well.
//
// If writing fails, the lock file is removed and the file is left unchanged. If the lock file exists, ErrLocked is
// returned, unless the lock file was left by an interrupted write: it isn't a regular file, or its modification
// time is more than StaleLockAge away from now. The time is compared in both directions, as devices without a
// real-time clock may boot with a clock that is behind the time the lock file was created at.
//
// All operations go through root, so symlinks can't redirect the write outside of it. The lock file is created with
// O_NOFOLLOW, and the rename replaces a symlink at name instead of following it.
func WriteFileAtomicRoot(root *os.Root, name string, data []byte, perm os.FileMode) error {
	lockName := name + ".lock"

	lockFile, err := createLockFile(root, lockName, perm)
	if err != nil {
		return err
	}

	_, writeErr := lockFile.Write(data)
	if writeErr == nil {
		writeErr = lockFile.Sync()
	}
	closeErr := lockFile.Close()

	if writeErr == nil && closeErr == nil {
		writeErr = root.Rename(lockName, name)
	}

	if writeErr != nil || closeErr != nil {
		_ = root.Remove(lockName)
		return errors.Join(writeErr, closeErr)
	}

	dir, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("error opening directory to sync it: %w", err)
	}
	defer func() { _ = dir.Close() }()

	if err := dir.Sync(); err != nil {
		return fmt.Errorf("error syncing directory: %w", err)
	}

	return nil
}

// createLockFile creates the lock file lockName in root, replacing a stale lock file (see WriteFileAtomicRoot).
func createLockFile(root *os.Root, lockName string, perm os.FileMode) (*os.File, error) {
	const flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL | unix.O_NOFOLLOW

	lockFile, err := root.OpenFile(lockName, flags, perm)
	if !errors.Is(err, fs.ErrExist) {
		return lockFile, err
	}

	info, err := root.Lstat(lockName)
	if err != nil {
		return nil, fmt.Errorf("error checking lock file %s: %w", lockName, err)
	}

	if info.Mode().IsRegular() && time.Since(info.ModTime()).Abs() <= StaleLockAge {
		return nil, fmt.Errorf("%s: %w", lockName, ErrLocked)
	}

	// a symlink is removed, not followed
	if err := root.Remove(lockName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("error removing stale lock file %s: %w", lockName, err)
	}

	return root.OpenFile(lockName, flags, perm)
}
