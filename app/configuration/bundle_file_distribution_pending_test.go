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

package configuration

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.qbee.io/agent/app/utils/assert"
)

// pendingTest runs file distribution with local files. Its after commands log a tag to a counter file and only
// succeed once the flag file exists.
type pendingTest struct {
	t   *testing.T
	srv *Service
	dir string
}

func newPendingTest(t *testing.T) *pendingTest {
	return &pendingTest{t: t, srv: New(nil, t.TempDir(), t.TempDir()), dir: t.TempDir()}
}

// source writes a source file and returns its file:// reference.
func (p *pendingTest) source(name, contents string) string {
	path := filepath.Join(p.dir, "src", name)
	assert.NoError(p.t, os.MkdirAll(filepath.Dir(path), 0700))
	assert.NoError(p.t, os.WriteFile(path, []byte(contents), 0600))

	return localFileSchema + path
}

func (p *pendingTest) dst(name string) string {
	return filepath.Join(p.dir, name)
}

func (p *pendingTest) command(tag string) string {
	return "echo " + tag + " >> " + p.dst("counter") + " && test -f " + p.dst("flag")
}

func (p *pendingTest) succeedCommands() {
	assert.NoError(p.t, os.WriteFile(p.dst("flag"), nil, 0600))
}

func (p *pendingTest) runs() []string {
	data, _ := os.ReadFile(p.dst("counter"))
	return strings.Fields(string(data))
}

func (p *pendingTest) execute(fileSets ...FileSet) error {
	return FileDistributionBundle{FileSets: fileSets}.Execute(p.t.Context(), p.srv)
}

func (p *pendingTest) markerPath(fileSet FileSet) string {
	name := FileDistributionBundle{FileSets: []FileSet{fileSet}}.pendingMarkerNames()[0]
	return filepath.Join(p.srv.cacheDirectory, FileDistributionPendingDirectory, name)
}

// marker returns the files recorded in the marker of fileSet, or nil if there is no marker.
func (p *pendingTest) marker(fileSet FileSet) map[string]string {
	data, err := os.ReadFile(p.markerPath(fileSet))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	var files map[string]string
	assert.NoError(p.t, err)
	assert.NoError(p.t, json.Unmarshal(data, &files))

	return files
}

func Test_FileDistribution_AfterCommand_RetriedUntilSuccessful(t *testing.T) {
	p := newPendingTest(t)
	fileSet := FileSet{
		Files:        []File{{Source: p.source("file", "v1"), Destination: p.dst("file")}},
		AfterCommand: p.command("run"),
	}

	// the file is replaced, but the after command fails
	assert.True(t, p.execute(fileSet) != nil)
	assert.Equal(t, p.marker(fileSet), map[string]string{p.dst("file"): sha256Hex([]byte("v1"))})

	// the file is in place, but the after command is retried
	assert.True(t, p.execute(fileSet) != nil)

	p.succeedCommands()

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, p.runs(), []string{"run", "run", "run"})
	assert.True(t, p.marker(fileSet) == nil)

	// once successful, the after command only runs again when files change
	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, len(p.runs()), 3)
}

// As after an agent upgrade: the file is in place and there is no marker, so nothing runs.
func Test_FileDistribution_AfterCommand_NotRunWhenFilesAlreadyInPlace(t *testing.T) {
	p := newPendingTest(t)
	fileSet := FileSet{
		Files:        []File{{Source: p.source("file", "v1"), Destination: p.dst("file")}},
		AfterCommand: p.command("run"),
	}

	assert.NoError(t, os.WriteFile(p.dst("file"), []byte("v1"), 0600))

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, len(p.runs()), 0)
}

// A failure between replacing two files of a file set leaves a marker for the file already replaced.
func Test_FileDistribution_AfterCommand_InterruptedBetweenFiles(t *testing.T) {
	p := newPendingTest(t)
	p.succeedCommands()

	fileSet := FileSet{
		Files: []File{
			{Source: p.source("file1", "v1"), Destination: p.dst("file1")},
			{Source: localFileSchema + p.dst("missing"), Destination: p.dst("file2")},
		},
		AfterCommand: p.command("run"),
	}

	assert.True(t, p.execute(fileSet) != nil)
	assert.Equal(t, len(p.runs()), 0)
	assert.Equal(t, p.marker(fileSet), map[string]string{p.dst("file1"): sha256Hex([]byte("v1"))})

	fileSet.Files[1].Source = p.source("file2", "v1")

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, p.runs(), []string{"run"})
	assert.True(t, p.marker(fileSet) == nil)
}

