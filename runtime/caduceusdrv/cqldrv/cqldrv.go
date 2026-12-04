// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package cqldrv is the Cassandra and ScyllaDB port: runtime.DB over a
// caduceus cassandra.Session.
//
// A package generated for -dialect cassandra is SQLite's, statement for
// statement. Cassandra cannot answer it — no joins, no aggregates over
// arbitrary columns, no subqueries, no unique or foreign keys, no
// transactions — so this adapter does not ask it to. Each statement runs in
// a MIRROR: an in-memory SQLite database, built from the DDL compile/cqlddl
// recorded in the keyspace, into which the tables the statement names are
// read whole from Cassandra. SQLite answers; what the statement changed is
// written back. Cassandra stores, SQLite computes, and every answer is the
// one the SQLite target gives, because it is SQLite giving it.
//
// THE SQLITE DRIVER IS YOURS, as on the SQLite target: storm imports none.
// NewPool takes an Opener that opens an empty in-memory database:
//
//	import _ "modernc.org/sqlite"
//
//	s, err := cassandra.Connect(ctx, "cassandra://db:9042/shop")
//	pool, err := cqldrv.NewPool(ctx, s, func() (*sql.DB, error) {
//		return sql.Open("sqlite", ":memory:")
//	})
//
// What that costs, and what it buys:
//
//   - Reads are whole tables. A statement reads every row of every table it
//     names, and a write every row of every table a foreign key joins to
//     one it names — that is what lets a unique key, a foreign key, a
//     cascade or an aggregate be checked as SQLite checks it. A model of
//     small tables is served well; a large one is served slowly, and the
//     cost is linear in what the statement names, not in what it returns.
//   - Writes are one logged batch. What a statement, or a transaction,
//     changed is written as upserts and deletes by primary key in a single
//     LOGGED BATCH, which Cassandra applies all or nothing. A change too
//     large for one batch (maxBatch statements) is written as several, and
//     is then not atomic.
//   - Transactions are real, up to Cassandra. StartTx pins a mirror:
//     statements see each other's writes, Rollback discards them, and
//     Commit writes them as one batch. Nothing is locked in Cassandra, so a
//     write made elsewhere between a transaction's first read and its
//     commit is overwritten, row by row, by the commit: the last writer wins.
//   - CopyFrom is multi-row INSERTs into the mirror, then one write-back.
//   - Batch is its statements in turn.
package cqldrv

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"github.com/gsoultan/caduceus/cassandra"
	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/runtime/sqlitedrv"
)

// Opener opens an empty in-memory SQLite database for a mirror. It is called
// once per mirror; each must be a database of its own.
type Opener func() (*sql.DB, error)

// maxBatch caps the statements in one logged batch, under Cassandra's
// default batch_size_fail_threshold for rows of a few hundred bytes.
const maxBatch = 100

// maxIdle is how many emptied mirrors a pool keeps for reuse.
const maxIdle = 4

// Pool is runtime.DB over a Cassandra session.
type Pool struct {
	s      *cassandra.Session
	open   Opener
	mu     sync.Mutex
	tables map[string]*table
	order  []*table
	idle   []*mirror
	// gen counts catalogue reads; a mirror built from an older one is
	// closed rather than reused.
	gen int
}

var _ runtime.DB = (*Pool)(nil)

// NewPool reads the keyspace's catalogue and returns a pool over s.
func NewPool(ctx context.Context, s *cassandra.Session, open Opener) (*Pool, error) {
	p := &Pool{s: s, open: open}
	return p, p.Refresh(ctx)
}

// Refresh reads the catalogue again, after DDL. Mirrors built for the old
// one are dropped.
func (p *Pool) Refresh(ctx context.Context) error {
	byName, ordered, err := loadCatalog(ctx, p.s)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tables, p.order = byName, ordered
	p.gen++
	for _, m := range p.idle {
		m.close()
	}
	p.idle = nil
	return nil
}

// Session is the session the pool reads and writes through.
func (p *Pool) Session() *cassandra.Session { return p.s }

func (p *Pool) get(ctx context.Context) (*mirror, error) {
	p.mu.Lock()
	if n := len(p.idle); n > 0 {
		m := p.idle[n-1]
		p.idle = p.idle[:n-1]
		p.mu.Unlock()
		return m, nil
	}
	order, gen := p.order, p.gen
	p.mu.Unlock()
	m, err := newMirror(ctx, p.open, order)
	if m != nil {
		m.gen = gen
	}
	return m, err
}

