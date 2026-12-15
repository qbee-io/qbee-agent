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
	"strconv"
	"strings"
	"sync"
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

	t.Run("replaces lock file left by an interrupted write", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		assert.NoError(t, os.WriteFile(path, []byte("old"), perm))
		assert.NoError(t, os.WriteFile(path+".lock", []byte("partial"), perm))

		assert.NoError(t, WriteFileAtomic(path, []byte("data"), perm))

		assertContents(t, path, "data")
		assertNoLockFile(t, path)
	})

	t.Run("serializes concurrent writes with a lock file left by an interrupted write", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		assert.NoError(t, os.WriteFile(path+".lock", []byte("partial"), perm))

		const writers = 20
		payloads := make(map[string]bool, writers)
		errs := make(chan error, writers)
		var wg sync.WaitGroup

		for i := range writers {
			payload := strings.Repeat(strconv.Itoa(i)+",", 50000)
			payloads[payload] = true

			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- WriteFileAtomic(path, []byte(payload), perm)
			}()
		}

		wg.Wait()
		close(errs)

		for err := range errs {
			assert.NoError(t, err)
		}

		got, err := os.ReadFile(path)
		assert.NoError(t, err)
		assert.True(t, payloads[string(got)])
		assertNoLockFile(t, path)
	})

	t.Run("rejects names that aren't a file directly in root", func(t *testing.T) {
		base := t.TempDir()
		assert.NoError(t, os.Mkdir(filepath.Join(base, "sub"), 0700))

		root, err := os.OpenRoot(base)
		assert.NoError(t, err)
		defer func() { _ = root.Close() }()

		for _, name := range []string{"sub/state.json", "", ".", "..", "sub/", "../state.json"} {
			assert.True(t, WriteFileAtomicRoot(root, name, []byte("data"), perm) != nil)
		}

		_, err = os.Lstat(filepath.Join(base, "sub", "state.json"))
		assert.True(t, errors.Is(err, fs.ErrNotExist))
	})

	t.Run("rejects paths that aren't clean", func(t *testing.T) {
		base := t.TempDir()
		assert.NoError(t, os.MkdirAll(filepath.Join(base, "real", "sub"), 0700))
		assert.NoError(t, os.Symlink(filepath.Join(base, "real", "sub"), filepath.Join(base, "link")))

		for _, path := range []string{
			filepath.Join(base, "real", "sub") + "/", // would write real/sub/sub
			base + "/link/../state.json",             // the kernel resolves this to real/state.json
			base + "/./state.json",
			base + "//state.json",
		} {
			assert.True(t, WriteFileAtomic(path, []byte("data"), perm) != nil)
		}

		for _, path := range []string{"state.json", "real/state.json", "real/sub/sub"} {
			_, err := os.Lstat(filepath.Join(base, path))
			assert.True(t, errors.Is(err, fs.ErrNotExist))
		}
	})

	t.Run("rejects names reserved for lock files", func(t *testing.T) {
		base := t.TempDir()
		path := filepath.Join(base, "state.lock")

		assert.True(t, WriteFileAtomic(path, []byte("data"), perm) != nil)

		_, err := os.Lstat(path)
		assert.True(t, errors.Is(err, fs.ErrNotExist))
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

func Test_lockDirectory(t *testing.T) {
	// holdLock locks dir like a concurrent write would, and returns the function releasing it
	holdLock := func(t *testing.T, dir string) func() {
		t.Helper()
		d, err := os.Open(dir)
		assert.NoError(t, err)
		unlock, err := lockDirectory(d)
		assert.NoError(t, err)
		return func() {
			unlock()
			_ = d.Close()
		}
	}

	t.Run("waits for the lock to be released", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "state.json")

		release := holdLock(t, dir)
		// start timing before the releaser, so the measured wait can't be shorter than its delay
		start := time.Now()
		go func() {
			time.Sleep(50 * time.Millisecond)
			release()
		}()

		assert.NoError(t, WriteFileAtomic(path, []byte("data"), 0600))
		assert.True(t, time.Since(start) >= 50*time.Millisecond)

		got, err := os.ReadFile(path)
		assert.NoError(t, err)
		assert.Equal(t, string(got), "data")
	})

	t.Run("times out while the lock is held", func(t *testing.T) {
		timeout := lockTimeout
		lockTimeout = 50 * time.Millisecond
		t.Cleanup(func() { lockTimeout = timeout })

		dir := t.TempDir()
		path := filepath.Join(dir, "state.json")
		assert.NoError(t, os.WriteFile(path, []byte("old"), 0600))

		release := holdLock(t, dir)
		defer release()

		err := WriteFileAtomic(path, []byte("new"), 0600)
		assert.True(t, errors.Is(err, errLockTimeout))

		got, err := os.ReadFile(path)
		assert.NoError(t, err)
		assert.Equal(t, string(got), "old")

		_, err = os.Lstat(path + ".lock")
		assert.True(t, errors.Is(err, fs.ErrNotExist))
	})
}
