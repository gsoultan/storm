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
	"net/url"
	"strings"

	"github.com/gsoultan/storm/v2/runtime"
)

// Pool is runtime.DB over a *sql.DB.
type Pool struct{ DB *sql.DB }

var (
	_ runtime.Executor = Pool{}
	_ runtime.DB       = Pool{}
)

// NewPool wraps a *sql.DB opened through DSN.
func NewPool(db *sql.DB) Pool { return Pool{DB: db} }

func (p Pool) exec() Exec { return Exec{DB: p.DB, keys: shared(p.DB)} }

// Query runs a read.
func (p Pool) Query(ctx context.Context, query string, args []any) (runtime.Rows, error) {
	return p.exec().Query(ctx, query, args)
}

// Exec runs a write.
func (p Pool) Exec(ctx context.Context, query string, args []any) (int64, error) {
	return p.exec().Exec(ctx, query, args)
}

// Batch runs each operation in turn.
func (p Pool) Batch(ctx context.Context, ops []runtime.BatchOp,
	each func(i int, rows runtime.Rows, affected int64, err error) error) error {
	return p.exec().Batch(ctx, ops, each)
}

// CopyFrom loads rows; see Exec.CopyFrom.
func (p Pool) CopyFrom(ctx context.Context, table string, cols []string,
	src runtime.CopySource) (int64, error) {
	return p.exec().CopyFrom(ctx, table, cols, src)
}

// StartTx starts what stands for a transaction.
//
// ClickHouse has none, so this is a UNIT OF WORK, not a transaction: each
// statement runs when it is called, against the server, and is visible to
// every reader at once. Commit does nothing. Rollback cannot take back what
// already ran; it reports ErrNoRollback naming how many writes it could not,
// which runtime.InTx discards after the error that caused it — so a caller
// who must know reads it from a Tx they roll back themselves.
//
// What it does give is one connection for the whole unit, so a session
// setting made inside it holds for the statements after it.
func (p Pool) StartTx(ctx context.Context) (runtime.Tx, error) {
	c, err := p.DB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	return &Tx{c: c, keys: shared(p.DB)}, nil
}

// Settings are the session settings DSN adds, each a semantic the statements
// compile/clickhouse writes depend on.
var Settings = [][2]string{
	// A LEFT JOIN's missing row is NULLs, not each type's default.
	{"join_use_nulls", "1"},
	// A rolled-up grouping column is NULL in its subtotal row.
	{"group_by_use_nulls", "1"},
	// sum, avg, min and max over no rows are NULL, not 0.
	{"aggregate_functions_null_for_empty", "1"},
	// In a WHERE, a name means the column, not a same-named SELECT alias.
	{"prefer_column_name_to_alias", "1"},
	// A lightweight DELETE returns when its rows are gone.
	{"lightweight_deletes_sync", "2"},
}

// DSN adds Settings to a ClickHouse DSN, as query parameters the driver sends
// with every statement. A setting the DSN already names is left as it is.
func DSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	q := u.Query()
	for _, s := range Settings {
		if q.Get(s[0]) == "" {
			q.Set(s[0], s[1])
		}
	}
	u.RawQuery = q.Encode()
	return strings.TrimSpace(u.String())
}
