// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chddl

import (
	"strings"

	"github.com/gsoultan/storm/v2/schema"
)

// KeysTable is the catalogue of the keys ClickHouse does not enforce.
//
// A MergeTree's ORDER BY sorts; it does not refuse a second row with the same
// key, and ClickHouse has no UNIQUE and no FOREIGN KEY at all. storm's API
// promises all three, so runtime/chdrv enforces them, and this table is how
// it knows what to enforce: one row per primary key, unique constraint,
// unique index and foreign key, written by the same DDL that created the
// tables. A database that never ran storm's DDL has no such table, and
// nothing is enforced on it.
//
// Each key is stored as SQL over its table's columns — a quoted column name
// or a parenthesised expression — so an expression unique such as
// lower(email) is checked as one.
const KeysTable = "_storm_keys"

// KeysTableDDL creates KeysTable. A ReplacingMergeTree, so running the DDL
// again replaces a key's row rather than adding a second one; it is read
// with FINAL.
const KeysTableDDL = `CREATE TABLE IF NOT EXISTS "` + KeysTable + `" (
    "tbl" String,
    "name" String,
    "kind" String,
    "parts" Array(String),
    "pred" String,
    "nulls_equal" Bool,
    "ref_tbl" String,
    "ref_parts" Array(String),
    "on_delete" String
) ENGINE = ReplacingMergeTree ORDER BY ("tbl", "name")`

// The kinds a KeysTable row has.
const (
	KeyPrimary = "primary"
	KeyUnique  = "unique"
	KeyForeign = "foreign"
)

// KeyRows renders the INSERT that records t's keys in KeysTable, or "" for a
// table with none.
func KeyRows(t *schema.Table) string {
	var rows []string
	add := func(name, kind string, parts []string, pred string, nullsEqual bool, ref string, refParts []string, onDelete string) {
		rows = append(rows, "("+strings.Join([]string{
			quoteLit(t.Name), quoteLit(name), quoteLit(kind), litArray(parts), quoteLit(pred),
			boolLit(nullsEqual), quoteLit(ref), litArray(refParts), quoteLit(onDelete),
		}, ", ")+")")
	}
	if len(t.PrimaryKey) > 0 {
		add(t.Name+"_pkey", KeyPrimary, keyParts(t, t.PrimaryKey), "", false, "", nil, "")
	}
	for _, u := range t.Uniques {
		add(u.Name, KeyUnique, keyParts(t, u.Columns), "", false, "", nil, "")
	}
	for _, ix := range t.Indexes {
		if !ix.Unique {
			continue
		}
		parts := make([]string, len(ix.Columns))
		for i, c := range ix.Columns {
			if c.Expr {
				parts[i] = "(" + c.Name + ")"
			} else {
				parts[i] = Ident(c.Name)
			}
		}
		pred := ix.Where
		if ix.LiveCol != "" {
			pred = Ident(ix.LiveCol) + " IS NULL"
		}
		add(t.IndexName(ix), KeyUnique, parts, pred, ix.NullsNotDistinct, "", nil, "")
	}
	for _, fk := range t.ForeignKeys {
		add(fk.Name, KeyForeign, keyParts(t, fk.Columns), "", false, fk.RefTable,
			identParts(fk.RefColumns), string(fk.OnDelete))
	}
	if len(rows) == 0 {
		return ""
	}
	return `INSERT INTO "` + KeysTable + `" VALUES ` + strings.Join(rows, ", ")
}

// keyParts quotes each name that is one of t's columns and parenthesises
// anything else, which is an expression.
func keyParts(t *schema.Table, names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		if t.Column(n) != nil {
			out[i] = Ident(n)
		} else {
			out[i] = "(" + n + ")"
		}
	}
	return out
}

func identParts(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = Ident(n)
	}
	return out
}

func litArray(parts []string) string {
	q := make([]string, len(parts))
	for i, p := range parts {
		q[i] = quoteLit(p)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func boolLit(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
