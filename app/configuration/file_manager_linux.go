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

package configuration

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// installPartialDownload sets ownership of the verified partialFile and renames it to dst.
//
// The rename is issued with renameat(2) against the already-open directory descriptors, so neither
// the staging directory nor dst's directory is resolved by name at rename time. That removes the
// window in which either could be swapped for a symlink or another directory after being verified
// (CWE-59, CWE-367).
func installPartialDownload(dstRoot, partialDir *os.Root, partialFile *os.File, dst string, fileCreateData *fileCreateData) error {
	if err := partialFile.Chown(fileCreateData.uid, fileCreateData.gid); err != nil {
		return fmt.Errorf("error setting owner on %s: %w", dst, err)
	}

	if err := partialFile.Chmod(fileManagerDefaultFilePermission); err != nil {
		return fmt.Errorf("error setting permissions on %s: %w", dst, err)
	}

	partialDirFile, err := partialDir.Open(".")
	if err != nil {
		return fmt.Errorf("error opening partial download directory for %s: %w", dst, err)
	}
	defer func() { _ = partialDirFile.Close() }()

	dstDirFile, err := dstRoot.Open(".")
	if err != nil {
		return fmt.Errorf("error opening destination directory for %s: %w", dst, err)
	}
	defer func() { _ = dstDirFile.Close() }()

	oldName := filepath.Base(partialFile.Name())

	err = unix.Renameat(int(partialDirFile.Fd()), oldName, int(dstDirFile.Fd()), filepath.Base(dst))
	if err != nil {
		return fmt.Errorf("error renaming partial download to %s: %w", dst, err)
	}

	return nil
}

// createFile under provided path and with provided uid and gid.
//
// The directory is opened via makeDirectoriesAnchored and the file is created through that
// os.Root, so no path-based lookup happens between directory creation and file open. A
// pre-existing symlink at the final component is rejected explicitly, since os.Root follows
// symlinks that stay within the root. Together this closes the TOCTOU window in which a
// directory component or the destination itself could be swapped for a symlink after being
// checked (CWE-59, CWE-367).
func createFile(path string, fileCreateData *fileCreateData, permission os.FileMode, truncate bool) (*os.File, error) {
	dirPath := filepath.Dir(path)
	name := filepath.Base(path)

	root, err := makeDirectoriesAnchored(dirPath, fileManagerDefaultDirectoryPermission, fileCreateData.uid, fileCreateData.gid)
	if err != nil {
		return nil, fmt.Errorf("error opening destination directory for %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()

	if info, lerr := root.Lstat(name); lerr == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("error creating file %s: %s is not a regular file", path, name)
	} else if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
		return nil, fmt.Errorf("error creating file %s: %w", path, lerr)
	}

	openFlags := os.O_RDWR | os.O_CREATE | unix.O_NOFOLLOW

	if truncate {
		openFlags = openFlags | os.O_TRUNC
	}

	file, err := root.OpenFile(name, openFlags, permission)
	if err != nil {
		return nil, fmt.Errorf("error creating file %s: %w", path, err)
	}

	if info, serr := file.Stat(); serr != nil {
		_ = file.Close()
		return nil, fmt.Errorf("error creating file %s: %w", path, serr)
	} else if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("error creating file %s: %s is not a regular file", path, name)
	}

	if err = file.Chown(fileCreateData.uid, fileCreateData.gid); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("error setting owner on %s: %w", path, err)
	}

	return file, nil
}

// writeFileAnchored (over)writes name under path with data.
//
// The directory is opened via makeDirectoriesAnchored and the write goes through that os.Root, with
// a pre-existing symlink at the final component rejected explicitly, so neither a directory
// component nor the destination file can be swapped for a symlink to redirect the write (CWE-59,
// CWE-367). Used for agent-managed state files whose directory may not exist yet.
func writeFileAnchored(path string, data []byte, dirPermission, filePermission os.FileMode) error {
	dirPath := filepath.Dir(path)
	name := filepath.Base(path)

	root, err := makeDirectoriesAnchored(dirPath, dirPermission, os.Geteuid(), os.Getegid())
	if err != nil {
		return fmt.Errorf("error opening directory for %s: %w", path, err)
	}
	defer func() { _ = root.Close() }()

	if info, lerr := root.Lstat(name); lerr == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("error writing file %s: %s is not a regular file", path, name)
	} else if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
		return fmt.Errorf("error writing file %s: %w", path, lerr)
	}

	// Open without O_TRUNC and with O_NONBLOCK so that if the destination was replaced by a FIFO
	// between the Lstat check above and this open, the open doesn't block waiting for a reader and
	// doesn't write any data into a pipe before the regular-file check below runs. Only after
	// confirming the opened descriptor refers to a regular file do we truncate and write to it,
	// closing the TOCTOU window between the check and the open (CWE-367).
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, filePermission)
	if err != nil {
		return fmt.Errorf("error writing file %s: %w", path, err)
	}

	if info, serr := file.Stat(); serr != nil {
		_ = file.Close()
		return fmt.Errorf("error writing file %s: %w", path, serr)
	} else if !info.Mode().IsRegular() {
		_ = file.Close()
		return fmt.Errorf("error writing file %s: %s is not a regular file", path, name)
	}

	if truncErr := file.Truncate(0); truncErr != nil {
		_ = file.Close()
		return fmt.Errorf("error writing file %s: %w", path, truncErr)
	}

	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("error writing file %s: %w", path, writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("error closing file %s: %w", path, closeErr)
	}

	return nil
}

// determineFileCreateData detects uid and gid for the path.
func determineFileCreateData(dst string) (*fileCreateData, error) {

	var fileStat unix.Stat_t
	if err := unix.Stat(dst, &fileStat); err != nil {
		// if path doesn't exist, try to determine owner of the parent directory
		if errors.Is(err, fs.ErrNotExist) {
			parentDirPath := filepath.Dir(dst)

			if parentDirPath == dst {
				// this should never happen, but in case it does, use the process uid/gid
				return &fileCreateData{
					path: dst,
					uid:  os.Geteuid(),
					gid:  os.Getgid(),
				}, nil
			}

			return determineFileCreateData(parentDirPath)
		}

		return nil, fmt.Errorf("cannot check file create data: %s - %w", dst, err)
	}

	// if file exists, use its uid/gid
	return &fileCreateData{
		uid:  int(fileStat.Uid),
		gid:  int(fileStat.Gid),
		path: dst,
	}, nil
}

// diskSpaceAvailable returns the number of free bytes on the filesystem containing path.
func diskSpaceAvailable(path string) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil {
		return 0, fmt.Errorf("cannot check disk space: %s - %w", path, err)
	}

	return int64(stat.Bavail) * int64(stat.Bsize), nil
}

// verifyOwnedByAgent fails if dir isn't owned by the agent's effective user, e.g. because it was
// swapped out right after being created.
func verifyOwnedByAgent(dir *os.Root) error {
	dirFile, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dirFile.Close() }()

	var stat unix.Stat_t
	if err = unix.Fstat(int(dirFile.Fd()), &stat); err != nil {
		return err
	}

	if int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("not owned by the agent")
	}

	return nil
}
