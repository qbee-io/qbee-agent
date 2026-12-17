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

// Package state records the agent's own state, such as resources deployed by the agent or commands that haven't
// completed yet, so that it survives agent restarts, crashes and power losses.
//
// A state is a value identified by a state ID, "<namespace>/<name>", where namespace groups the states of one
// feature (e.g. "docker_compose") and name identifies a state within it (e.g. a project name). Both parts consist
// of 1 to 245 ASCII letters, digits, '_' and '-', so an ID can't point outside the state directory. 245 is the
// longest name whose files fit the 255-byte file name limit of common file systems.
//
// States are stored JSON-encoded in the state directory, which only the agent may use. How they are stored is an
// implementation detail: callers only use the functions of this package.
//
// Writes and deletes are atomic and durable: after a crash or a power loss, a state has either its previous or its
// new value. Writes and deletes of states in the same namespace are serialized, also between processes. Reads see
// either the previous or the new value of a concurrent write.
//
// An error from WriteState or DeleteState doesn't always mean that the state is unchanged: if syncing the directory
// fails after the state file was replaced or removed, the change is visible, but may not survive a power loss.
// Repeating the write or delete makes it durable.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
)

const (
	// directoryMode is the permission of namespace directories.
	directoryMode = 0700

	// fileMode is the permission of state files.
	fileMode = 0600

	// fileSuffix is the suffix of state files, "<name>.json".
	fileSuffix = ".json"

	// lockSuffix is the suffix of the file a new value is written to before it replaces the state file,
	// "<name>.json.lock". Names can't contain dots, so it can't be mistaken for a state file.
	lockSuffix = ".lock"
)

// idPartPattern matches the namespace and the name of a state ID. Their length is limited to 245, the 255-byte file
// name limit of common file systems minus the longest suffix, fileSuffix+lockSuffix.
var idPartPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,245}$`)

// parseID splits stateID into its namespace and name.
func parseID(stateID string) (namespace, name string, err error) {
	namespace, name, ok := strings.Cut(stateID, "/")
	if !ok || !idPartPattern.MatchString(namespace) || !idPartPattern.MatchString(name) {
		return "", "", fmt.Errorf("invalid state ID %q: expected <namespace>/<name>, consisting of %s", stateID,
			idPartPattern)
	}

	return namespace, name, nil
}

// ReadState reads the state identified by stateID into dst.
// If the state wasn't recorded, or was deleted, the returned error wraps fs.ErrNotExist.
func ReadState(stateDir, stateID string, dst any) error {
	namespace, name, err := parseID(stateID)
	if err != nil {
		return err
	}

	root, err := os.OpenRoot(stateDir)
	if err != nil {
		return fmt.Errorf("error opening state directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	// reads don't take the lock: the state file is only ever replaced by a rename, so it's always complete
	data, err := root.ReadFile(namespace + "/" + name + fileSuffix)
	if err != nil {
		return fmt.Errorf("error reading state %s: %w", stateID, err)
	}

	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("error decoding state %s: %w", stateID, err)
	}

	return nil
}

// WriteState atomically and durably records src, encoded as JSON, as the state identified by stateID.
// The state directory is created if it doesn't exist. On error, the state may already have the new value (see
// the package documentation).
func WriteState(stateDir, stateID string, src any) error {
	namespace, name, err := parseID(stateID)
	if err != nil {
		return err
	}

	data, err := json.Marshal(src)
	if err != nil {
		return fmt.Errorf("error encoding state %s: %w", stateID, err)
	}

	if err := makeDirectory(stateDir); err != nil {
		return fmt.Errorf("error creating state directory: %w", err)
	}

	nsRoot, err := openNamespace(stateDir, namespace, true)
	if err != nil {
		return err
	}
	defer func() { _ = nsRoot.Close() }()

	if err := writeFile(nsRoot, name+fileSuffix, data); err != nil {
		return fmt.Errorf("error writing state %s: %w", stateID, err)
	}

	return nil
}

// DeleteState durably deletes the state identified by stateID. Deleting a state that doesn't exist isn't an error.
// On error, the state may already be deleted (see the package documentation).
func DeleteState(stateDir, stateID string) error {
	namespace, name, err := parseID(stateID)
	if err != nil {
		return err
	}

	nsRoot, err := openNamespace(stateDir, namespace, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = nsRoot.Close() }()

	if err := removeFile(nsRoot, name+fileSuffix); err != nil {
		return fmt.Errorf("error deleting state %s: %w", stateID, err)
	}

	return nil
}

// ListStates returns the IDs of the states recorded in namespace, sorted.
func ListStates(stateDir, namespace string) ([]string, error) {
	if !idPartPattern.MatchString(namespace) {
		return nil, fmt.Errorf("invalid state namespace %q: expected %s", namespace, idPartPattern)
	}

	nsRoot, err := openNamespace(stateDir, namespace, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = nsRoot.Close() }()

	dir, err := nsRoot.Open(".")
	if err != nil {
		return nil, fmt.Errorf("error opening state namespace %s: %w", namespace, err)
	}
	defer func() { _ = dir.Close() }()

	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("error listing state namespace %s: %w", namespace, err)
	}

	var ids []string
	for _, entry := range entries {
		// skips "<name>.json.lock" files left by interrupted writes
		name, ok := strings.CutSuffix(entry.Name(), fileSuffix)
		if !ok || !entry.Type().IsRegular() || !idPartPattern.MatchString(name) {
			continue
		}

		ids = append(ids, namespace+"/"+name)
	}

	slices.Sort(ids)

	return ids, nil
}

// openNamespace opens the directory of namespace in stateDir. If create is set, the directory is created if it
// doesn't exist yet, and stateDir is synced, so that the directory survives a power loss.
// Otherwise, an error wrapping fs.ErrNotExist is returned if it doesn't exist.
func openNamespace(stateDir, namespace string, create bool) (*os.Root, error) {
	root, err := os.OpenRoot(stateDir)
	if err != nil {
		return nil, fmt.Errorf("error opening state directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	if create {
		if err := root.Mkdir(namespace, directoryMode); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("error creating state namespace %s: %w", namespace, err)
		}

		// stateDir is synced also when the directory exists: it may have been created by a write that was
		// interrupted before syncing, or by a concurrent write that hasn't synced yet
		if err := syncDirectory(root, "."); err != nil {
			return nil, fmt.Errorf("error syncing state directory: %w", err)
		}
	}

	nsRoot, err := root.OpenRoot(namespace)
	if err != nil {
		return nil, fmt.Errorf("error opening state namespace %s: %w", namespace, err)
	}

	return nsRoot, nil
}
