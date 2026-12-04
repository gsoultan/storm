// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package cqlddl renders a storm schema as Cassandra (and ScyllaDB) DDL.
//
// A package generated for Cassandra runs SQLite's SQL: runtime/caduceusdrv/cqldrv
// loads the rows a statement touches into an in-memory SQLite database built
// from compile/liteddl's DDL, runs the statement there, and writes what
// changed back. So the tables here are STORAGE — one per model, keyed by the
// model's primary key, every column in the form the mirror reads it in — and
// every rule the model states (a unique key, a foreign key, a CHECK, a
// default) is the mirror's to enforce, written by compile/liteddl.
//
// The mirror's DDL travels with the data: a "_storm_schema" table holds each
// table's SQLite statements, its columns and the kind each is stored as, so a
// program needs the keyspace and nothing else to open a pool.
package cqlddl

import (
	"fmt"
	"strings"

	"github.com/gsoultan/storm/v2/compile/liteddl"
	"github.com/gsoultan/storm/v2/schema"
)

// SchemaTable holds the mirror's DDL, one row per table.
const SchemaTable = "_storm_schema"

// SchemaTableDDL creates SchemaTable.
const SchemaTableDDL = `CREATE TABLE IF NOT EXISTS "` + SchemaTable + `" (` +
	`"tbl" text PRIMARY KEY, "ord" int, "ddl" list<text>, "cols" list<text>, "kinds" list<text>, "pk" list<text>)`

// The kinds a column is stored as, and so converted by, in both directions.
const (
	KindUUID     = "uuid"
	KindBool     = "bool"
	KindSmallint = "smallint"
	KindInt      = "int"
	KindBigint   = "bigint"
	KindDouble   = "double"
	KindBlob     = "blob"
	KindText     = "text"
)

// Ident quotes an identifier. Cassandra folds an unquoted one to lower case,
// so every one is quoted and keeps the model's spelling.
func Ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func lit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func litList(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = lit(x)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// Kind is the form c is stored in: its own CQL type where SQLite holds the
// value as that type, text where SQLite holds text — a timestamp, a date, a
// document, an enum label — and double for a numeric, which SQLite holds as
// a 64-bit float.
func Kind(c *schema.Column) string {
	if c.Type.Enum || c.Type.Array {
		return KindText
	}
	switch c.Type.Name {
	case schema.TypeUUID:
		return KindUUID
	case schema.TypeBool:
		return KindBool
	case schema.TypeInt2:
		return KindSmallint
	case schema.TypeInt4:
		return KindInt
	case schema.TypeInt8:
		return KindBigint
	case schema.TypeFloat4, schema.TypeFloat8, schema.TypeNumeric:
		return KindDouble
	case schema.TypeBytea:
		return KindBlob
	}
	return KindText
}

// Check reports what Cassandra cannot hold: whatever SQLite cannot, since the
// mirror is SQLite, and a table with no primary key, which Cassandra cannot
// store at all.
func Check(s *schema.Schema) error {
	return liteddl.Check(s)
}

// Statements renders the schema: SchemaTable, then each table and the row
// recording its mirror DDL. Every CREATE is IF NOT EXISTS and every row an
// upsert, so applying the DDL again changes nothing.
func Statements(s *schema.Schema) ([]string, error) {
	if err := Check(s); err != nil {
		return nil, err
	}
	enums := map[string]*schema.Enum{}
	for _, e := range s.Enums {
		enums[e.Name] = e
	}
	out := []string{SchemaTableDDL}
	for i, t := range s.Tables {
		mirror, err := liteddl.CreateTable(t, enums)
		if err != nil {
			return nil, err
		}
		ddl := append([]string{mirror}, liteddl.Indexes(t)...)
		cols := make([]string, len(t.Columns))
		kinds := make([]string, len(t.Columns))
		defs := make([]string, len(t.Columns))
		for j, c := range t.Columns {
			cols[j], kinds[j] = c.Name, Kind(c)
			defs[j] = Ident(c.Name) + " " + kinds[j]
			if kinds[j] == KindBool {
				defs[j] = Ident(c.Name) + " boolean"
			}
		}
		pk := make([]string, len(t.PrimaryKey))
		for j, k := range t.PrimaryKey {
			pk[j] = Ident(k)
		}
		out = append(out,
			"CREATE TABLE IF NOT EXISTS "+Ident(t.Name)+" ("+strings.Join(defs, ", ")+
				", PRIMARY KEY (("+strings.Join(pk, ", ")+")))",
			fmt.Sprintf(`INSERT INTO "%s" ("tbl", "ord", "ddl", "cols", "kinds", "pk") VALUES (%s, %d, %s, %s, %s, %s)`,
				SchemaTable, lit(t.Name), i, litList(ddl), litList(cols), litList(kinds), litList(t.PrimaryKey)))
	}
	return out, nil
}

// Create renders the whole schema, statements separated by ";\n".
func Create(s *schema.Schema) (string, error) {
	sts, err := Statements(s)
	if err != nil {
		return "", err
	}
	return strings.Join(sts, ";\n") + ";\n", nil
}
