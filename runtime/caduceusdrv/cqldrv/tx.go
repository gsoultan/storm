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
	"sync"

	"github.com/gsoultan/storm/v2/runtime"
)

// Tx is a transaction: one mirror, its statements seeing each other's
// writes, written back to Cassandra as one logged batch at Commit.
type Tx struct {
	p    *Pool
	m    *mirror
	mu   sync.Mutex
	done bool
}

var _ runtime.Tx = (*Tx)(nil)

func (t *Tx) lock() bool {
	t.mu.Lock()
	if t.done {
		t.mu.Unlock()
		return false
	}
	return true
}

// Query runs a read in the transaction.
func (t *Tx) Query(ctx context.Context, q string, args []any) (runtime.Rows, error) {
	if !t.lock() {
		return nil, runtime.ErrTxDone
	}
	defer t.mu.Unlock()
	return t.p.query(ctx, t.m, q, args, false)
}

// Exec runs a write in the transaction.
func (t *Tx) Exec(ctx context.Context, q string, args []any) (int64, error) {
	if !t.lock() {
		return 0, runtime.ErrTxDone
	}
	defer t.mu.Unlock()
	return t.p.exec(ctx, t.m, q, args, false)
}

// CopyFrom loads rows in the transaction.
func (t *Tx) CopyFrom(ctx context.Context, table string, cols []string, src runtime.CopySource) (int64, error) {
	if !t.lock() {
		return 0, runtime.ErrTxDone
	}
	defer t.mu.Unlock()
	return t.p.copyFrom(ctx, t.m, table, cols, src, false)
}

// Batch runs each operation in the transaction, in turn.
func (t *Tx) Batch(ctx context.Context, ops []runtime.BatchOp,
	each func(i int, rows runtime.Rows, affected int64, err error) error) error {
	return batch(ctx, t, ops, each)
}

// Commit writes the transaction's changes back.
func (t *Tx) Commit(ctx context.Context) error {
	if !t.lock() {
		return runtime.ErrTxDone
	}
	t.done = true
	t.mu.Unlock()
	defer t.p.put(ctx, t.m)
	return t.p.commit(ctx, t.m)
}

// Rollback discards the transaction's changes: none reached Cassandra.
func (t *Tx) Rollback(ctx context.Context) error {
	if !t.lock() {
		return runtime.ErrTxDone
	}
	t.done = true
	t.mu.Unlock()
	t.p.put(ctx, t.m)
	return nil
}
