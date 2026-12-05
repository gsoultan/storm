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
	"fmt"
	"strings"

	"github.com/gsoultan/storm/v2/runtime"
)

// tableKeys is what the catalogue and system.columns say about one table.
type tableKeys struct {
	// cols are the table's columns in order: name, type and default
	// expression ("" for none), as system.columns gives them.
	cols [][3]string
	// keys are the table's own: primary, unique and its references out.
	keys []key
	// refs are the foreign keys of other tables that reference this one.
	refs []key
}

// exists reports whether a read returns a row.
func (e Exec) exists(ctx context.Context, query string, args []any) (bool, error) {
	q, a, err := Bind(query, args)
	if err != nil {
		return false, err
	}
	r, err := e.DB.QueryContext(ctx, q, a...)
	if err != nil {
		return false, err
	}
	found := r.Next()
	return found, errors.Join(r.Err(), r.Close())
}

func violation(kind error, k key, why string) error {
	return &runtime.ConstraintError{Kind: kind, Constraint: k.name, Table: k.table,
		Err: fmt.Errorf("chdrv: %s (%s on %s, checked by storm: ClickHouse enforces no keys)", why, k.name, k.table)}
}

// checkInsert refuses an INSERT that would break a key of its table.
func (e Exec) checkInsert(ctx context.Context, ins insert, args []any) error {
	t, err := e.keys.lookup(ctx, e.DB, ins.table)
	if err != nil || len(t.keys) == 0 {
		return err
	}
	fresh := freshRows(t, ins)
	for _, k := range t.keys {
		found, err := e.exists(ctx, checkQuery(ins.table, k, fresh), args)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		if k.kind == "foreign" {
			return violation(runtime.ErrForeignKeyViolation, k, "a reference names no "+k.ref+" row")
		}
		return violation(runtime.ErrUniqueViolation, k, "the key is already taken")
	}
	return nil
}

// onDelete performs, before w deletes from its table, what each foreign key
// referencing that table says a delete does to the rows referencing the ones
// going: every RESTRICT is checked before any child is changed.
func (e Exec) onDelete(ctx context.Context, w write, args []any) error {
	table, ok := unquote(w.table)
	if !ok {
		return nil
	}
	t, err := e.keys.lookup(ctx, e.DB, table)
	if err != nil || len(t.refs) == 0 {
		return err
	}
	going := func(k key) string {
		cond := tuple(k.parts) + " IN (SELECT " + tuple(k.refParts) + " FROM " + w.table + w.where + ")"
		if k.table == table && w.where != "" && bare(w.where) == 0 {
			// A row referencing another going in the same statement is
			// going too, so it does not hold the other back.
			cond += " AND NOT (" + strings.TrimPrefix(w.where, " WHERE ") + ")"
		}
		return cond
	}
	for _, k := range t.refs {
		if k.onDelete == "CASCADE" || k.onDelete == "SET NULL" {
			continue
		}
		found, err := e.exists(ctx, "SELECT 1 FROM "+ident(k.table)+" WHERE "+going(k)+" LIMIT 1", args)
		if err != nil {
			return err
		}
		if found {
			return violation(runtime.ErrForeignKeyViolation, k, "rows of "+k.table+" still reference the rows deleted")
		}
	}
	for _, k := range t.refs {
		var q string
		switch k.onDelete {
		case "CASCADE":
			q = "DELETE FROM " + ident(k.table) + " WHERE " + going(k)
		case "SET NULL":
			set := make([]string, len(k.parts))
			for i, p := range k.parts {
				set[i] = p + " = NULL"
			}
			q = "UPDATE " + ident(k.table) + " SET " + strings.Join(set, ", ") + " WHERE " + going(k)
		default:
			continue
		}
		if _, err := e.Exec(ctx, q, args); err != nil {
			return err
		}
	}
	return nil
}
