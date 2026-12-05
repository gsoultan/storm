// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"

	"github.com/gsoultan/storm/v2/runtime"
)

// ErrNoRollback is what rolling back a unit of work that already wrote
// reports: Cassandra cannot take a write back.
var ErrNoRollback = errors.New("cqldrv: Cassandra has no transactions; the writes already made stand")

// Tx is the unit of work StartTx returns. Its writes are made as they run.
type Tx struct {
	p      *Pool
	writes atomic.Int64
	done   atomic.Bool
}

var _ runtime.Tx = (*Tx)(nil)

// Query runs a read.
func (t *Tx) Query(ctx context.Context, q string, args []any) (runtime.Rows, error) {
	if t.done.Load() {
		return nil, runtime.ErrTxDone
	}
	return t.p.query(ctx, q, args)
}

// Exec runs a write, now.
func (t *Tx) Exec(ctx context.Context, q string, args []any) (int64, error) {
	if t.done.Load() {
		return 0, runtime.ErrTxDone
	}
	n, err := t.p.exec(ctx, q, args)
	if n > 0 {
		t.writes.Add(1)
	}
	return n, err
}

// CopyFrom loads rows, now.
func (t *Tx) CopyFrom(ctx context.Context, table string, cols []string, src runtime.CopySource) (int64, error) {
	if t.done.Load() {
		return 0, runtime.ErrTxDone
	}
	n, err := t.p.copyFrom(ctx, table, cols, src)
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
	return batch(ctx, t, ops, each)
}

// Commit ends the unit. Every write in it was made when it was run.
func (t *Tx) Commit(context.Context) error {
	if !t.done.CompareAndSwap(false, true) {
		return runtime.ErrTxDone
	}
	return nil
}

// Rollback ends the unit, and reports ErrNoRollback if it wrote anything.
func (t *Tx) Rollback(context.Context) error {
	if !t.done.CompareAndSwap(false, true) {
		return runtime.ErrTxDone
	}
	if n := t.writes.Load(); n > 0 {
		return errors.Join(ErrNoRollback, errors.New(strconv.FormatInt(n, 10)+
			" write(s) made in this unit of work were not undone"))
	}
	return nil
}
