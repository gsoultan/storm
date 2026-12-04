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
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/gsoultan/caduceus/cassandra"
)

// mirror is one in-memory SQLite database built from the catalogue's DDL,
// holding the rows statements have needed so far and, for each table, what
// Cassandra held when they were read.
type mirror struct {
	db *sql.DB
	c  *sql.Conn // the one connection: an in-memory database lives in it
	// seen is, per loaded table, each row as Cassandra held it, by key.
	seen map[string]map[string][]any
	gen  int // the catalogue it was built from
}

// newMirror opens an empty database through open and creates every table.
func newMirror(ctx context.Context, open Opener, tables []*table) (*mirror, error) {
	db, err := open()
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)
	c, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, err
	}
	m := &mirror{db: db, c: c, seen: map[string]map[string][]any{}}
	for _, t := range tables {
		for _, st := range t.ddl {
			if _, err := c.ExecContext(ctx, st); err != nil {
				m.close()
				return nil, fmt.Errorf("cqldrv: building the mirror of %s: %w", t.name, err)
			}
		}
	}
	if _, err := c.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		m.close()
		return nil, err
	}
	return m, nil
}

func (m *mirror) close() {
	m.c.Close()
	m.db.Close()
}

// load reads t from Cassandra into the mirror, unless it is there already.
//
// Every row, whatever the statement asks: the mirror answers as SQLite would
// only over the rows SQLite would see, and a unique key, a foreign key or an
// aggregate is a question about all of them.
func (m *mirror) load(ctx context.Context, s *cassandra.Session, t *table) error {
	if _, ok := m.seen[t.name]; ok {
		return nil
	}
	seen := map[string][]any{}
	if _, err := m.c.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	err := func() error {
		tx, err := m.c.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		ins, err := tx.PrepareContext(ctx, t.insert())
		if err != nil {
			return err
		}
		defer ins.Close()
		it := s.Query(ctx, t.selectAll())
		for it.Next() {
			row, err := it.Values()
			if err != nil {
				it.Close()
				return err
			}
			vals := make([]any, len(row))
			for i, v := range row {
				if vals[i], err = toMirror(t.kinds[i], v); err != nil {
					it.Close()
					return err
				}
			}
			if _, err := ins.ExecContext(ctx, vals...); err != nil {
				it.Close()
				return fmt.Errorf("cqldrv: loading %s into the mirror: %w", t.name, err)
			}
			seen[t.key(row)] = row
		}
		if err := it.Close(); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if _, perr := m.c.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err == nil {
		err = perr
	}
	if err != nil {
		return err
	}
	m.seen[t.name] = seen
	return nil
}

// key is a row's primary key as one comparable string.
func (t *table) key(row []any) string {
	var b strings.Builder
	for _, i := range t.pk {
		v := row[i]
		switch x := v.(type) {
		case []byte:
			v = string(x)
		case cassandra.UUID:
			v = string(x[:])
		case int16:
			v = int64(x)
		case int32:
			v = int64(x)
		}
		fmt.Fprintf(&b, "%T:%v\x00", v, v)
	}
	return b.String()
}

// changes reads every loaded table back out of the mirror and returns the
// CQL that makes Cassandra hold what it holds: an upsert for each row that
// is new or differs, a delete for each that is gone.
func (m *mirror) changes(ctx context.Context, tables map[string]*table) ([]stmt, error) {
	var out []stmt
	for name, seen := range m.seen {
		t := tables[name]
		rows, err := m.c.QueryContext(ctx, t.selectMirror())
		if err != nil {
			return nil, err
		}
		now := map[string]bool{}
		for rows.Next() {
			vals := make([]any, len(t.cols))
			ptrs := make([]any, len(vals))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, err
			}
			for i, v := range vals {
				if vals[i], err = toStore(t.kinds[i], v); err != nil {
					rows.Close()
					return nil, fmt.Errorf("cqldrv: %s.%s: %w", t.name, t.cols[i], err)
				}
			}
			k := t.key(vals)
			now[k] = true
			if old, ok := seen[k]; ok && sameRow(old, vals) {
				continue
			}
			out = append(out, stmt{t.insert(), vals})
			seen[k] = vals
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
		for k, old := range seen {
			if now[k] {
				continue
			}
			args := make([]any, len(t.pk))
			for i, c := range t.pk {
				args[i] = old[c]
			}
			out = append(out, stmt{t.remove(), args})
			delete(seen, k)
		}
	}
	return out, nil
}

func sameRow(a, b []any) bool {
	for i := range a {
		if !same(a[i], b[i]) {
			return false
		}
	}
	return true
}

// reset empties every loaded table, so the mirror can serve another
// statement. The schema stays.
func (m *mirror) reset(ctx context.Context) error {
	if len(m.seen) == 0 {
		return nil
	}
	if _, err := m.c.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	for name := range m.seen {
		if _, err := m.c.ExecContext(ctx, "DELETE FROM "+ident(name)); err != nil {
			return err
		}
		delete(m.seen, name)
	}
	_, err := m.c.ExecContext(ctx, "PRAGMA foreign_keys = ON")
	return err
}
