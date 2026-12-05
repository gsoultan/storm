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
//	s, err := cassandra.Connect(ctx, "cassandra://db:9042/shop")
//	pool, err := cqldrv.NewPool(ctx, s)
//
// A package generated for -dialect cassandra sends the statements
// compile/cql writes, and this adapter runs them as CQL. What a statement
// asks that CQL can answer goes to the server as written; what it cannot is
// finished here, over the rows the server returned:
//
//   - Reads. A WHERE that names every primary key column — by =, or by IN —
//     reads those partitions and nothing else, one keyed SELECT each. Any
//     other WHERE is a scan: the columns it sets equal to one value are
//     filtered at the server (ALLOW FILTERING), and the rest of the WHERE,
//     the ORDER BY, the OFFSET and the LIMIT are applied here. A scan reads
//     every row the server filter lets through, so a model read mostly by
//     key is served well, and one read by other columns is served as a scan
//     of what those columns select.
//   - Writes. An INSERT is a lightweight transaction, IF NOT EXISTS, so a
//     duplicate key is refused as runtime.ErrUniqueViolation rather than
//     overwriting a row. An UPDATE or DELETE reads the rows its WHERE
//     matches, then writes each by its key as a lightweight transaction
//     conditioned on the row still holding what was read in every column the
//     statement reads or writes; a row another writer changed in between is
//     read again, and written if it still matches. Each row is atomic; a
//     statement over several rows is not.
//   - Rules. compile/cqlddl records each table's NOT NULL columns, defaults,
//     unique keys and foreign keys in the keyspace, and every write is held
//     to them here: a unique key is looked up before a row takes it, a
//     foreign key's parent before a row points at it, and a DELETE performs
//     each referencing key's ON DELETE action. Those checks read before they
//     write, and nothing locks between the two: two writers racing for the
//     same unique value can both win. The primary key alone is enforced by
//     the server.
//   - Transactions. There are none. StartTx is a unit of work whose writes
//     are made as they are run; Rollback after a write reports ErrNoRollback.
//   - CopyFrom is one insert per row; Batch is its operations in turn.
//
// Values are held as runtime/sqlitedrv binds them — a time is fixed-width
// UTC text, so text order is time order — and the generated package's
// decoders are SQLite's.
package cqldrv

import (
	"context"
	"errors"
	"sync"

	"github.com/gsoultan/caduceus/cassandra"
	"github.com/gsoultan/storm/v2/runtime"
)

// Pool is runtime.DB over a Cassandra session.
type Pool struct {
	s *cassandra.Session

	mu    sync.RWMutex
	cat   map[string]*table
	stmts map[string]*stmt // bound to cat, by text
}

var _ runtime.DB = (*Pool)(nil)

