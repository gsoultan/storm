// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package caduceusdrv

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// A Row scanned twice used to give its connection back twice: the second
// release took a slot out of the pool that no acquire had put in, and with
// nothing else in use it blocked for ever. It also read from a connection that
// was already back in the pool.
func TestRowScannedTwiceGivesBackOnce(t *testing.T) {
	dsn := os.Getenv("STORM_DSN")
	if dsn == "" {
		t.Skip("STORM_DSN unset")
	}
	ctx := context.Background()
	p, err := NewPoolConfig(ctx, PoolConfig{DSN: dsn, MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	row := p.QueryRow(ctx, "SELECT 1::int8")
	var n int64
	if err := row.Scan(&n); err != nil || n != 1 {
		t.Fatalf("first Scan: %d, %v", n, err)
	}
	done := make(chan error, 1)
	go func() { done <- row.Scan(&n) }()
	select {
	case err := <-done:
		if !errors.Is(err, errRowScanned) {
			t.Fatalf("second Scan: %v, want errRowScanned", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second Scan hung giving back a connection it no longer held")
	}
	if got := len(p.slots); got != 0 {
		t.Fatalf("%d slot(s) in use after both scans, want 0", got)
	}
}
