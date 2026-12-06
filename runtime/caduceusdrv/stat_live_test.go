// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package caduceusdrv_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gsoultan/storm/v2/runtime/caduceusdrv"
)

// Stat counts what the pool did: the connection NewPoolConfig opened, one
// held by open rows, an acquire that waited for it and gave up, and the
// connection back in the idle list once the rows close.
func TestPoolStatCountsAcquiresAndWaits(t *testing.T) {
	ctx := context.Background()
	pool, err := caduceusdrv.NewPoolConfig(ctx, caduceusdrv.PoolConfig{DSN: dsn(t), MaxConns: 1, AcquireTimeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	s := pool.Stat()
	if s.MaxConns != 1 || s.IdleConns != 1 || s.AcquiredConns != 0 || s.ConstructingConns != 0 {
		t.Fatalf("after open: %+v", s)
	}
	// NewPoolConfig opened the first connection, which had no idle one to
	// take: one acquire, and it waited.
	if s.AcquireCount != 1 || s.EmptyAcquireCount != 1 || s.CanceledAcquireCount != 0 {
		t.Fatalf("after open: %+v", s)
	}

	held, err := pool.Query(ctx, "SELECT 1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if s = pool.Stat(); s.AcquiredConns != 1 || s.IdleConns != 0 || s.AcquireCount != 2 || s.EmptyAcquireCount != 1 {
		t.Fatalf("with rows open: %+v", s)
	}

	if _, err := pool.Exec(ctx, "SELECT 1", nil); !errors.Is(err, caduceusdrv.ErrPoolExhausted) {
		t.Fatalf("err = %v, want ErrPoolExhausted", err)
	}
	if s = pool.Stat(); s.CanceledAcquireCount != 1 || s.AcquireCount != 2 {
		t.Fatalf("after the timed-out acquire: %+v", s)
	}

	held.Close()
	if s = pool.Stat(); s.AcquiredConns != 0 || s.IdleConns != 1 {
		t.Fatalf("after the rows closed: %+v", s)
	}
	if s.EmptyAcquireWaitTime <= 0 {
		t.Fatalf("EmptyAcquireWaitTime = %v, want the open's wait counted", s.EmptyAcquireWaitTime)
	}
}
