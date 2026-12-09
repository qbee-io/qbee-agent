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

package configuration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.qbee.io/agent/app/utils"
)

// FileDistributionPendingDirectory holds a marker for every file set whose after command has not run to its end yet.
// Markers survive reboots, so an after command interrupted by e.g. a power loss is run again on the next run.
const FileDistributionPendingDirectory = "file_distribution_pending"

// FileDistributionBundle controls files in the system.
//
// Example payload:
//
//	{
//	 "files": [
//	   {
//	 	 "label": "my file set",
//	     "templates": [
//	       {
//	         "source": "demo_file.json",
//	         "destination": "/tmp/demo_file.json",
//	         "is_template": true
//	       }
//	     ],
//	     "parameters": [
//	       {
//	         "key": "VAR1",
//	         "value": "VAL1"
//	       }
//	     ],
//	     "command": "echo \"it worked!\""
//	   }
//	 ]
//	}
type FileDistributionBundle struct {
	Metadata

	FileSets []FileSet `json:"files"`
}

// FileSet defines a file set to be maintained in the system.
type FileSet struct {
	// Label is an optional label for the file set.
	Label string `json:"label"`

	// Files defines files to be created in the filesystem.
	Files []File `json:"templates"`

	// Parameters define values to be used for template files.
	TemplateParameters []TemplateParameter `json:"parameters"`

	// AfterCommand defines a command to be executed after files are saved on the filesystem.
	AfterCommand string `json:"command"`

	// PreCondition defines an optional command which needs to return 0 in order for the FileSet to be executed.
	PreCondition string `json:"pre_condition" bson:"pre_condition"`
}

// File defines a single file parameters.
type File struct {
	// Source full file path from the file manager.
	Source string `json:"source"`

	// Digest (SHA256) of the source file.
	Digest string `json:"digest"`

	// Size of the source file.
	Size int64 `json:"size"`

	// Destination defines absolute path of the file in the filesystem.
	Destination string `json:"destination"`

	// IsTemplate defines whether the file should be processed by the templating engine.
	IsTemplate bool `json:"is_template"`
}

// Execute file distribution config on the system.
// An after command runs when files were replaced. If it doesn't run to its end, for example because of a power
// failure, it is run again on the next run. A command which ran to its end isn't run again, even if it failed.
func (fd FileDistributionBundle) Execute(ctx context.Context, service *Service) error {
	pendingDir := filepath.Join(service.cacheDirectory, FileDistributionPendingDirectory)
	markerNames := fd.pendingMarkerNames()

	defer prunePendingMarkers(pendingDir, markerNames)

	for i, fileSet := range fd.FileSets {
		if !CheckCondition(ctx, fileSet.PreCondition) {
			continue
		}

		parameters := templateParametersMap(fileSet.TemplateParameters)
		anythingChanged := false
		marker := filepath.Join(pendingDir, markerNames[i])

		// record the pending after command before the first file is replaced, so it is not lost on a power failure
		downloadCtx := ctx
		if fileSet.AfterCommand != "" {
			downloadCtx = withBeforeReplace(ctx, pendingMarkerWriter(marker))
		}

		for _, file := range fileSet.Files {
			var err error
			var fileSource string
			var fileDestination string

			if fileSource, err = resolveSourcePath(file.Source); err != nil {
				return fmt.Errorf("cannot resolve file path: %w", err)
			}

			if fileDestination, err = resolveDestinationPath(fileSource, file.Destination); err != nil {
				return fmt.Errorf("cannot resolve file path: %w", err)
			}

			var created bool

			if file.IsTemplate {
				created, err = service.downloadTemplateFile(downloadCtx, fileSet.Label, fileSource, fileDestination, file, parameters)
			} else {
				created, err = service.downloadFile(downloadCtx, fileSet.Label, fileSource, fileDestination, file)
			}

			if err != nil {
				return err
			}

			if created {
				anythingChanged = true
			}
		}

		if fileSet.AfterCommand == "" {
			continue
		}

		// without changes, the after command only runs if it didn't run to its end before
		if !anythingChanged {
			_, err := os.Stat(marker)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}

			if err != nil {
				ReportError(ctx, err, "%s", msgWithLabel(fileSet.Label, "Unable to check for pending after command"))
				return err
			}
		}

		output, err := RunCommand(ctx, fileSet.AfterCommand)

		// the after command is retried on the next run only if it didn't run to its end
		if ranToEnd(ctx, err) {
			// sync the removal, so a power failure right after can't bring the marker back
			removeErr := os.Remove(marker)
			if removeErr == nil {
				removeErr = syncDirectory(pendingDir)
			}

			if removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				ReportWarning(ctx, removeErr, "%s", msgWithLabel(fileSet.Label, "Unable to clear pending after command"))
			}
		}

		if err != nil {
			ReportError(ctx, output, msgWithLabel(fileSet.Label, "After command failed: %v"), err)
			return err
		}

		ReportInfo(ctx, output, "%s", msgWithLabel(fileSet.Label, "Successfully executed after command"))
	}

	return nil
}

