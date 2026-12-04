// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package msdrv_test

// StartTx, against a real server: the runtime.DB spelling of Begin.
//
// Begin kept the *Tx it shipped with in v1.1.0, and StartTx wraps it so that a
// caller holding a runtime.DB never names this package. These tests pin that
// the wrapper is the same transaction, not a lookalike, and that it fails the
// way the contract says.

import (
	"context"
	"errors"
	"testing"

	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/runtime/msdrv"
)

func startTxPool(t *testing.T) (*msdrv.Pool, context.Context) {
	t.Helper()
	ctx := context.Background()
	p, err := msdrv.NewPool(ctx, cfg(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if _, err := p.Exec(ctx, `IF OBJECT_ID('dbo.msdrv_starttx') IS NULL CREATE TABLE dbo.msdrv_starttx (id INT NOT NULL PRIMARY KEY)`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, "DELETE FROM dbo.msdrv_starttx", nil); err != nil {
		t.Fatal(err)
	}
	return p, ctx
}

// rows counts the table by deleting it: the affected count IS the row count,
// and it leaves the table empty for the next step.
func rows(t *testing.T, p *msdrv.Pool, ctx context.Context) int64 {
	t.Helper()
	n, err := p.Exec(ctx, "DELETE FROM dbo.msdrv_starttx", nil)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestStartTxIsARealTransactionOnSQLServer(t *testing.T) {
	p, ctx := startTxPool(t)

	tx, err := p.StartTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO dbo.msdrv_starttx (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if n := rows(t, p, ctx); n != 0 {
		t.Fatalf("a rolled-back insert left %d row(s)", n)
	}

	tx, err = p.StartTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO dbo.msdrv_starttx (id) VALUES (1)", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// Committing twice is ErrTxDone, and the adapter's own ErrTxDone IS the
	// shared one, so both spellings of the check hold.
	if err := tx.Commit(ctx); !errors.Is(err, runtime.ErrTxDone) || !errors.Is(err, msdrv.ErrTxDone) {
		t.Errorf("second commit = %v, want ErrTxDone under both names", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Errorf("rollback after commit = %v, want nil", err)
	}
	if n := rows(t, p, ctx); n != 1 {
		t.Fatalf("a committed insert left %d row(s), want 1", n)
	}
}

// A failed start is a NIL runtime.Tx. Passing Begin's (*Tx)(nil) through the
// interface would have made it a non-nil one holding a nil pointer.
func TestStartTxFailureIsANilTxOnSQLServer(t *testing.T) {
	p, _ := startTxPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tx, err := p.StartTx(ctx)
	if err == nil {
		t.Fatal("StartTx on a cancelled context succeeded")
	}
	if tx != nil {
		t.Errorf("tx = %#v on error, want a nil runtime.Tx", tx)
	}
}

func TestInTxOnSQLServer(t *testing.T) {
	p, ctx := startTxPool(t)
	boom := errors.New("boom")
	if err := runtime.InTx(ctx, p, func(ex runtime.Executor) error {
		if _, err := ex.Exec(ctx, "INSERT INTO dbo.msdrv_starttx (id) VALUES (1)", nil); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("InTx = %v, want fn's error", err)
	}
	if n := rows(t, p, ctx); n != 0 {
		t.Fatalf("InTx rolled back and left %d row(s) on SQL Server", n)
	}
	if err := runtime.InTx(ctx, p, func(ex runtime.Executor) error {
		_, err := ex.Exec(ctx, "INSERT INTO dbo.msdrv_starttx (id) VALUES (1)", nil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := rows(t, p, ctx); n != 1 {
		t.Fatalf("InTx committed and left %d row(s) on SQL Server, want 1", n)
	}
}

// A transaction whose context ran out is rolled back by runtime.InTx on that
// same context, so the ROLLBACK never leaves the client. The connection used
// to go back to the pool with the transaction still open, and the next caller
// to draw it ran inside it: its writes held their locks and never committed.
func TestInTxOnDeadContextLeaksNoTransactionOnSQLServer(t *testing.T) {
	c := cfg(t)
	c.MaxConns = 1 // so the next statement draws the same connection
	ctx := context.Background()
	p, err := msdrv.NewPool(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	txCtx, cancel := context.WithCancel(ctx)
	err = runtime.InTx(txCtx, p, func(ex runtime.Executor) error {
		if _, err := ex.Exec(txCtx, "SELECT 1", nil); err != nil {
			return err
		}
		cancel() // the request's deadline passes mid-transaction
		return txCtx.Err()
	})
	if err == nil {
		t.Fatal("InTx on a cancelled context succeeded")
	}
	if _, err := p.Exec(ctx, "IF @@TRANCOUNT > 0 THROW 50000, 'the pool handed out a connection inside a transaction', 1", nil); err != nil {
		t.Fatal(err)
	}
}
