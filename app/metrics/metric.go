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

package metrics

import (
	"fmt"
	"math"
)

// Label defines a resource type for which metrics are collected.
type Label string

// Collected metric labels.
const (
	CPU         Label = "cpu"
	Memory      Label = "memory"
	Filesystem  Label = "filesystem"
	LoadAverage Label = "loadavg_weighted"
	Network     Label = "network"
	Temperature Label = "temperature"
)

// Metric defines the base metric data structure.
type Metric struct {
	// Label identifies the type of the metric.
	Label Label `json:"label"`

	// Timestamp defines when the metric was recorded.
	Timestamp int64 `json:"ts"`

	// ID is an optional metric identifier.
	ID string `json:"id,omitempty"`

	// Values contain metric values.
	Values Values `json:"values"`
}

// Values combines values from all labels in one struct.
// Values without data, won't be stored in database nor marshaled into JSON.
type Values struct {
	*CPUValues         `json:",omitempty"`
	*MemoryValues      `json:",omitempty"`
	*FilesystemValues  `json:",omitempty"`
	*LoadAverageValues `json:",omitempty"`
	*NetworkValues     `json:",omitempty"`
	*TemperatureValues `json:",omitempty"`
}

// FilesystemValues represents filesystem metric values.
//
// Example payload:
//
//	{
//	 "avail": 399848008,
//	 "use": 14,
//	}
type FilesystemValues struct {
	Available uint64 `json:"avail"`
	Use       uint64 `json:"use"`
}

// LoadAverageValues contains load average metrics.
//
// Example payload:
//
//	{
//	 "1min": 1.17,
//	 "5min": 0.84,
//	 "15min": 0.77
//	}
type LoadAverageValues struct {
	// Minute1 average system load over 1 minute.
	Minute1 float64 `json:"1min"`

	// Minute1 average system load over 5 minutes.
	Minute5 float64 `json:"5min"`

	// Minute1 average system load over 15 minutes.
	Minute15 float64 `json:"15min"`
}

// MemoryValues contains memory metrics.
//
// Example payload:
//
//	{
//	 "memfree": 26791968,
//	 "memutil": 17,
//	 "swaputil": 0
//	}
type MemoryValues struct {
	MemoryTotal       int `json:"-"`
	MemoryUsed        int `json:"-"`
	MemoryFree        int `json:"memfree"`
	MemoryUtilization int `json:"memutil"`
	SwapTotal         int `json:"-"`
	SwapUsed          int `json:"-"`
	SwapFree          int `json:"-"`
	SwapUtilization   int `json:"swaputil"`
}

// TemperatureValues represents temperature metrics
type TemperatureValues struct {
	// Temperature in degrees Celsius
	Temperature float64 `json:"temperature"`
}

// CPUValues contains CPU metrics.
//
// Example payload:
//
//	{
//	 "user": 2.08,
//	 "system": 0.76,
//	 "iowait": 0.00,
//	}
type CPUValues struct {
	User   float64 `json:"user"`
	Nice   float64 `json:"-"`
	System float64 `json:"system"`
	Idle   float64 `json:"-"`
	IOWait float64 `json:"iowait"`
	IRQ    float64 `json:"-"`
}

// Delta returns the delta between two CPUValues.
func (c *CPUValues) Delta(previous *CPUValues) (*CPUValues, error) {
	elapsed := c.totalTime() - previous.totalTime()
	if elapsed <= 0 {
		return nil, fmt.Errorf("elapsed time is <= 0: %f", elapsed)
	}

	user := 100 * (c.User - previous.User) / elapsed
	nice := 100 * (c.Nice - previous.Nice) / elapsed
	system := 100 * (c.System - previous.System) / elapsed
	idle := 100 * (c.Idle - previous.Idle) / elapsed
	iowait := 100 * (c.IOWait - previous.IOWait) / elapsed
	irq := 100 * (c.IRQ - previous.IRQ) / elapsed

	return &CPUValues{
		User:   math.Round(user*100) / 100,
		Nice:   math.Round(nice*100) / 100,
		System: math.Round(system*100) / 100,
		Idle:   math.Round(idle*100) / 100,
		IOWait: math.Round(iowait*100) / 100,
		IRQ:    math.Round(irq*100) / 100,
	}, nil
}

func (c *CPUValues) totalTime() float64 {
	return c.User + c.Nice + c.System + c.Idle + c.IOWait + c.IRQ
}

// NetworkValues contains network metrics for an interface.
//
// Example payload:
//
//	{
//	 "label": "network",
//	 "ts": 1669988326,
//	 "id": "eth0",
//	 "values": {
//	   "tx_bytes": 7126,
//	   "rx_bytes": 17423
//	 }
//	}
type NetworkValues struct {
	// Received bytes on a network interface
	RXBytes uint64 `json:"rx_bytes"`
	// Transferred bytes on a network interface
	TXBytes uint64 `json:"tx_bytes"`
}

// Delta calculates the delta between two NetworkValues.
func (v *NetworkValues) Delta(old *NetworkValues) (*NetworkValues, error) {
	if old == nil {
		return v, nil
	}

	rxBytes := uint64(0)
	if v.RXBytes > old.RXBytes {
		rxBytes = v.RXBytes - old.RXBytes
	}

	txBytes := uint64(0)
	if v.TXBytes > old.TXBytes {
		txBytes = v.TXBytes - old.TXBytes
	}

	return &NetworkValues{
		RXBytes: rxBytes,
		TXBytes: txBytes,
	}, nil
}
