// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package leakcheck fails a test binary that leaves a goroutine blocked for
// ever.
//
// It asks the runtime's own goroutineleak profile (Go 1.27), which runs a
// garbage collection that finds every goroutine parked on a channel, mutex or
// condition no live goroutine can reach any more. Such a goroutine can never
// run again, so it is a leak by construction, not by a guess about timing:
// there is no allow-list to keep and no settling delay to tune, which is what
// a goroutine-count diff like goleak needs. It also keeps the repository's
// rule that these packages depend on the standard library alone.
//
// A goroutine blocked in a network read is not reported: the poller can still
// wake it. Those are covered by the pool stress runs and the live suites.
package leakcheck

import (
	"bytes"
	"fmt"
	"os"
	"runtime/pprof"
	"testing"
)

// Main runs m and exits, with a failure if the tests passed but left a
// goroutine leaked. Call it from a package's TestMain.
func Main(m *testing.M) {
	code := m.Run()
	if code == 0 {
		if report, n := Leaked(); n > 0 {
			fmt.Fprintf(os.Stderr, "leakcheck: %d goroutine(s) leaked, blocked for ever:\n%s", n, report)
			code = 1
		}
	}
	os.Exit(code)
}

// Leaked runs a leak-finding collection and returns the leaked goroutines'
// stacks and how many there are.
func Leaked() (string, int) {
	p := pprof.Lookup("goroutineleak")
	var b bytes.Buffer
	if err := p.WriteTo(&b, 1); err != nil {
		return "leakcheck: " + err.Error(), 0
	}
	return b.String(), p.Count()
}