func (p *Pool) put(ctx context.Context, m *mirror) {
	if err := m.reset(ctx); err != nil {
		m.close()
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if m.gen == p.gen && len(p.idle) < maxIdle {
		p.idle = append(p.idle, m)
		return
	}
	m.close()
}

// prepare loads what q needs into m: the tables it names and, when it
// writes, every table a foreign key joins to those, transitively.
func (p *Pool) prepare(ctx context.Context, m *mirror, q string) (bool, error) {
	p.mu.Lock()
	tables := p.tables
	p.mu.Unlock()
	write := writes(q)
	need := tablesIn(q, tables)
	if write {
		seen := map[string]bool{}
		for _, n := range need {
			seen[n] = true
		}
		for i := 0; i < len(need); i++ {
			for _, near := range tables[need[i]].near {
				if !seen[near] {
					seen[near] = true
					need = append(need, near)
				}
			}
		}
	}
	for _, n := range need {
		if err := m.load(ctx, p.s, tables[n]); err != nil {
			return false, err
		}
	}
	return write, nil
}

// commit writes what the mirror changed since it was read.
func (p *Pool) commit(ctx context.Context, m *mirror) error {
	p.mu.Lock()
	tables := p.tables
	p.mu.Unlock()
	sts, err := m.changes(ctx, tables)
	if err != nil {
		return err
	}
	for len(sts) > 0 {
		n := min(len(sts), maxBatch)
		b := &cassandra.Batch{Type: cassandra.LoggedBatch}
		for _, st := range sts[:n] {
			b.Add(st.cql, st.args...)
		}
		if err := p.s.ExecBatch(ctx, b); err != nil {
			return fmt.Errorf("cqldrv: writing the mirror's changes back: %w", err)
		}
		sts = sts[n:]
	}
	return nil
}

// query runs a read, or a write that returns rows, in m.
func (p *Pool) query(ctx context.Context, m *mirror, q string, args []any, flush bool) (runtime.Rows, error) {
	write, err := p.prepare(ctx, m, q)
	if err != nil {
		return nil, err
	}
	src, err := sqlitedrv.New(m.c).Query(ctx, q, args)
	if err != nil {
		return nil, err
	}
	r, err := drain(src)
	if err != nil {
		return nil, err
	}
	if write && flush {
		if err := p.commit(ctx, m); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// exec runs a write in m.
func (p *Pool) exec(ctx context.Context, m *mirror, q string, args []any, flush bool) (int64, error) {
	write, err := p.prepare(ctx, m, q)
	if err != nil {
		return 0, err
	}
	n, err := sqlitedrv.New(m.c).Exec(ctx, q, args)
	if err != nil {
		return 0, err
	}
	if write && flush {
		if err := p.commit(ctx, m); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// copyFrom loads rows into table in m.
func (p *Pool) copyFrom(ctx context.Context, m *mirror, table string, cols []string,
	src runtime.CopySource, flush bool) (int64, error) {
	if _, err := p.prepare(ctx, m, "INSERT INTO "+ident(table)); err != nil {
		return 0, err
	}
	n, err := sqlitedrv.New(m.c).CopyFrom(ctx, table, cols, src)
	if err != nil {
		return 0, err
	}
	if flush {
		if err := p.commit(ctx, m); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// Query runs a read, or a write that returns rows, in a mirror of its own.
func (p *Pool) Query(ctx context.Context, q string, args []any) (runtime.Rows, error) {
	m, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	defer p.put(ctx, m)
	return p.query(ctx, m, q, args, true)
}

// Exec runs a write in a mirror of its own, and writes its changes back.
func (p *Pool) Exec(ctx context.Context, q string, args []any) (int64, error) {
	m, err := p.get(ctx)
	if err != nil {
		return 0, err
	}
	defer p.put(ctx, m)
	return p.exec(ctx, m, q, args, true)
}

// CopyFrom loads rows, then writes them back.
func (p *Pool) CopyFrom(ctx context.Context, table string, cols []string, src runtime.CopySource) (int64, error) {
	m, err := p.get(ctx)
	if err != nil {
		return 0, err
	}
	defer p.put(ctx, m)
	return p.copyFrom(ctx, m, table, cols, src, true)
}

// Batch runs each operation in turn, each with its own write-back.
func (p *Pool) Batch(ctx context.Context, ops []runtime.BatchOp,
	each func(i int, rows runtime.Rows, affected int64, err error) error) error {
	return batch(ctx, p, ops, each)
}

// StartTx starts a transaction: a mirror of its own, written back at Commit.
func (p *Pool) StartTx(ctx context.Context) (runtime.Tx, error) {
	m, err := p.get(ctx)
	if err != nil {
		return nil, err
	}
	return &Tx{p: p, m: m}, nil
}

// batch runs ops through e in turn.
func batch(ctx context.Context, e runtime.Executor, ops []runtime.BatchOp,
	each func(i int, rows runtime.Rows, affected int64, err error) error) error {
	for i, op := range ops {
		var (
			r   runtime.Rows
			n   int64
			err error
		)
		if op.WantRows {
			r, err = e.Query(ctx, op.SQL, op.Args)
		} else {
			n, err = e.Exec(ctx, op.SQL, op.Args)
		}
		if each != nil {
			if cbErr := each(i, r, n, err); cbErr != nil {
				return cbErr
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
