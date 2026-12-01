// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package storm_test

import (
	"context"
	"testing"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/runtime"
)

type execRecorder struct {
	sql  string
	args []any
}

func (e *execRecorder) Query(context.Context, string, []any) (runtime.Rows, error) {
	return nil, nil
}
func (e *execRecorder) Exec(_ context.Context, sql string, args []any) (int64, error) {
	e.sql, e.args = sql, args
	return 7, nil
}
func (e *execRecorder) CopyFrom(context.Context, string, []string, runtime.CopySource) (int64, error) {
	return 0, nil
}
func (e *execRecorder) Batch(context.Context, []runtime.BatchOp, func(int, runtime.Rows, int64, error) error) error {
	return nil
}

// The exec half of the escape hatch keeps SQL[T]'s argument discipline: a
// wrong count fails at the caller with both numbers, before any bytes move.
func TestSQLExec_ArgCountAndPassThrough(t *testing.T) {
	del := storm.SQLExec(`DELETE FROM t WHERE a = $1 AND b = $2`)
	// What `storm generate` emits for a declaration it PREPAREd. Without it
	// the statement is refused as undeclared — see sqlinjection_test.go.
	storm.RegisterStatement(`DELETE FROM t WHERE a = $1 AND b = $2`)
	ex := &execRecorder{}

	if _, err := del.Exec(context.Background(), ex, "x"); err == nil {
		t.Fatal("one argument for two placeholders must fail before reaching the server")
	}
	n, err := del.Exec(context.Background(), ex, "x", int64(2))
	if err != nil {
		t.Fatal(err)
	}
	if n != 7 {
		t.Fatalf("rows affected = %d, want the executor's 7", n)
	}
	if len(ex.args) != 2 || ex.sql != `DELETE FROM t WHERE a = $1 AND b = $2` {
		t.Fatalf("statement did not pass through verbatim: %q %v", ex.sql, ex.args)
	}
}

// A MySQL statement's `?` carries no ordinal, so its argument count is the one
// the generator recorded from the server, not a scan of the text — which
// would find none. And a `?` is not counted on PostgreSQL, where it is a
// jsonb operator: a statement registered the old way keeps its scanned count.
func TestRegisterStatementArgsSetsTheCountForBarePlaceholders(t *testing.T) {
	const sql = "DELETE FROM t WHERE a = ? AND b = ? AND c <> '?'"
	del := storm.SQLExec(sql)
	storm.RegisterStatementArgs(sql, 2)
	ex := &execRecorder{}
	if _, err := del.Exec(context.Background(), ex); err == nil {
		t.Fatal("no arguments for two server-counted placeholders must fail")
	}
	if _, err := del.Exec(context.Background(), ex, "x", "y"); err != nil {
		t.Fatalf("two arguments: %v", err)
	}

	const pg = `DELETE FROM t WHERE doc ? 'k' AND id = $1`
	q := storm.SQLExec(pg)
	storm.RegisterStatement(pg)
	if _, err := q.Exec(context.Background(), ex, int64(1)); err != nil {
		t.Fatalf("a jsonb ? counted as a placeholder: %v", err)
	}
}
