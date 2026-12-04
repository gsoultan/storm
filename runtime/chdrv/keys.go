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
	"errors"
	"sync"
)

// The keys ClickHouse does not enforce, enforced here.
//
// A MergeTree's ORDER BY sorts; it refuses no duplicate. There is no UNIQUE
// and no FOREIGN KEY. compile/chddl records every primary key, unique and
// foreign key the model declares in a catalogue table, "_storm_keys", and
// this file reads it:
//
//   - an INSERT … VALUES is refused with runtime.ErrUniqueViolation when a
//     new row's primary or unique key is already taken, by a stored row or
//     by another row of the same statement, and with
//     runtime.ErrForeignKeyViolation when a reference names no parent;
//   - a DELETE performs each foreign key's ON DELETE: CASCADE deletes the
//     children, SET NULL clears their reference, and RESTRICT or NO ACTION
//     refuses with runtime.ErrForeignKeyViolation.
//
// The limits are ClickHouse's. Each check is a read just before the write,
// and nothing holds the answer still between the two, so two writers
// inserting the same key at the same instant can both succeed. A database
// with no catalogue — DDL storm did not write — has nothing enforced.
// An INSERT … SELECT and an UPDATE are not checked.

const keysTable = `"_storm_keys"`

// catalog caches tableKeys per table for one handle. A table's entry is read
// once, at its first checked write, so DDL run after that is not seen until
// the pool is opened again.
type catalog struct {
	mu     sync.Mutex
	tables map[string]*tableKeys
}

var catalogs sync.Map // handle → *catalog

// shared is the catalog for a handle, made on first use.
func shared(h any) *catalog {
	c, _ := catalogs.LoadOrStore(h, &catalog{})
	return c.(*catalog)
}

func (c *catalog) lookup(ctx context.Context, db DB, table string) (*tableKeys, error) {
	if c == nil {
		return loadKeys(ctx, db, table)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.tables[table]; ok {
		return t, nil
	}
	t, err := loadKeys(ctx, db, table)
	if err != nil {
		return nil, err
	}
	if c.tables == nil {
		c.tables = map[string]*tableKeys{}
	}
	c.tables[table] = t
	return t, nil
}

func loadKeys(ctx context.Context, db DB, table string) (*tableKeys, error) {
	t := &tableKeys{}
	r, err := db.QueryContext(ctx, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = '_storm_keys'")
	if err != nil {
		return nil, err
	}
	var n uint64
	if r.Next() {
		err = r.Scan(&n)
	}
	if cerr := r.Close(); err == nil {
		err = cerr
	}
	if err != nil || n == 0 {
		return t, err
	}
	r, err = db.QueryContext(ctx, "SELECT tbl, name, kind, parts, pred, nulls_equal, ref_tbl, ref_parts, on_delete FROM "+
		keysTable+" FINAL WHERE tbl = ? OR ref_tbl = ? ORDER BY tbl, name", table, table)
	if err != nil {
		return nil, err
	}
	for r.Next() {
		var k key
		if err := r.Scan(&k.table, &k.name, &k.kind, &k.parts, &k.pred, &k.nullsEqual, &k.ref, &k.refParts, &k.onDelete); err != nil {
			r.Close()
			return nil, err
		}
		if k.table == table {
			t.keys = append(t.keys, k)
		}
		if k.kind == "foreign" && k.ref == table {
			t.refs = append(t.refs, k)
		}
	}
	if err := errors.Join(r.Err(), r.Close()); err != nil {
		return nil, err
	}
	if len(t.keys) == 0 {
		return t, nil
	}
	r, err = db.QueryContext(ctx, "SELECT name, type, if(default_kind IN ('DEFAULT', 'MATERIALIZED', 'ALIAS'), default_expression, '') "+
		"FROM system.columns WHERE database = currentDatabase() AND table = ? ORDER BY position", table)
	if err != nil {
		return nil, err
	}
	for r.Next() {
		var c [3]string
		if err := r.Scan(&c[0], &c[1], &c[2]); err != nil {
			r.Close()
			return nil, err
		}
		t.cols = append(t.cols, c)
	}
	return t, errors.Join(r.Err(), r.Close())
}
