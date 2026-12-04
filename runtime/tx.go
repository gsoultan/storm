// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package runtime

import (
	"context"
	"errors"
	"time"
)

// ErrTxDone is returned by a transaction that has already committed or rolled
// back. Adapters return this exact error so that a caller can test for it
// without naming the adapter it came from — which is the whole point of the
// two interfaces below.
var ErrTxDone = errors.New("storm: the transaction has already finished")

// Tx is a transaction: an Executor, plus the two ways it can end.
//
// ADR-0005 kept Begin, Commit and Rollback OUT of the Executor port and that
// has not changed — the port is still four methods with a budget of five, and
// a decorator still only implements four. What ADR-0005 did not say, and what
// ADR-0011 corrects, is that "out of the port" had been read as "out of the
// library": every adapter grew its own transaction type with its own spelling,
// so a caller who wanted to write one helper over two databases could not name
// the thing they were holding.
//
//	pgx:            tx, _ := pool.Begin(ctx); ex := pgxdrv.Tx{T: tx}
//	mydrv / msdrv:  tx, _ := pool.Begin(ctx)          // *mydrv.Tx, *msdrv.Tx
//	database/sql:   tx, _ := db.BeginTx(ctx, nil); ex := sqldrv.New(tx)
//
// Three spellings, two of which hand back a type the caller has to convert
// before generated code will take it, and one of which cannot be written
// generically at all. Tx is the one name for all of them, and DB.StartTx (see
// db.go) the one way to get it: `tx, err := pool.StartTx(ctx)`, on every
// adapter.
//
// Rollback on a finished transaction returns nil, not ErrTxDone, so that
//
//	defer tx.Rollback(ctx)
//
// beside a commit is the idiom rather than a swallowed error. Commit on a
// finished transaction returns ErrTxDone, because committing twice is a bug
// and there is no shape in which it is not.
type Tx interface {
	Executor

	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

// InTx runs fn inside one transaction and commits it, or rolls back and
// returns why.
//
// The three ways out are all handled, because the reason to have this function
// at all is that hand-written versions of it usually handle two:
//
//   - fn returns an error   → rollback, return fn's error (not the rollback's)
//   - fn panics             → rollback, re-panic with the original value
//   - fn returns nil        → commit, return the commit's error
//
// fn's error wins over the rollback's on purpose. The rollback error is nearly
// always a consequence of the first failure — a broken connection reports both
// — and returning it instead would replace the cause with the symptom at the
// one moment a caller is reading the message to find out what happened.
//
// There is no retry loop here and no attempt budget. Retrying is real —
// Retryable(err) is true for a serialization failure and a deadlock, which
// both mean "run the whole transaction again" — but how many times, how long
// to wait, and whether the work is safe to repeat are the caller's to answer,
// and a library that picked for them would be wrong in the one deployment that
// mattered. Written out, the loop is four lines:
//
//	for range 3 {
//	    err = storm.InTx(ctx, db, func(ex storm.Executor) error { ... })
//	    if !storm.Retryable(err) { break }
//	}
func InTx(ctx context.Context, db DB, fn func(ex Executor) error) (err error) {
	tx, err := db.StartTx(ctx)
	if err != nil {
		return err
	}

	// Named-result recover rather than a bool flag: a panicking fn must not
	// leave the transaction open and its connection checked out, and it must
	// not have its panic value swallowed either.
	committed := false
	defer func() {
		if p := recover(); p != nil {
			rollback(ctx, tx)
			panic(p)
		}
		if !committed {
			rollback(ctx, tx)
		}
	}()

	if err := fn(tx); err != nil {
		return err
	}

	// Set before Commit, not after. A commit that fails has still ENDED the
	// transaction, so the deferred rollback would be a second end on a
	// finished Tx — harmless per the Rollback contract, but it would also be
	// a second round trip on a connection that just told us it has a problem.
	committed = true
	return tx.Commit(ctx)
}

// RollbackTimeout bounds the rollback InTx sends when fn fails or panics.
const RollbackTimeout = 5 * time.Second

// rollback rolls tx back on a context of its own: not ctx, which is most often
// the very reason fn failed. A request whose deadline passed inside fn would
// otherwise have its ROLLBACK fail before it was sent, and the transaction
// would stay open on the server, holding its locks, until the connection was
// closed — or, on an adapter that does not discard such a connection, for
// whoever used it next. ctx's values are kept, for tracing; its deadline and
// cancellation are not, and RollbackTimeout stands in for them.
func rollback(ctx context.Context, tx Tx) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RollbackTimeout)
	defer cancel()
	_ = tx.Rollback(ctx)
}
