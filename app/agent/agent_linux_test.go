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

//go:build linux

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"go.qbee.io/agent/app/configuration"
	"go.qbee.io/agent/app/utils/assert"
)

// realExecution is a configuration which is executed for real. It distributes a file from a FIFO,
// so the execution blocks while downloading the file, until the test provides the file contents.
type realExecution struct {
	source   string
	dst      string
	contents []byte

	// executionTimeout is set in the settings bundle (in minutes)
	executionTimeout int
}

func newRealExecution(t *testing.T) *realExecution {
	dir := t.TempDir()

	r := &realExecution{
		source:   filepath.Join(dir, "source.fifo"),
		dst:      filepath.Join(dir, "destination.txt"),
		contents: []byte("distributed by a real configuration execution\n"),
	}

	assert.NoError(t, syscall.Mkfifo(r.source, 0600))

	return r
}

// config returns the configuration, with the connectivity watchdog enabled when watchdogThreshold is set.
func (r *realExecution) config(t *testing.T, watchdogThreshold string) []byte {
	digest := sha256.Sum256(r.contents)

	cfg := configuration.CommittedConfig{
		CommitID: "test-commit",
		Bundles:  []string{configuration.BundleSettings},
		BundleData: configuration.BundleData{
			// reporting is disabled, so only the check-in uses the mocked API
			Settings: configuration.SettingsBundle{
				Metadata:         configuration.Metadata{Enabled: true},
				EnableMetrics:    true,
				RunInterval:      5,
				ExecutionTimeout: r.executionTimeout,
			},
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{{
					Files: []configuration.File{{
						Source:      "file://" + r.source,
						Destination: r.dst,
						Digest:      hex.EncodeToString(digest[:]),
						Size:        int64(len(r.contents)),
					}},
				}},
			},
		},
	}

	if watchdogThreshold != "" {
		cfg.Bundles = append(cfg.Bundles, configuration.BundleConnectivityWatchdog)
		cfg.BundleData.ConnectivityWatchdog = &configuration.ConnectivityWatchdogBundle{
			Metadata:  configuration.Metadata{Enabled: true},
			Threshold: watchdogThreshold,
		}
	}

	cfg.Bundles = append(cfg.Bundles, configuration.BundleFileDistribution)

	data, err := json.Marshal(cfg)
	assert.NoError(t, err)

	return data
}

// waitForDownload waits until the execution started downloading the file and returns the FIFO's write end.
func (r *realExecution) waitForDownload(t *testing.T) *os.File {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for {
		// opening the write end without blocking only succeeds once the reader opened the FIFO
		writer, err := os.OpenFile(r.source, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			// if the test fails before finishing the download, closing the writer ends the execution,
			// so it doesn't keep holding the configuration lock
			t.Cleanup(func() { _ = writer.Close() })
			return writer
		}

		if !errors.Is(err, syscall.ENXIO) || time.Now().After(deadline) {
			t.Fatalf("configuration execution didn't start downloading the file: %v", err)
		}

		time.Sleep(5 * time.Millisecond)
	}
}

// finishDownload provides the file contents, which lets the execution finish.
func (r *realExecution) finishDownload(t *testing.T, writer *os.File) {
	t.Helper()

	_, err := writer.Write(r.contents)
	assert.NoError(t, err)
	assert.NoError(t, writer.Close())
}

// useRealExecution makes the agent execute configuration for real, counting the executions.
func (a *checkInTestAgent) useRealExecution() {
	a.executeConfig = func(ctx context.Context, configData *configuration.CommittedConfig) error {
		a.executions.Add(1)
		return a.Configuration.Execute(ctx, configData)
	}
}

func TestAgent_CheckInsDuringRealConfigExecution(t *testing.T) {
	exec := newRealExecution(t)

	a := newCheckInTestAgent(t)
	a.useRealExecution()
	a.configResponse = exec.config(t, "")

	// first check-in starts the execution, which blocks downloading the file
	a.checkIn(t)
	writer := exec.waitForDownload(t)

	// check-ins apply settings and deliver metrics while the real execution is running
	a.checkIn(t)
	a.checkIn(t)

	assert.Equal(t, a.configRequests.Load(), int32(3))
	assert.Equal(t, a.metricsRequests.Load(), int32(3))
	assert.Equal(t, a.executions.Load(), int32(1))

	exec.finishDownload(t, writer)
	a.Wait()

	assert.Equal(t, a.executions.Load(), int32(1))
	assert.Equal(t, a.inventories.Load(), int32(1))
	assert.Equal(t, a.Configuration.CurrentCommitID(), "test-commit")

	distributed, err := os.ReadFile(exec.dst)
	assert.NoError(t, err)
	assert.Equal(t, distributed, exec.contents)
}

func TestAgent_ConnectivityWatchdogRebootWaitsForRealConfigExecution(t *testing.T) {
	exec := newRealExecution(t)

	a := newCheckInTestAgent(t)
	a.useRealExecution()
	a.configResponse = exec.config(t, "1")

	rebootCalls := new(atomic.Int32)
	a.rebootCommand = func(context.Context) ([]byte, error) {
		rebootCalls.Add(1)
		return nil, nil
	}

	// the execution enables the connectivity watchdog, then blocks downloading the file
	a.checkIn(t)
	writer := exec.waitForDownload(t)

	// a check-in failing to reach the device hub triggers the watchdog, which schedules a reboot
	a.failConfigRequests.Store(true)
	a.checkIn(t)

	assert.True(t, a.Configuration.ShouldReboot())
	assert.Equal(t, len(a.reboot), 1)

	// the scheduler reboots the system, which waits for the execution to finish
	<-a.reboot
	rebooted := make(chan struct{})
	go func() {
		defer close(rebooted)
		a.RebootSystem(t.Context())
	}()

	assertBlocked(t, rebooted, "reboot during configuration execution")
	assert.Equal(t, rebootCalls.Load(), int32(0))

	exec.finishDownload(t, writer)
	waitFor(t, rebooted, "reboot after configuration execution")

	assert.Equal(t, rebootCalls.Load(), int32(1))
	assert.Equal(t, len(a.stop), 1)
	assert.Equal(t, a.executions.Load(), int32(1))
	assert.Equal(t, a.inventories.Load(), int32(1))

	distributed, err := os.ReadFile(exec.dst)
	assert.NoError(t, err)
	assert.Equal(t, distributed, exec.contents)
}
