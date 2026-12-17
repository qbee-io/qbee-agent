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

type testState struct {
	Value string `json:"value"`
}

// assertNotExist fails the test if path exists.
func assertNotExist(t *testing.T, path string) {
	t.Helper()
	_, err := os.Lstat(path)
	assert.True(t, errors.Is(err, fs.ErrNotExist))
}

// assertContents fails the test if the file at path doesn't contain want.
func assertContents(t *testing.T, path string, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	assert.NoError(t, err)
	assert.Equal(t, string(got), want)
}

func Test_WriteState(t *testing.T) {
	t.Run("records a state that can be read back", func(t *testing.T) {
		stateDir := t.TempDir()

		assert.NoError(t, WriteState(stateDir, "test/state-1", testState{Value: "first"}))

		var got testState
		assert.NoError(t, ReadState(stateDir, "test/state-1", &got))
		assert.Equal(t, got, testState{Value: "first"})
	})

	t.Run("replaces a recorded state", func(t *testing.T) {
		stateDir := t.TempDir()

		assert.NoError(t, WriteState(stateDir, "test/state", testState{Value: strings.Repeat("x", 1000)}))
		assert.NoError(t, WriteState(stateDir, "test/state", testState{Value: "new"}))

		var got testState
		assert.NoError(t, ReadState(stateDir, "test/state", &got))
		assert.Equal(t, got, testState{Value: "new"})
		assertNotExist(t, filepath.Join(stateDir, "test", "state.json.lock"))
	})

	t.Run("stores states only readable by the agent", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "missing", "state")

		assert.NoError(t, WriteState(stateDir, "test/state", testState{}))

		for path, mode := range map[string]os.FileMode{
			stateDir:                        fs.ModeDir | 0700,
			filepath.Join(stateDir, "test"): fs.ModeDir | 0700,
			filepath.Join(stateDir, "test/state.json"): 0600,
		} {
			info, err := os.Lstat(path)
			assert.NoError(t, err)
			// special bits are ignored, as a directory can inherit setgid from its parent (e.g. in TMPDIR)
			assert.Equal(t, info.Mode()&(fs.ModeType|fs.ModePerm), mode)
		}
	})

	t.Run("fails when a file is in the place of the state directory", func(t *testing.T) {
		base := t.TempDir()
		assert.NoError(t, os.WriteFile(filepath.Join(base, "file"), []byte("data"), 0600))

		for _, stateDir := range []string{filepath.Join(base, "file"), filepath.Join(base, "file", "state")} {
			assert.True(t, WriteState(stateDir, "test/state", testState{}) != nil)
		}

		assertContents(t, filepath.Join(base, "file"), "data")
	})

	t.Run("fails on values that can't be encoded", func(t *testing.T) {
		stateDir := t.TempDir()

		assert.True(t, WriteState(stateDir, "test/state", make(chan int)) != nil)
		assertNotExist(t, filepath.Join(stateDir, "test"))
	})

	t.Run("replaces a lock file left by an interrupted write", func(t *testing.T) {
		stateDir := t.TempDir()
		assert.NoError(t, WriteState(stateDir, "test/state", testState{Value: "old"}))
		lockPath := filepath.Join(stateDir, "test", "state.json.lock")
		assert.NoError(t, os.WriteFile(lockPath, []byte("partial"), 0600))

		assert.NoError(t, WriteState(stateDir, "test/state", testState{Value: "new"}))

		var got testState
		assert.NoError(t, ReadState(stateDir, "test/state", &got))
		assert.Equal(t, got, testState{Value: "new"})
		assertNotExist(t, lockPath)
	})

	t.Run("serializes concurrent writes with a lock file left by an interrupted write", func(t *testing.T) {
		stateDir := t.TempDir()
		assert.NoError(t, os.Mkdir(filepath.Join(stateDir, "test"), 0700))
		lockPath := filepath.Join(stateDir, "test", "state.json.lock")
		assert.NoError(t, os.WriteFile(lockPath, []byte("partial"), 0600))

		const writers = 20
		values := make(map[string]bool, writers)
		errs := make(chan error, writers)
		var wg sync.WaitGroup

		for i := range writers {
			value := strings.Repeat(strconv.Itoa(i)+",", 50000)
			values[value] = true

			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- WriteState(stateDir, "test/state", testState{Value: value})
			}()
		}

		wg.Wait()
		close(errs)

		for err := range errs {
			assert.NoError(t, err)
		}

		var got testState
		assert.NoError(t, ReadState(stateDir, "test/state", &got))
		assert.True(t, values[got.Value])
		assertNotExist(t, lockPath)
	})

	t.Run("removes a symlinked lock file without following it", func(t *testing.T) {
		stateDir := t.TempDir()
		victim := filepath.Join(t.TempDir(), "victim")
		assert.NoError(t, os.WriteFile(victim, []byte("victim-content"), 0600))
		assert.NoError(t, os.Mkdir(filepath.Join(stateDir, "test"), 0700))
		assert.NoError(t, os.Symlink(victim, filepath.Join(stateDir, "test", "state.json.lock")))

		assert.NoError(t, WriteState(stateDir, "test/state", testState{Value: "new"}))

		assertContents(t, filepath.Join(stateDir, "test", "state.json"), `{"value":"new"}`)
		assertContents(t, victim, "victim-content")
	})

	t.Run("doesn't follow a namespace symlinked outside of the state directory", func(t *testing.T) {
		stateDir := t.TempDir()
		outside := t.TempDir()
		assert.NoError(t, os.Symlink(outside, filepath.Join(stateDir, "test")))

		assert.True(t, WriteState(stateDir, "test/state", testState{}) != nil)
		assertNotExist(t, filepath.Join(outside, "state.json"))
	})
}