// ranToEnd returns true if a command returning err ran to its end, whatever its exit code.
// It returns false if the command was cancelled, killed by a signal, or couldn't be started.
func ranToEnd(ctx context.Context, err error) bool {
	if err == nil {
		return true
	}

	var exitErr *exec.ExitError

	return ctx.Err() == nil && errors.As(err, &exitErr) && exitErr.Exited()
}

// pendingMarkerNames returns the marker file name of every file set, in order, or "" if it has no after command.
//
// A file set is identified by the sources and destinations of its files, as configured. A new version of a file set
// (new contents, parameters or after command) therefore takes over the pending after command of the previous one,
// while file sets delivering different files into the same directory are told apart. File sets with exactly the same
// files are told apart by their order, so that one can't clear the pending after command of another.
func (fd FileDistributionBundle) pendingMarkerNames() []string {
	names := make([]string, len(fd.FileSets))
	seen := make(map[string]int)

	for i, fileSet := range fd.FileSets {
		if fileSet.AfterCommand == "" {
			continue
		}

		files := make([]string, 0, len(fileSet.Files))
		for _, file := range fileSet.Files {
			files = append(files, file.Source+"\x00"+file.Destination)
		}

		slices.Sort(files)

		digest := sha256.Sum256([]byte(strings.Join(files, "\x00\x00")))
		name := hex.EncodeToString(digest[:])

		names[i] = name + "-" + strconv.Itoa(seen[name])
		seen[name]++
	}

	return names
}

// pendingMarkerWriter returns a beforeReplaceFunc which creates the marker, synced to disk, before the first file
// of a file set is replaced.
func pendingMarkerWriter(marker string) beforeReplaceFunc {
	written := false

	return func() error {
		if written {
			return nil
		}

		if err := writePendingMarker(marker); err != nil {
			return fmt.Errorf("cannot record pending after command: %w", err)
		}

		written = true

		return nil
	}
}

func writePendingMarker(marker string) error {
	dir := filepath.Dir(marker)

	_, err := os.Stat(dir)
	dirCreated := errors.Is(err, fs.ErrNotExist)

	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	if err = utils.WriteFileSync(marker, nil, 0600); err != nil {
		return err
	}

	if err = syncDirectory(dir); err != nil {
		return err
	}

	// a new directory's own entry is only durable once its parent is synced as well
	if dirCreated {
		return syncDirectory(filepath.Dir(dir))
	}

	return nil
}

// syncDirectory flushes the entries of the directory to disk.
func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}

	defer func() { _ = dir.Close() }()

	return dir.Sync()
}

// prunePendingMarkers removes markers of file sets which are no longer configured.
// File sets skipped by their pre-condition are still configured, so they keep their markers.
func prunePendingMarkers(dir string, markerNames []string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if !slices.Contains(markerNames, entry.Name()) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}
