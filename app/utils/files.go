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
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// lockSuffix is the suffix of the file WriteFileAtomicRoot writes the new contents to.
const lockSuffix = ".lock"

// WriteFileAtomic replaces the file at path with data, so that the file has either its previous or its new contents,
// also after a crash or a power loss. The directory of path must exist.
//
// path must be clean (see filepath.Clean), e.g. as returned by filepath.Join. filepath.Dir and filepath.Base work on
// the path as text, while the kernel follows symlinks, so they could select another file than the kernel would:
// "dir/sub/" would write "dir/sub/sub", and "dir/link/../file" would write "dir/file" rather than a file next to
// the target of the symlink.
//
// See WriteFileAtomicRoot for details.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	if path != filepath.Clean(path) {
		return fmt.Errorf("error writing file %s: path isn't clean (expected %s)", path, filepath.Clean(path))
	}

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
// It follows git's lockfile API (https://git-scm.com/docs/api-lockfile): the new contents are written to a separate
// file, "<name>.lock", which then replaces the file in a single rename. The steps are:
//  1. Lock the directory, so that only one write runs in it at a time (see lockDirectory).
//  2. Remove "<name>.lock" if it exists. No other write is running, so it was left by a write that was interrupted
//     by a crash or power loss.
//  3. Create "<name>.lock", write the data to it and sync it to disk.
//  4. Rename "<name>.lock" to name, and sync the directory, so that the rename is on disk as well.
//
// If writing fails, "<name>.lock" is removed and the file is left unchanged. If only syncing the directory in step 4
// fails, the file has already been replaced, but the replacement may not survive a power loss. An error is returned
// in that case too, as the write isn't durable. Writing the same data again is safe.
//
// Git uses the existence of "<name>.lock" as the lock, and refuses to write while it exists. That doesn't work for
// the agent: a "<name>.lock" left by a power loss would block writing the file forever. The directory lock is
// released by the kernel when the process exits, so it can't be left behind, and it makes step 2 safe.
//
// name must be a file directly in root, not a path: the directory that is locked and synced is root, so it has to
// be the directory containing the file. Use WriteFileAtomic for paths. name can't end with ".lock" either, as that
// file could be removed as a leftover "<name>.lock" when writing another file.
//
// All operations go through root, so symlinks can't redirect the write outside of it. "<name>.lock" is created with
// O_NOFOLLOW, and the rename replaces a symlink at name instead of following it.
func WriteFileAtomicRoot(root *os.Root, name string, data []byte, perm os.FileMode) error {
	if name == "" || name == "." || name == ".." || name != filepath.Base(name) {
		return fmt.Errorf("%q is not a file name", name)
	}

	if strings.HasSuffix(name, lockSuffix) {
		return fmt.Errorf("%q ends with %s, which is reserved for lock files", name, lockSuffix)
	}

	lockName := name + lockSuffix

	dir, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("error opening directory: %w", err)
	}
	defer func() { _ = dir.Close() }()

	// 1. lock the directory
	unlock, err := lockDirectory(dir)
	if err != nil {
		return fmt.Errorf("error locking directory: %w", err)
	}
	defer unlock()

	// 2. remove a lock file left by an interrupted write (a symlink is removed, not followed)
	if err := root.Remove(lockName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("error removing stale lock file %s: %w", lockName, err)
	}

	// 3. write the new contents to the lock file
	lockFile, err := root.OpenFile(lockName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, perm)
	if err != nil {
		return fmt.Errorf("error creating lock file %s: %w", lockName, err)
	}

	_, writeErr := lockFile.Write(data)
	if writeErr == nil {
		writeErr = lockFile.Sync()
	}
	closeErr := lockFile.Close()

	// 4. replace the file with the lock file
	if writeErr == nil && closeErr == nil {
		writeErr = root.Rename(lockName, name)
	}

	if writeErr != nil || closeErr != nil {
		_ = root.Remove(lockName)
		return errors.Join(writeErr, closeErr)
	}

	if err := dir.Sync(); err != nil {
		return fmt.Errorf("file replaced, but syncing the directory failed: %w", err)
	}

	return nil
}

// lockTimeout is how long lockDirectory waits for another write in the same directory. A variable, so that tests
// can shorten it.
var lockTimeout = 30 * time.Second

// errLockTimeout is returned when the directory stays locked for longer than lockTimeout.
var errLockTimeout = errors.New("timed out waiting for the directory lock")

// lockDirectory locks dir for this process, and returns a function that releases the lock.
//
// It uses flock(2). The lock only excludes other callers of lockDirectory: it doesn't prevent other access to the
// directory. Separately opened descriptors of the same directory exclude each other, also within one process. The
// kernel releases the lock when the process exits, so a crash can't leave it behind.
//
// Hold the lock only for the write itself, and never call anything that may take it again (e.g. another write to
// the same directory) while holding it. Instead of blocking forever on such a mistake, waiting fails after
// lockTimeout.
func lockDirectory(dir *os.File) (unlock func(), err error) {
	fd := int(dir.Fd())
	deadline := time.Now().Add(lockTimeout)
	wait := time.Millisecond

	for {
		// with LOCK_NB, flock returns EWOULDBLOCK instead of waiting while another write holds the lock
		err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = unix.Flock(fd, unix.LOCK_UN) }, nil
		}

		// stop on a real error; retry while the lock is held, or when a signal interrupted the call (EINTR)
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			return nil, err
		}

		if time.Now().After(deadline) {
			return nil, errLockTimeout
		}

		// writes hold the lock for milliseconds, so retry quickly at first, backing off to at most 100ms
		time.Sleep(wait)
		wait = min(2*wait, 100*time.Millisecond)
	}
}

// WriteFileSync writes data to a file named by filename and syncs to disk.
func WriteFileSync(name string, data []byte, perm os.FileMode) error {
	var err error
	var f *os.File

	f, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}

	defer func() {
		if err1 := f.Close(); err1 != nil && err == nil {
			err = err1
		}
	}()

	if _, err = f.Write(data); err != nil {
		return err
	}

	if err = f.Sync(); err != nil {
		return err
	}

	return err
}
