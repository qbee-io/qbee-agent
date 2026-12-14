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
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.qbee.io/agent/app/utils/assert"
)

func Test_WriteFileAtomic(t *testing.T) {
	const perm = os.FileMode(0640)

	assertContents := func(t *testing.T, path string, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		assert.NoError(t, err)
		assert.Equal(t, string(got), want)
	}

	assertNoLockFile := func(t *testing.T, path string) {
		t.Helper()
		_, err := os.Lstat(path + ".lock")
		assert.True(t, errors.Is(err, fs.ErrNotExist))
	}

	// lockedFile returns the path of a file with contents "old" and a lock file modified at the given time
	lockedFile := func(t *testing.T, modTime time.Time) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "state.json")
		assert.NoError(t, os.WriteFile(path, []byte("old"), perm))
		assert.NoError(t, os.WriteFile(path+".lock", []byte("partial"), perm))
		assert.NoError(t, os.Chtimes(path+".lock", modTime, modTime))
		return path
	}

	t.Run("creates file with requested permissions", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")

		assert.NoError(t, WriteFileAtomic(path, []byte("data"), perm))

		info, err := os.Lstat(path)
		assert.NoError(t, err)
		assert.True(t, info.Mode().IsRegular())
		assert.Equal(t, info.Mode().Perm(), perm)
		assertContents(t, path, "data")
		assertNoLockFile(t, path)
	})

	t.Run("replaces existing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		assert.NoError(t, os.WriteFile(path, []byte("much-longer-original-content"), perm))

		assert.NoError(t, WriteFileAtomic(path, []byte("new"), perm))

		assertContents(t, path, "new")
		assertNoLockFile(t, path)
	})

	t.Run("requires existing directory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing", "state.json")

		assert.True(t, WriteFileAtomic(path, []byte("data"), perm) != nil)
	})

	t.Run("fails while another write holds the lock", func(t *testing.T) {
		path := lockedFile(t, time.Now())

		err := WriteFileAtomic(path, []byte("data"), perm)
		assert.True(t, errors.Is(err, ErrLocked))

		assertContents(t, path, "old")
		assertContents(t, path+".lock", "partial")
	})

	t.Run("replaces lock file left by an interrupted write", func(t *testing.T) {
		path := lockedFile(t, time.Now().Add(-2*StaleLockAge))

		assert.NoError(t, WriteFileAtomic(path, []byte("data"), perm))

		assertContents(t, path, "data")
		assertNoLockFile(t, path)
	})

	t.Run("replaces lock file from the future after the clock went back", func(t *testing.T) {
		path := lockedFile(t, time.Now().Add(2*StaleLockAge))

		assert.NoError(t, WriteFileAtomic(path, []byte("data"), perm))

		assertContents(t, path, "data")
		assertNoLockFile(t, path)
	})

	t.Run("removes symlinked lock file without following it", func(t *testing.T) {
		base := t.TempDir()
		victim := filepath.Join(base, "victim")
		assert.NoError(t, os.WriteFile(victim, []byte("victim-content"), 0600))

		path := filepath.Join(base, "state.json")
		assert.NoError(t, os.Symlink(victim, path+".lock"))

		assert.NoError(t, WriteFileAtomic(path, []byte("data"), perm))

		assertContents(t, path, "data")
		assertContents(t, victim, "victim-content")
		assertNoLockFile(t, path)
	})
}
