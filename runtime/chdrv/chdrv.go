// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package chdrv is the ClickHouse port: runtime.Executor over database/sql.
//
// THE DRIVER IS YOURS, as it is for SQLite and Oracle. storm's module imports
// no ClickHouse driver; a program blank-imports one and hands storm the
// *sql.DB. storm is tested against caduceus's, registered as
// "caduceus-clickhouse" by its clickhouse/stdlib package, which a program
// blank-imports:
//
//	db, err := sql.Open("caduceus-clickhouse", chdrv.DSN("clickhouse://default@db:9000/app"))
//	pool := chdrv.NewPool(db)
//
// Open it through DSN. The settings it adds are what make ClickHouse answer
// as storm's statements assume: NULL for a LEFT JOIN's missing row, a
// rolled-up grouping column and an aggregate over no rows, and a column's
// own value, not a same-named alias's, in a WHERE.
//
// What this adds to a plain database/sql adapter, each an emulation of
// something ClickHouse does not do itself:
//
//   - Parameters. compile/clickhouse numbers them, `?1`, `?2`, so a value can
//     be bound twice; ClickHouse binds bare `?` in order. Each statement is
//     rewritten into that before it is sent, a value repeated where its
//     number repeats.
//   - Row counts. A lightweight UPDATE or DELETE reports no count, and
//     storm's API returns one: a version check is "one row changed", and a
//     delete reports what it removed. So the rows the statement's WHERE
//     selects are counted just before it runs. ClickHouse has no
//     transactions, so a write landing between the two is not counted.
//   - Values. A uuid is read back as 16 bytes, every integer as an int64 and
//     every float as a float64: the shapes runtime/valdec decodes. A Decimal
//     is bound at its own scale, a time of day and a document as text.
//   - Keys. ClickHouse enforces no primary key, unique or foreign key; see
//     keys.go for what is checked here instead, and what cannot be.
//   - Transactions. See Pool.StartTx: there are none, and what stands for one
//     says so rather than pretend.
package chdrv

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/gsoultan/storm/v2/runtime"
)

// DB is what an Exec runs against: a *sql.DB or a *sql.Conn.
type DB interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Exec is runtime.Executor over one database/sql handle.
type Exec struct {
	DB DB
	// keys caches the key catalogue; nil reads it at every checked write.
	keys *catalog
}

var _ runtime.Executor = Exec{}

// New wraps a handle.
func New(db DB) Exec { return Exec{DB: db, keys: shared(db)} }

// Query runs a read.
func (e Exec) Query(ctx context.Context, query string, args []any) (runtime.Rows, error) {
	q, a, err := Bind(query, args)
	if err != nil {
		return nil, err
	}
	r, err := e.DB.QueryContext(ctx, q, a...)
	if err != nil {
		return nil, err
	}
	return newRows(r)
}

// Exec runs a write and reports the rows it touched; see the package comment
// for how an UPDATE's or a DELETE's count is learned.
func (e Exec) Exec(ctx context.Context, query string, args []any) (int64, error) {
	w, ok := splitWrite(query)
	if !ok {
		if ins, ok := splitInsert(query); ok {
			if err := e.checkInsert(ctx, ins, args); err != nil {
				return 0, err
			}
		}
		q, a, err := Bind(query, args)
		if err != nil {
			return 0, err
		}
		res, err := e.DB.ExecContext(ctx, q, a...)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("chdrv: the driver would not report rows affected: %w", err)
		}
		return n, nil
	}
	countArgs := args
	if w.skip > 0 && w.skip <= len(args) {
		countArgs = args[w.skip:]
	}
	n, err := e.count(ctx, w.count, countArgs)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		// Nothing matches, so there is nothing to change: the write is not
		// sent, which also spares the server a mutation over no rows.
		return 0, nil
	}
	if w.del {
		if err := e.onDelete(ctx, w, args); err != nil {
			return 0, err
		}
	}
	q, a, err := Bind(w.stmt, args)
	if err != nil {
		return 0, err
	}
	if _, err := e.DB.ExecContext(ctx, q, a...); err != nil {
		return 0, err
	}
	return n, nil
}

func (e Exec) count(ctx context.Context, query string, args []any) (int64, error) {
	q, a, err := Bind(query, args)
	if err != nil {
		return 0, err
	}
	r, err := e.DB.QueryContext(ctx, q, a...)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	if !r.Next() {
		if err := r.Err(); err != nil {
			return 0, err
		}
		return 0, errors.New("chdrv: a count returned no row")
	}
	var n uint64
	if err := r.Scan(&n); err != nil {
		return 0, err
	}
	return int64(n), r.Err()
}

// Batch runs each operation in turn. ClickHouse has no pipeline a
// database/sql driver exposes, so a batch is its operations one by one.
func (e Exec) Batch(ctx context.Context, ops []runtime.BatchOp,
	each func(i int, rows runtime.Rows, affected int64, err error) error) error {
	for i, op := range ops {
		if op.WantRows {
			r, err := e.Query(ctx, op.SQL, op.Args)
			if each != nil {
				if cbErr := each(i, r, 0, err); cbErr != nil {
					if r != nil {
						r.Close()
					}
					return cbErr
				}
			}
			if r != nil {
				for r.Next() {
				}
				r.Close()
			}
			if err != nil {
				return err
			}
			continue
		}
		n, err := e.Exec(ctx, op.SQL, op.Args)
		if each != nil {
			if cbErr := each(i, nil, n, err); cbErr != nil {
				return cbErr
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// CopyFrom loads rows with multi-row INSERTs, as many rows per statement as
// maxRowsPerInsert. A bulk load is not atomic here: ClickHouse has no
// transaction to make it so, and a load that fails part-way leaves the
// statements before it written.
func (e Exec) CopyFrom(ctx context.Context, table string, cols []string,
	src runtime.CopySource) (int64, error) {
	if len(cols) == 0 {
		return 0, errors.New("chdrv: CopyFrom into " + table + " names no columns")
	}
	var (
		n     int64
		args  = make([]any, 0, maxRowsPerInsert*len(cols))
		rows  int
		stmts = map[int]string{}
	)
	flush := func() error {
		if rows == 0 {
			return nil
		}
		st, ok := stmts[rows]
		if !ok {
			st = insertRows(table, cols, rows)
			stmts[rows] = st
		}
		m, err := e.Exec(ctx, st, args)
		if err != nil {
			return err
		}
		n += m
		args, rows = args[:0], 0
		return nil
	}
	for src.Next() {
		vals := src.Values()
		if len(vals) != len(cols) {
			return n, fmt.Errorf("chdrv: CopyFrom into %s: a row has %d values for %d columns", table, len(vals), len(cols))
		}
		args = append(args, vals...)
		rows++
		if rows == maxRowsPerInsert {
			if err := flush(); err != nil {
				return n, err
			}
		}
	}
	if err := src.Err(); err != nil {
		return n, err
	}
	return n, flush()
}

// maxRowsPerInsert caps one statement's rows. Every value is a parameter the
// server parses from text, so a longer statement buys little.
const maxRowsPerInsert = 500
