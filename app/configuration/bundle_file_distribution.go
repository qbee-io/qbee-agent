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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.qbee.io/agent/app/utils"
)

// FileDistributionPendingDirectory holds a marker for every file set whose after command has not succeeded yet.
// Markers survive reboots, so an after command interrupted by e.g. a power loss is retried on the next run.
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
// An after command runs when files were replaced, and is retried on later runs until it succeeds.
// A failed after command doesn't stop the remaining file sets from being distributed.
func (fd FileDistributionBundle) Execute(ctx context.Context, service *Service) error {
	pendingDir := filepath.Join(service.cacheDirectory, FileDistributionPendingDirectory)

	// marker names of executed file sets, the others are resolved when pruning
	markerNames := make([]string, len(fd.FileSets))
	defer func() { fd.prunePendingMarkers(ctx, pendingDir, markerNames) }()

	var commandErrors []error

	for i, fileSet := range fd.FileSets {
		if !CheckCondition(ctx, fileSet.PreCondition) {
			continue
		}

		files, err := fileSet.resolveFiles()
		if err != nil {
			return err
		}

		parameters := templateParametersMap(fileSet.TemplateParameters)
		anythingChanged := false
		markerNames[i] = fileSet.pendingMarkerName(ctx, files)
		marker := filepath.Join(pendingDir, markerNames[i])

		// record the pending after command before the first file is replaced, so it is not lost on a power failure
		downloadCtx := ctx
		if fileSet.AfterCommand != "" {
			downloadCtx = withBeforeReplace(ctx, pendingMarkerWriter(marker))
		}

		for _, file := range files {
			var created bool

			if file.IsTemplate {
				created, err = service.downloadTemplateFile(
					downloadCtx, fileSet.Label, file.source, file.destination, file.File, parameters)
			} else {
				created, err = service.downloadFile(downloadCtx, fileSet.Label, file.source, file.destination, file.File)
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

		if !anythingChanged {
			pending, err := isPendingMarkerValid(marker)
			if err != nil {
				ReportError(ctx, err, "%s", msgWithLabel(fileSet.Label, "Unable to check for pending after command"))
				commandErrors = append(commandErrors, err)
				continue
			}

			if !pending {
				continue
			}
		}

		output, err := RunCommand(ctx, fileSet.AfterCommand)
		if err != nil {
			ReportError(ctx, output, msgWithLabel(fileSet.Label, "After command failed: %v"), err)
			commandErrors = append(commandErrors, err)
			continue
		}

		if err = os.Remove(marker); err != nil && !errors.Is(err, fs.ErrNotExist) {
			ReportWarning(ctx, err, "%s", msgWithLabel(fileSet.Label, "Unable to clear pending after command"))
		}

		ReportInfo(ctx, output, "%s", msgWithLabel(fileSet.Label, "Successfully executed after command"))
	}

	return errors.Join(commandErrors...)
}

// resolvedFile is a file of a file set with its source and destination paths resolved.
type resolvedFile struct {
	File
	source      string
	destination string
}

// resolveFiles resolves the source and destination paths of all files of the file set.
func (fileSet FileSet) resolveFiles() ([]resolvedFile, error) {
	files := make([]resolvedFile, 0, len(fileSet.Files))

	for _, file := range fileSet.Files {
		source, err := resolveSourcePath(file.Source)
		if err != nil {
			return nil, fmt.Errorf("cannot resolve file path: %w", err)
		}

		destination, err := resolveDestinationPath(source, file.Destination)
		if err != nil {
			return nil, fmt.Errorf("cannot resolve file path: %w", err)
		}

		files = append(files, resolvedFile{File: file, source: source, destination: destination})
	}

	return files, nil
}

// pendingMarkerName returns the name of the file set's pending marker, or "" if it has no after command.
//
// A file set is identified by the paths of the files it delivers, so that a new version of it (new contents,
// parameters or after command) takes over the pending after command of the previous one, while file sets delivering
// different files into the same directory are told apart.
func (fileSet FileSet) pendingMarkerName(ctx context.Context, files []resolvedFile) string {
	if fileSet.AfterCommand == "" {
		return ""
	}

	destinations := make([]string, 0, len(files))
	for _, file := range files {
		destinations = append(destinations, resolveParameters(ctx, file.destination))
	}

	slices.Sort(destinations)

	digest := sha256.Sum256([]byte(strings.Join(destinations, "\x00")))

	return hex.EncodeToString(digest[:])
}

// pendingMarkerWriter returns a beforeReplaceFunc which records each replaced file and its new digest in the marker.
// The marker is synced to disk before the file is replaced.
func pendingMarkerWriter(marker string) beforeReplaceFunc {
	files := make(map[string]string)

	return func(dst, digest string) error {
		files[dst] = digest

		if err := writePendingMarker(marker, files); err != nil {
			return fmt.Errorf("cannot record pending after command: %w", err)
		}

		return nil
	}
}

func writePendingMarker(marker string, files map[string]string) error {
	data, err := json.Marshal(files)
	if err != nil {
		return err
	}

	dir := filepath.Dir(marker)

	_, err = os.Stat(dir)
	dirCreated := errors.Is(err, fs.ErrNotExist)

	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	if err = utils.WriteFileSync(marker, data, 0600); err != nil {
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

// isPendingMarkerValid returns true if the marker exists and the files it recorded are still in place.
// A marker for files which have changed since, or can no longer be read, is stale: it is removed, and false is returned.
func isPendingMarkerValid(marker string) (bool, error) {
	data, err := os.ReadFile(marker)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	var files map[string]string
	if err = json.Unmarshal(data, &files); err != nil {
		// e.g. a write cut short by a power failure: rather run the after command once too often than never
		return true, nil
	}

	for dst, digest := range files {
		// a recorded file which can't be read is not in place either
		if ready, err := isFileReady(dst, &FileMetadata{Tags: map[string]string{fileDigestSHA256Tag: digest}}); err != nil || !ready {
			return false, os.Remove(marker)
		}
	}

	return true, nil
}

// prunePendingMarkers removes markers of file sets which are no longer configured.
// markerNames holds the names of file sets executed in this run, those of the other file sets are resolved here.
// File sets skipped by their pre-condition are still configured, so they keep their markers.
func (fd FileDistributionBundle) prunePendingMarkers(ctx context.Context, dir string, markerNames []string) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return
	}

	for i, fileSet := range fd.FileSets {
		if markerNames[i] != "" || fileSet.AfterCommand == "" {
			continue
		}

		files, err := fileSet.resolveFiles()
		if err != nil {
			// without its marker name, the file set's marker can't be told apart from stale ones
			return
		}

		markerNames[i] = fileSet.pendingMarkerName(ctx, files)
	}

	for _, entry := range entries {
		if !slices.Contains(markerNames, entry.Name()) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}
