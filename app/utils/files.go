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

	"golang.org/x/sys/unix"
)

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
//  1. "<name>.lock" is created exclusively (O_EXCL).
//  2. The data is written to the lock file and synced to disk.
//  3. The lock file is renamed over the file, and the directory is synced, so that the rename is durable as well.
//
// If writing fails, the lock file is removed and the file is left unchanged.
//
// Unlike git, concurrent writes are serialized with an advisory lock (flock) on the directory, held for the whole
// write. The kernel releases it when its process exits, so it can't be left behind by a crash. A lock file found
// while holding it was therefore left by an interrupted write, and is removed.
//
// All operations go through root, so symlinks can't redirect the write outside of it. The lock file is created with
// O_NOFOLLOW, and the rename replaces a symlink at name instead of following it.
func WriteFileAtomicRoot(root *os.Root, name string, data []byte, perm os.FileMode) error {
	lockName := name + ".lock"

	dir, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("error opening directory: %w", err)
	}
	defer func() { _ = dir.Close() }()

	if err := flock(dir, unix.LOCK_EX); err != nil {
		return fmt.Errorf("error locking directory: %w", err)
	}
	defer func() { _ = flock(dir, unix.LOCK_UN) }()

	// remove a lock file left by an interrupted write (a symlink is removed, not followed)
	if err := root.Remove(lockName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("error removing stale lock file %s: %w", lockName, err)
	}

	lockFile, err := root.OpenFile(lockName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, perm)
	if err != nil {
		return fmt.Errorf("error creating lock file %s: %w", lockName, err)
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

	if err := dir.Sync(); err != nil {
		return fmt.Errorf("error syncing directory: %w", err)
	}

	return nil
}

// flock applies the advisory lock operation how to file, retrying when interrupted by a signal.
func flock(file *os.File, how int) error {
	for {
		err := unix.Flock(int(file.Fd()), how)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