func Test_ReadState(t *testing.T) {
	t.Run("reports a state that wasn't recorded as not existing", func(t *testing.T) {
		stateDir := t.TempDir()
		assert.NoError(t, WriteState(stateDir, "test/other", testState{}))

		var got testState
		for _, stateID := range []string{"test/state", "missing/state"} {
			err := ReadState(stateDir, stateID, &got)
			assert.True(t, errors.Is(err, fs.ErrNotExist))
		}
	})

	t.Run("fails on a state that can't be decoded", func(t *testing.T) {
		stateDir := t.TempDir()
		assert.NoError(t, WriteState(stateDir, "test/state", "a string"))

		var got testState
		err := ReadState(stateDir, "test/state", &got)
		assert.True(t, err != nil)
		assert.False(t, errors.Is(err, fs.ErrNotExist))
	})
}

func Test_DeleteState(t *testing.T) {
	t.Run("deletes a recorded state", func(t *testing.T) {
		stateDir := t.TempDir()
		assert.NoError(t, WriteState(stateDir, "test/state", testState{}))
		assert.NoError(t, WriteState(stateDir, "test/other", testState{}))

		assert.NoError(t, DeleteState(stateDir, "test/state"))

		var got testState
		assert.True(t, errors.Is(ReadState(stateDir, "test/state", &got), fs.ErrNotExist))
		assert.NoError(t, ReadState(stateDir, "test/other", &got))
	})

	t.Run("removes a lock file left by an interrupted write", func(t *testing.T) {
		stateDir := t.TempDir()
		assert.NoError(t, WriteState(stateDir, "test/state", testState{}))
		assert.NoError(t, WriteState(stateDir, "test/other", testState{}))
		for _, name := range []string{"state.json.lock", "orphan.json.lock", "other.json.lock"} {
			assert.NoError(t, os.WriteFile(filepath.Join(stateDir, "test", name), []byte("partial"), 0600))
		}

		// also when the state itself doesn't exist (e.g. the interrupted write was its first)
		assert.NoError(t, DeleteState(stateDir, "test/state"))
		assert.NoError(t, DeleteState(stateDir, "test/orphan"))

		assertNotExist(t, filepath.Join(stateDir, "test", "state.json"))
		assertNotExist(t, filepath.Join(stateDir, "test", "state.json.lock"))
		assertNotExist(t, filepath.Join(stateDir, "test", "orphan.json.lock"))

		// the lock files of other states are left alone
		_, err := os.Stat(filepath.Join(stateDir, "test", "other.json.lock"))
		assert.NoError(t, err)
		var got testState
		assert.NoError(t, ReadState(stateDir, "test/other", &got))
	})

	t.Run("ignores states that don't exist", func(t *testing.T) {
		stateDir := t.TempDir()
		assert.NoError(t, WriteState(stateDir, "test/other", testState{}))

		assert.NoError(t, DeleteState(stateDir, "test/state"))
		assert.NoError(t, DeleteState(stateDir, "missing/state"))
		assertNotExist(t, filepath.Join(stateDir, "missing"))
	})
}