// The marker records the rendered template, not the template source downloaded to the cache.
func Test_FileDistribution_AfterCommand_Template(t *testing.T) {
	p := newPendingTest(t)
	fileSet := FileSet{
		Files:              []File{{Source: p.source("file", "{{key}}"), Destination: p.dst("file"), IsTemplate: true}},
		TemplateParameters: []TemplateParameter{{Key: "key", Value: "rendered"}},
		AfterCommand:       p.command("run"),
	}

	assert.True(t, p.execute(fileSet) != nil)
	assert.Equal(t, p.marker(fileSet), map[string]string{p.dst("file"): sha256Hex([]byte("rendered"))})

	p.succeedCommands()

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, p.runs(), []string{"run", "run"})
}

// When the configuration changes while an after command is pending, only the current after command runs.
func Test_FileDistribution_AfterCommand_ConfigChangedWhilePending(t *testing.T) {
	p := newPendingTest(t)
	fileSet := FileSet{
		Files:        []File{{Source: p.source("v1", "v1"), Destination: p.dst("file")}},
		AfterCommand: p.command("v1"),
	}

	assert.True(t, p.execute(fileSet) != nil)

	// new contents for the same destination take over the marker
	fileSet.Files[0].Source = p.source("v2", "v2")
	fileSet.AfterCommand = p.command("v2")

	assert.True(t, p.execute(fileSet) != nil)
	assert.Equal(t, p.marker(fileSet), map[string]string{p.dst("file"): sha256Hex([]byte("v2"))})

	// only the after command changes: the file is in place, the new after command runs
	fileSet.AfterCommand = p.command("v3")
	p.succeedCommands()

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, p.runs(), []string{"v1", "v2", "v3"})
	assert.True(t, p.marker(fileSet) == nil)
}

// A marker which no longer matches the files, e.g. left behind while the bundle was disabled, is ignored.
func Test_FileDistribution_AfterCommand_StaleMarkerIgnored(t *testing.T) {
	p := newPendingTest(t)
	fileSet := FileSet{
		Files:        []File{{Source: p.source("file", "v2"), Destination: p.dst("file")}},
		AfterCommand: p.command("run"),
	}

	assert.NoError(t, os.WriteFile(p.dst("file"), []byte("v2"), 0600))
	assert.NoError(t, writePendingMarker(p.markerPath(fileSet), map[string]string{p.dst("file"): sha256Hex([]byte("v1"))}))

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, len(p.runs()), 0)
	assert.True(t, p.marker(fileSet) == nil)
}

// A marker recording a file which can't be read, e.g. one no longer configured, is stale and doesn't block the bundle.
func Test_FileDistribution_AfterCommand_MarkerWithUnreadableFileIgnored(t *testing.T) {
	p := newPendingTest(t)
	fileSet := FileSet{
		Files:        []File{{Source: p.source("file", "v1"), Destination: p.dst("file")}},
		AfterCommand: p.command("run"),
	}

	assert.NoError(t, os.WriteFile(p.dst("file"), []byte("v1"), 0600))
	assert.NoError(t, os.Mkdir(p.dst("directory"), 0700))
	assert.NoError(t, writePendingMarker(p.markerPath(fileSet), map[string]string{p.dst("directory"): sha256Hex(nil)}))

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, len(p.runs()), 0)
	assert.True(t, p.marker(fileSet) == nil)
}

// A marker cut short by a power failure can't be read, and is treated as pending.
func Test_FileDistribution_AfterCommand_UnreadableMarkerRunsCommand(t *testing.T) {
	p := newPendingTest(t)
	p.succeedCommands()

	fileSet := FileSet{
		Files:        []File{{Source: p.source("file", "v1"), Destination: p.dst("file")}},
		AfterCommand: p.command("run"),
	}

	assert.NoError(t, os.WriteFile(p.dst("file"), []byte("v1"), 0600))
	assert.NoError(t, os.MkdirAll(filepath.Dir(p.markerPath(fileSet)), 0700))
	assert.NoError(t, os.WriteFile(p.markerPath(fileSet), nil, 0600))

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, p.runs(), []string{"run"})
	assert.True(t, p.marker(fileSet) == nil)
}

