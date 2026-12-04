// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chdrv

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/gsoultan/storm/v2/runtime"
)

// ErrNoRollback is what rolling back a unit of work that already wrote
// reports: ClickHouse cannot take a write back.
var ErrNoRollback = errors.New("chdrv: ClickHouse has no transactions; the writes already made stand")

// Tx is the unit of work StartTx returns.
type Tx struct {
	c      *sql.Conn
	keys   *catalog
	writes atomic.Int64
	done   atomic.Bool
}

var _ runtime.Tx = (*Tx)(nil)

// Query runs a read.
func (t *Tx) Query(ctx context.Context, query string, args []any) (runtime.Rows, error) {
	if t.done.Load() {
		return nil, runtime.ErrTxDone
	}
	return Exec{DB: t.c, keys: t.keys}.Query(ctx, query, args)
}

// Exec runs a write, now.
func (t *Tx) Exec(ctx context.Context, query string, args []any) (int64, error) {
	if t.done.Load() {
		return 0, runtime.ErrTxDone
	}
	n, err := Exec{DB: t.c, keys: t.keys}.Exec(ctx, query, args)
	if n > 0 {
		t.writes.Add(1)
	}
	return n, err
}

// Batch runs each operation, now.
func (t *Tx) Batch(ctx context.Context, ops []runtime.BatchOp,
	each func(i int, rows runtime.Rows, affected int64, err error) error) error {
	if t.done.Load() {
		return runtime.ErrTxDone
	}
	return Exec{DB: t.c, keys: t.keys}.Batch(ctx, ops, func(i int, r runtime.Rows, n int64, err error) error {
		if n > 0 {
			t.writes.Add(1)
		}
		if each == nil {
			return nil
		}
		return each(i, r, n, err)
	})
}

// CopyFrom loads rows, now.
func (t *Tx) CopyFrom(ctx context.Context, table string, cols []string,
	src runtime.CopySource) (int64, error) {
	if t.done.Load() {
		return 0, runtime.ErrTxDone
	}
	n, err := Exec{DB: t.c, keys: t.keys}.CopyFrom(ctx, table, cols, src)
	if n > 0 {
		t.writes.Add(1)
	}
	return n, err
}

// Commit ends the unit. Every write in it was made when it was called.
func (t *Tx) Commit(context.Context) error {
	if !t.done.CompareAndSwap(false, true) {
		return runtime.ErrTxDone
	}
	return t.c.Close()
}

// Rollback ends the unit, and reports ErrNoRollback if it wrote anything.
func (t *Tx) Rollback(context.Context) error {
	if !t.done.CompareAndSwap(false, true) {
		return runtime.ErrTxDone
	}
	_ = t.c.Close()
	if n := t.writes.Load(); n > 0 {
		return fmt.Errorf("%w: %d write(s) made in this unit of work were not undone", ErrNoRollback, n)
	}
	return nil
}