func Test_ListStates(t *testing.T) {
	t.Run("lists the states of a namespace", func(t *testing.T) {
		stateDir := t.TempDir()
		for _, stateID := range []string{"test/b", "test/a", "test/c", "other/d"} {
			assert.NoError(t, WriteState(stateDir, stateID, testState{}))
		}
		assert.NoError(t, DeleteState(stateDir, "test/c"))

		// leftovers of interrupted writes and files not written by this package are ignored
		for _, name := range []string{"e.json.lock", "f.txt", "g.h.json"} {
			assert.NoError(t, os.WriteFile(filepath.Join(stateDir, "test", name), nil, 0600))
		}
		assert.NoError(t, os.Mkdir(filepath.Join(stateDir, "test", "i.json"), 0700))

		ids, err := ListStates(stateDir, "test")
		assert.NoError(t, err)
		assert.Equal(t, ids, []string{"test/a", "test/b"})
	})

	t.Run("lists no states of a namespace without states", func(t *testing.T) {
		ids, err := ListStates(t.TempDir(), "test")
		assert.NoError(t, err)
		assert.Length(t, ids, 0)
	})
}

func Test_invalidStateIDs(t *testing.T) {
	stateDir := t.TempDir()
	invalidIDs := []string{
		"", "test", "/test", "test/", "test/a/b", "../state", "test/..", "test/.", "./state", "test/state.json",
		"test/state.lock", "test/a b", "/etc/passwd", "test/" + strings.Repeat("a", 246), strings.Repeat("a", 246) + "/test",
	}

	for _, stateID := range invalidIDs {
		var got testState
		assert.True(t, WriteState(stateDir, stateID, testState{}) != nil)
		assert.True(t, ReadState(stateDir, stateID, &got) != nil)
		assert.True(t, DeleteState(stateDir, stateID) != nil)
	}

	for _, namespace := range []string{"", ".", "..", "a/b", "/etc"} {
		_, err := ListStates(stateDir, namespace)
		assert.True(t, err != nil)
	}

	entries, err := os.ReadDir(stateDir)
	assert.NoError(t, err)
	assert.Length(t, entries, 0)

	// the longest valid ID, whose lock file name is 255 bytes long
	namespace, name := strings.Repeat("a", 245), strings.Repeat("b", 245)
	longestID := namespace + "/" + name
	assert.NoError(t, WriteState(stateDir, longestID, testState{Value: "longest"}))

	var got testState
	assert.NoError(t, ReadState(stateDir, longestID, &got))
	assert.Equal(t, got, testState{Value: "longest"})

	ids, err := ListStates(stateDir, namespace)
	assert.NoError(t, err)
	assert.Equal(t, ids, []string{longestID})

	assert.NoError(t, DeleteState(stateDir, longestID))
}

func Test_lockDirectory(t *testing.T) {
	// holdLock locks the namespace directory like a concurrent write would, and returns the function releasing it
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
		stateDir := t.TempDir()
		assert.NoError(t, WriteState(stateDir, "test/state", testState{Value: "old"}))

		release := holdLock(t, filepath.Join(stateDir, "test"))
		// start timing before the releaser, so the measured wait can't be shorter than its delay
		start := time.Now()
		go func() {
			time.Sleep(50 * time.Millisecond)
			release()
		}()

		assert.NoError(t, WriteState(stateDir, "test/state", testState{Value: "new"}))
		assert.True(t, time.Since(start) >= 50*time.Millisecond)

		var got testState
		assert.NoError(t, ReadState(stateDir, "test/state", &got))
		assert.Equal(t, got, testState{Value: "new"})
	})

	t.Run("times out while the lock is held", func(t *testing.T) {
		timeout := lockTimeout
		lockTimeout = 50 * time.Millisecond
		t.Cleanup(func() { lockTimeout = timeout })

		stateDir := t.TempDir()
		assert.NoError(t, WriteState(stateDir, "test/state", testState{Value: "old"}))

		release := holdLock(t, filepath.Join(stateDir, "test"))
		defer release()

		assert.True(t, errors.Is(WriteState(stateDir, "test/state", testState{Value: "new"}), errLockTimeout))
		assert.True(t, errors.Is(DeleteState(stateDir, "test/state"), errLockTimeout))

		var got testState
		assert.NoError(t, ReadState(stateDir, "test/state", &got))
		assert.Equal(t, got, testState{Value: "old"})
		assertNotExist(t, filepath.Join(stateDir, "test", "state.json.lock"))
	})
}
