// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package cqlddl renders a storm schema as Cassandra (and ScyllaDB) DDL.
//
// Each model is one table, partitioned by the model's whole primary key, so a
// read or write that names a row by its key goes to the one replica set that
// holds it. Every column is stored as compile/cql.ColumnType says.
//
// Cassandra enforces none of the rules a model states beyond the key, so they
// travel with the data: a "_storm_schema" table holds one row per table — its
// columns, their kinds, which are NOT NULL and what each defaults to, its key,
// its unique keys and its foreign keys — and runtime/caduceusdrv/cqldrv
// enforces them on every write. A program needs the keyspace and nothing else
// to open a pool.
//
// What cqldrv cannot run yet is refused here, every reason at once, before
// anything is written: see Check.
package cqlddl

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/gsoultan/storm/v2/compile/cql"
	"github.com/gsoultan/storm/v2/schema"
)

// SchemaTable holds each table's rules, one row per table.
const SchemaTable = "_storm_schema"

// SchemaTableDDL creates SchemaTable. spec is a JSON document; see Spec.
const SchemaTableDDL = `CREATE TABLE IF NOT EXISTS "` + SchemaTable + `" ("tbl" text PRIMARY KEY, "ord" int, "spec" text)`

// The kinds a column is stored as, and so converted by, in both directions.
const (
	KindUUID     = "uuid"
	KindBool     = "boolean"
	KindSmallint = "smallint"
	KindInt      = "int"
	KindBigint   = "bigint"
	KindDouble   = "double"
	KindBlob     = "blob"
	KindText     = "text"
)

// Ident quotes an identifier.
func Ident(s string) string { return cql.Ident(s) }

func lit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// Kind is the CQL type c is stored as.
func Kind(c *schema.Column) string { return cql.ColumnType(c) }

// Statements renders the schema: SchemaTable, then each table and the row
// recording its rules. Every CREATE is IF NOT EXISTS and every row an upsert,
// so applying the DDL again changes nothing.
func Statements(s *schema.Schema) ([]string, error) {
	if err := Check(s); err != nil {
		return nil, err
	}
	out := []string{SchemaTableDDL}
	for i, t := range s.Tables {
		defs := make([]string, len(t.Columns))
		for j, c := range t.Columns {
			defs[j] = Ident(c.Name) + " " + Kind(c)
		}
		pk := make([]string, len(t.PrimaryKey))
		for j, k := range t.PrimaryKey {
			pk[j] = Ident(k)
		}
		spec, err := Spec(t)
		if err != nil {
			return nil, err
		}
		out = append(out,
			"CREATE TABLE IF NOT EXISTS "+Ident(t.Name)+" ("+strings.Join(defs, ", ")+
				", PRIMARY KEY (("+strings.Join(pk, ", ")+")))",
			`INSERT INTO "`+SchemaTable+`" ("tbl", "ord", "spec") VALUES (`+lit(t.Name)+", "+
				strconv.Itoa(i)+", "+lit(spec)+")")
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

// Spec is t's rules as cqldrv reads them, a JSON object with sorted keys:
//
//	cols     [{name, kind, notnull, default, gen}]  default and gen are expressions
//	checks   [{name, expr}]
//	pk       [column]
//	uniques  [{name, cols, live, nnd}]          live: the soft-delete column
//	fks      [{name, cols, ref, refcols, del}]  del: the ON DELETE action
func Spec(t *schema.Table) (string, error) {
	cols := make([]any, len(t.Columns))
	for i, c := range t.Columns {
		d, ok := Default(c)
		if !ok {
			return "", errDefault(t, c)
		}
		cols[i] = map[string]any{"name": c.Name, "kind": Kind(c), "notnull": c.NotNull || isKey(t, c.Name), "default": d,
			"gen": c.Generated}
	}
	checks := []any{}
	for _, c := range t.Checks {
		if len(c.Arc) == 0 {
			checks = append(checks, map[string]any{"name": c.Name, "expr": c.Expr})
		}
	}
	uniques := []any{}
	for _, u := range t.Uniques {
		uniques = append(uniques, map[string]any{"name": u.Name, "cols": u.Columns, "live": "", "nnd": false})
	}
	for _, ix := range t.Indexes {
		if !ix.Unique {
			continue
		}
		names := make([]string, len(ix.Columns))
		for i, c := range ix.Columns {
			names[i] = c.Name
		}
		uniques = append(uniques, map[string]any{"name": t.IndexName(ix), "cols": names, "live": ix.LiveCol,
			"nnd": ix.NullsNotDistinct})
	}
	fks := []any{}
	for _, fk := range t.ForeignKeys {
		fks = append(fks, map[string]any{"name": fk.Name, "cols": fk.Columns, "ref": fk.RefTable,
			"refcols": fk.RefColumns, "del": action(fk.OnDelete)})
	}
	b, err := json.Marshal(map[string]any{"cols": cols, "checks": checks, "pk": t.PrimaryKey, "uniques": uniques, "fks": fks})
	return string(b), err
}

func action(a schema.Action) string {
	switch a {
	case schema.Cascade:
		return "CASCADE"
	case schema.SetNull:
		return "SET NULL"
	case schema.Restrict:
		return "RESTRICT"
	}
	return "NO ACTION"
}

func isKey(t *schema.Table, col string) bool {
	for _, k := range t.PrimaryKey {
		if k == col {
			return true
		}
	}
	return false
}

// Default is c's default as an expression cqldrv evaluates when an INSERT
// leaves the column out, "" for none. ok is false for a default it cannot
// evaluate.
func Default(c *schema.Column) (expr string, ok bool) {
	d := strings.TrimSpace(c.Default)
	switch strings.ToLower(d) {
	case "", "null":
		return "", true
	case "now()", "current_timestamp", "current_timestamp()", "localtimestamp", "transaction_timestamp()":
		return "now()", true
	case "gen_random_uuid()", "uuidv7()", "uuid_generate_v4()":
		return "uuid()", true
	case "true":
		return "TRUE", true
	case "false":
		return "FALSE", true
	}
	if i := strings.LastIndex(d, "::"); i > 0 {
		d = d[:i]
	}
	if len(d) >= 2 && d[0] == '\'' && d[len(d)-1] == '\'' &&
		!strings.Contains(strings.ReplaceAll(d[1:len(d)-1], "''", ""), "'") {
		return d, true
	}
	if _, err := strconv.ParseFloat(d, 64); err == nil {
		return d, true
	}
	return "", false
}