// Markers of removed file sets are removed, those of file sets skipped by their pre-condition are kept.
func Test_FileDistribution_AfterCommand_MarkersOfRemovedFileSetsArePruned(t *testing.T) {
	p := newPendingTest(t)
	removed := FileSet{
		Files:        []File{{Source: p.source("removed", "v1"), Destination: p.dst("removed")}},
		AfterCommand: p.command("removed"),
	}
	skipped := FileSet{
		Files:        []File{{Source: p.source("skipped", "v1"), Destination: p.dst("skipped")}},
		AfterCommand: p.command("skipped"),
	}

	assert.True(t, p.execute(removed) != nil)
	assert.True(t, p.execute(skipped, removed) != nil)
	assert.True(t, p.marker(removed) != nil)
	assert.True(t, p.marker(skipped) != nil)

	skipped.PreCondition = "false"

	assert.NoError(t, p.execute(skipped))
	assert.True(t, p.marker(removed) == nil)
	assert.True(t, p.marker(skipped) != nil)
}

func Test_FileDistribution_AfterCommand_MarkerWrittenBeforeFileReplaced(t *testing.T) {
	p := newPendingTest(t)
	errMarker := errors.New("cannot write marker")

	var calls []string
	ctx := withBeforeReplace(t.Context(), func(dst, digest string) error {
		_, err := os.Stat(dst)
		assert.True(t, errors.Is(err, os.ErrNotExist))

		calls = append(calls, dst+":"+digest)

		return errMarker
	})

	// the file is not replaced when the marker can't be written
	created, err := p.srv.downloadFile(ctx, "", p.source("file", "v1"), p.dst("file"), File{})
	assert.True(t, errors.Is(err, errMarker))
	assert.False(t, created)

	created, err = p.srv.downloadTemplateFile(ctx, "", p.source("template", "v1"), p.dst("template"), File{}, nil)
	assert.True(t, errors.Is(err, errMarker))
	assert.False(t, created)

	assert.Equal(t, calls, []string{
		p.dst("file") + ":" + sha256Hex([]byte("v1")),
		p.dst("template") + ":" + sha256Hex([]byte("v1")),
	})
}

// A failing after command doesn't stop the remaining file sets from being distributed.
func Test_FileDistribution_AfterCommand_FailureDoesNotBlockOtherFileSets(t *testing.T) {
	p := newPendingTest(t)
	failing := FileSet{
		Files:        []File{{Source: p.source("failing", "v1"), Destination: p.dst("failing")}},
		AfterCommand: "exit 1",
	}
	other := FileSet{
		Files:        []File{{Source: p.source("other", "v1"), Destination: p.dst("other")}},
		AfterCommand: "echo other >> " + p.dst("counter"),
	}

	assert.True(t, p.execute(failing, other) != nil)
	assert.Equal(t, p.runs(), []string{"other"})

	// the failing after command is retried, and a new version of the other file set is still delivered
	other.Files[0].Source = p.source("other", "v2")

	assert.True(t, p.execute(failing, other) != nil)
	assert.Equal(t, p.runs(), []string{"other", "other"})
	assert.True(t, p.marker(failing) != nil)
}