// NewPool reads the keyspace's _storm_schema and returns a pool over s.
func NewPool(ctx context.Context, s *cassandra.Session) (*Pool, error) {
	p := &Pool{s: s}
	if err := p.Refresh(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// Refresh reads _storm_schema again, after a migration changed it.
func (p *Pool) Refresh(ctx context.Context) error {
	cat, err := loadCatalog(ctx, p.s)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.cat, p.stmts = cat, map[string]*stmt{}
	p.mu.Unlock()
	return nil
}

// Session is the session the pool runs on.
func (p *Pool) Session() *cassandra.Session { return p.s }

func (p *Pool) table(_ context.Context, name string) (*table, error) {
	p.mu.RLock()
	t := p.cat[name]
	p.mu.RUnlock()
	if t == nil {
		return nil, errors.New("cqldrv: _storm_schema holds no table " + name + "; apply storm's DDL, then Refresh")
	}
	return t, nil
}

// bound is q parsed and bound to its table.
func (p *Pool) bound(ctx context.Context, q string) (*stmt, *table, error) {
	p.mu.RLock()
	st := p.stmts[q]
	p.mu.RUnlock()
	if st != nil {
		t, err := p.table(ctx, st.table)
		return st, t, err
	}
	parsed, err := parseCached(q)
	if err != nil {
		return nil, nil, err
	}
	t, err := p.table(ctx, parsed.table)
	if err != nil {
		return nil, nil, err
	}
	st = parsed.clone()
	if err := p.bind(ctx, st, t); err != nil {
		return nil, nil, err
	}
	p.mu.Lock()
	if len(p.stmts) >= parsedCap {
		p.stmts = map[string]*stmt{}
	}
	p.stmts[q] = st
	p.mu.Unlock()
	return st, t, nil
}

// bind resolves every name in st against t, its joined tables, or, for a
// union, each branch's own table.
func (p *Pool) bind(ctx context.Context, st *stmt, t *table) error {
	if len(st.branches) > 0 {
		for _, br := range st.branches {
			bt, err := p.table(ctx, br.table)
			if err != nil {
				return err
			}
			if err := p.bind(ctx, br, bt); err != nil {
				return err
			}
		}
		for _, n := range []*node{st.limit, st.offset} {
			if err := bindIn(n, []*table{t}, []string{""}, nil); err != nil {
				return err
			}
		}
		return bindOrder(st.order, st.outNames)
	}
	look := func(name string) (*table, error) { return p.table(ctx, name) }
	if st.outs != nil || len(st.jtabs) > 0 {
		for _, name := range st.jtabs {
			u, err := p.table(ctx, name)
			if err != nil {
				return err
			}
			st.jt = append(st.jt, u)
		}
		tabs, aliases, offs := joined(st, t)
		grouped := st.grouped()
		outputs := map[*node]bool{}
		if grouped {
			// An aggregation's ORDER BY names its outputs, not its rows.
			for _, o := range st.order {
				outputs[o] = true
			}
		}
		for _, n := range st.nodes() {
			if outputs[n] {
				continue
			}
			if err := bindJoin(n, tabs, aliases, offs); err != nil {
				return err
			}
		}
		if grouped {
			if err := bindGroup(st); err != nil {
				return err
			}
		}
	} else {
		for _, n := range st.nodes() {
			if err := bindIn(n, []*table{t}, []string{""}, look); err != nil {
				return err
			}
		}
	}
	if st.per != "" {
		if _, ok := t.index[st.per]; !ok {
			return errors.New("cqldrv: " + t.name + " has no column " + st.per)
		}
	}
	if st.rdir != 0 {
		if _, ok := t.index[st.rparent]; !ok {
			return errors.New("cqldrv: " + t.name + " has no column " + st.rparent)
		}
		if root(st) == nil {
			return errors.New("cqldrv: a traversal reads its roots by key IN a list")
		}
	}
	for _, c := range st.cols {
		if _, ok := t.index[c]; !ok {
			return errors.New("cqldrv: " + t.name + " has no column " + c)
		}
	}
	return nil
}

// Query runs a read.
func (p *Pool) Query(ctx context.Context, q string, args []any) (runtime.Rows, error) {
	return p.query(ctx, q, args)
}

// Exec runs a write and reports the rows it changed.
func (p *Pool) Exec(ctx context.Context, q string, args []any) (int64, error) {
	return p.exec(ctx, q, args)
}

// CopyFrom inserts rows one at a time.
func (p *Pool) CopyFrom(ctx context.Context, table string, cols []string, src runtime.CopySource) (int64, error) {
	return p.copyFrom(ctx, table, cols, src)
}

// Batch runs each operation in turn.
func (p *Pool) Batch(ctx context.Context, ops []runtime.BatchOp,
	each func(i int, rows runtime.Rows, affected int64, err error) error) error {
	return batch(ctx, p, ops, each)
}

// StartTx starts a unit of work; see Tx.
func (p *Pool) StartTx(context.Context) (runtime.Tx, error) { return &Tx{p: p}, nil }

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
