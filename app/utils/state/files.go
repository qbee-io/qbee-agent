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

package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// writeFile replaces the file name in root with data, so that the file has either its previous or its new contents,
// also after a crash or a power loss. name must be a file directly in root, which doesn't end with lockSuffix
// (parseID guarantees both).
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
// All operations go through root, so symlinks can't redirect the write outside of it. "<name>.lock" is created with
// O_NOFOLLOW, and the rename replaces a symlink at name instead of following it.
func writeFile(root *os.Root, name string, data []byte) error {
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
	lockFile, err := root.OpenFile(lockName, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, fileMode)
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

// removeFile removes the file name from root, and syncs the directory, so that the file doesn't come back after
// a power loss. Removing a file that doesn't exist isn't an error. A lock file left by an interrupted write of the
// file (see writeFile) is removed as well, as no later write of the file would remove it.
//
// The directory is synced also when the file doesn't exist: an earlier removal may have been interrupted by a crash
// after removing the file, but before syncing the directory.
//
// The directory is locked like in writeFile, so that a removal can't interleave with a write of the same file.
func removeFile(root *os.Root, name string) error {
	dir, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("error opening directory: %w", err)
	}
	defer func() { _ = dir.Close() }()

	unlock, err := lockDirectory(dir)
	if err != nil {
		return fmt.Errorf("error locking directory: %w", err)
	}
	defer unlock()

	// the lock file first, so that failing to remove it leaves the state intact
	for _, fileName := range []string{name + lockSuffix, name} {
		if err := root.Remove(fileName); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	if err := dir.Sync(); err != nil {
		return fmt.Errorf("syncing the directory failed: %w", err)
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

// makeDirectory creates the directory path and its missing parents, like os.MkdirAll, so that they survive a power
// loss: the parent of each directory it creates is synced, and so is the parent of path, also when path exists, for
// the same reasons as in openNamespace.
//
// Parents that already exist aren't synced, as that would take an fsync of every directory up to the filesystem
// root on every write. A parent created by an earlier call that crashed before syncing it may therefore not be
// durable yet. That only happens while the agent creates the directories above its state directory, and the kernel
// writes the parent to disk within seconds anyway: e.g. ext4 commits its journal every 5 seconds, and on ext4 and
// XFS the next fsync commits it as well, since they journal all metadata changes together.
func makeDirectory(path string) error {
	// filepath.Dir of "state/" is "state", not its parent
	path = filepath.Clean(path)

	if err := createDirectory(path); err != nil {
		return err
	}

	return syncPath(filepath.Dir(path))
}

// createDirectory creates the directory path, and its missing parents with makeDirectory. The parent of path isn't
// synced: makeDirectory does that.
func createDirectory(path string) error {
	err := os.Mkdir(path, directoryMode)
	if parent := filepath.Dir(path); errors.Is(err, fs.ErrNotExist) && parent != path {
		// a parent is missing: create it, and try again
		if err = makeDirectory(parent); err == nil {
			err = os.Mkdir(path, directoryMode)
		}
	}

	if errors.Is(err, fs.ErrExist) {
		// the directory may exist already, or there may be a file in its place
		info, statErr := os.Stat(path)
		if statErr != nil {
			return statErr
		}
		if !info.IsDir() {
			return &fs.PathError{Op: "mkdir", Path: path, Err: unix.ENOTDIR}
		}
		return nil
	}

	return err
}

// syncPath flushes the entries of the directory at path to disk.
func syncPath(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()

	return dir.Sync()
}

// syncDirectory flushes the entries of directory name in root to disk.
func syncDirectory(root *os.Root, name string) error {
	dir, err := root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()

	return dir.Sync()
}
