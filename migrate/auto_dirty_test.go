// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package migrate_test

import (
	"context"
	"testing"
	"time"

	"github.com/gsoultan/caduceus"
	"github.com/gsoultan/storm/v2/migrate"
	"github.com/gsoultan/storm/v2/runtime/caduceusdrv"
)

// TestAutoPool_DiscardsAConnectionItCouldNotCleanUp: when the unlock and the
// session restore fail on a connection that is itself healthy (here, because
// their deadline has already passed), that connection still holds the
// session-scoped migration lock and storm's search_path. Given back to the
// pool, the next migration through it would wait out LockWait and fail with
// ErrLockBusy against a lock nothing is using, and application queries would
// run on the migration's search_path. AutoPool closes it instead.
func TestAutoPool_DiscardsAConnectionItCouldNotCleanUp(t *testing.T) {
	ns := "storm_auto_dirty"
	ctx, _ := conn(t, ns)

	pool, err := caduceusdrv.NewPoolConfig(ctx, caduceusdrv.PoolConfig{DSN: dsn(t), MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var before int32
	if err := pool.Acquire(ctx, func(c *caduceus.Conn) error {
		return c.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&before)
	}); err != nil {
		t.Fatal(err)
	}

	restore := migrate.SetCleanupTimeout(time.Nanosecond)
	_, err = migrate.AutoPool(ctx, pool, users(), migrate.AutoOptions{Schema: ns})
	restore()
	if err != nil {
		t.Fatalf("AutoPool: %v", err)
	}

	// The pool's one connection must be a new session: the old one was
	// closed, and the server dropped its lock and settings with it.
	var after int32
	var path string
	if err := pool.Acquire(ctx, func(c *caduceus.Conn) error {
		if err := c.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&after); err != nil {
			return err
		}
		return c.QueryRow(ctx, "SHOW search_path").Scan(&path)
	}); err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Fatalf("the connection whose cleanup failed went back into the pool (backend %d), search_path %q", after, path)
	}

	// And a second migration gets the lock at once.
	if _, err := migrate.AutoPool(context.Background(), pool, users(), migrate.AutoOptions{
		Schema: ns, LockWait: -1,
	}); err != nil {
		t.Fatalf("a later migration through the same pool: %v", err)
	}
}