// Once an after command reaches the time limit of the run, the remaining file sets are left for the next run.
func Test_FileDistribution_AfterCommand_TimeoutStopsRemainingFileSets(t *testing.T) {
	p := newPendingTest(t)
	slow := FileSet{
		Files:        []File{{Source: p.source("slow", "v1"), Destination: p.dst("slow")}},
		AfterCommand: "sleep 10",
	}
	other := FileSet{
		Files: []File{{Source: p.source("other", "v1"), Destination: p.dst("other")}},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	err := FileDistributionBundle{FileSets: []FileSet{slow, other}}.Execute(ctx, p.srv)
	assert.True(t, errors.Is(err, context.DeadlineExceeded))

	_, err = os.Stat(p.dst("other"))
	assert.True(t, errors.Is(err, os.ErrNotExist))

	// the after command is retried on the next run, which also delivers the remaining file set
	slow.AfterCommand = "true"

	assert.NoError(t, p.execute(slow, other))
	assert.True(t, p.marker(slow) == nil)
	assert.NoError(t, func() error { _, err := os.Stat(p.dst("other")); return err }())
}

// File sets delivering different files into the same directory have their own markers.
func Test_FileDistribution_AfterCommand_FileSetsSharingDirectory(t *testing.T) {
	p := newPendingTest(t)
	dir := p.dst("dir") + "/"
	assert.NoError(t, os.Mkdir(dir, 0700))

	first := FileSet{
		Files:        []File{{Source: p.source("first", "v1"), Destination: dir}},
		AfterCommand: p.command("first"),
	}
	second := FileSet{
		Files:        []File{{Source: p.source("second", "v1"), Destination: dir}},
		AfterCommand: p.command("second"),
	}

	assert.NotEqual(t, p.markerPath(first), p.markerPath(second))

	assert.True(t, p.execute(first, second) != nil)
	assert.Equal(t, p.runs(), []string{"first", "second"})

	// removing the first file set leaves the pending after command of the second one in place
	p.succeedCommands()

	assert.NoError(t, p.execute(second))
	assert.Equal(t, p.runs(), []string{"first", "second", "second"})
	assert.True(t, p.marker(first) == nil)
	assert.True(t, p.marker(second) == nil)
}

// File sets delivering exactly the same files have their own markers, so one can't clear the other's.
func Test_FileDistribution_AfterCommand_FileSetsWithSameFiles(t *testing.T) {
	p := newPendingTest(t)
	files := []File{{Source: p.source("file", "v1"), Destination: p.dst("file")}}
	first := FileSet{Files: files, AfterCommand: p.command("first")}
	second := FileSet{Files: files, AfterCommand: "echo second >> " + p.dst("counter")}

	// the first file set replaces the file, its after command fails; the second one finds the file in place
	assert.True(t, p.execute(first, second) != nil)
	assert.Equal(t, p.runs(), []string{"first"})

	p.succeedCommands()

	assert.NoError(t, p.execute(first, second))
	assert.Equal(t, p.runs(), []string{"first", "first"})
}

// A file set can deliver into a directory created by one of its own earlier files.
func Test_FileDistribution_DirectoryCreatedByEarlierFile(t *testing.T) {
	p := newPendingTest(t)
	p.succeedCommands()

	fileSet := FileSet{
		Files: []File{
			{Source: p.source("a", "a"), Destination: p.dst("new/a")},
			{Source: p.source("b", "b"), Destination: p.dst("new") + "/"},
		},
		AfterCommand: p.command("run"),
	}

	assert.NoError(t, p.execute(fileSet))
	assert.Equal(t, p.runs(), []string{"run"})

	data, err := os.ReadFile(p.dst("new/b"))
	assert.NoError(t, err)
	assert.Equal(t, string(data), "b")
}

func Test_pendingMarkerNames(t *testing.T) {
	fileSet := func(command string, files ...File) FileSet {
		return FileSet{Files: files, AfterCommand: command}
	}

	a := File{Source: "a", Destination: "/dir/"}
	b := File{Source: "b", Destination: "/dir/"}
	newA := File{Source: "a", Destination: "/dir/", Digest: "new"}

	names := FileDistributionBundle{FileSets: []FileSet{
		fileSet("", a),
		fileSet("cmd", a, b),
		fileSet("other", b, a),
		fileSet("cmd", a),
		fileSet("cmd", b),
	}}.pendingMarkerNames()

	// no after command, no marker
	assert.Equal(t, names[0], "")

	// names depend on the configured files only, in any order; file sets with the same files are told apart
	assert.Equal(t, strings.TrimSuffix(names[1], "-0"), strings.TrimSuffix(names[2], "-1"))
	assert.NotEqual(t, names[1], names[2])

	// different files delivered into the same directory have different names
	assert.NotEqual(t, names[3], names[4])

	// new contents or a new after command keep the name, wherever the file set is in the list
	moved := FileDistributionBundle{FileSets: []FileSet{fileSet("new", newA)}}.pendingMarkerNames()
	assert.Equal(t, moved[0], names[3])
}
