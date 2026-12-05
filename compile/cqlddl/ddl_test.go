// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqlddl_test

import (
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/compile/cqlddl"
	"github.com/gsoultan/storm/v2/schema"
)

func col(name, typ string, notNull bool) *schema.Column {
	return &schema.Column{Name: name, Type: schema.Type{Name: typ}, NotNull: notNull}
}

func TestStatements(t *testing.T) {
	s := &schema.Schema{
		Enums: []*schema.Enum{{Name: "mood", Labels: []string{"ok", "sad"}}},
		Tables: []*schema.Table{
			{Name: "authors", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
				col(`id`, schema.TypeUUID, false), col("name", schema.TypeText, true)}},
			{Name: `it's`, PrimaryKey: []string{"a", "b"}, Columns: []*schema.Column{
				col("a", schema.TypeInt8, true), col("b", schema.TypeInt4, true), col("c", schema.TypeInt2, false),
				col("ok", schema.TypeBool, false), col("p", schema.TypeNumeric, false), col("f", schema.TypeFloat8, false),
				col("raw", schema.TypeBytea, false), col("at", schema.TypeTimestamptz, false),
				{Name: "m", Type: schema.Type{Name: "mood", Enum: true}},
				col("author", schema.TypeUUID, false)},
				ForeignKeys: []*schema.ForeignKey{{Name: "fk", Columns: []string{"author"}, RefTable: "authors", RefColumns: []string{"id"}}},
			},
		},
	}
	s.Tables[1].Columns[4].Type.Precision, s.Tables[1].Columns[4].Type.Scale = 10, 2
	sts, err := cqlddl.Statements(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(sts) != 5 || sts[0] != cqlddl.SchemaTableDDL {
		t.Fatalf("%q", sts)
	}
	if sts[1] != `CREATE TABLE IF NOT EXISTS "authors" ("id" uuid, "name" text, PRIMARY KEY (("id")))` {
		t.Error(sts[1])
	}
	want := `CREATE TABLE IF NOT EXISTS "it's" ("a" bigint, "b" int, "c" smallint, "ok" boolean, "p" double, ` +
		`"f" double, "raw" blob, "at" text, "m" text, "author" uuid, PRIMARY KEY (("a", "b")))`
	if sts[3] != want {
		t.Errorf("got\n%s\nwant\n%s", sts[3], want)
	}
	for _, w := range []string{
		`INSERT INTO "_storm_schema" ("tbl", "ord", "spec") VALUES ('it''s', 1, '{"checks":[],"cols":[{"default":"","gen":"","kind":"bigint","name":"a","notnull":true},`,
		`{"default":"","gen":"","kind":"boolean","name":"ok","notnull":false}`,
		`"fks":[{"cols":["author"],"del":"NO ACTION","name":"fk","ref":"authors","refcols":["id"]}],"pk":["a","b"],"uniques":[]}')`,
	} {
		if !strings.Contains(sts[4], w) {
			t.Errorf("%s\nlacks %s", sts[4], w)
		}
	}
	all, err := cqlddl.Create(s)
	if err != nil || !strings.HasSuffix(all, ";\n") || strings.Count(all, ";\n") != 5 {
		t.Error(all, err)
	}
	if cqlddl.Ident(`a"b`) != `"a""b"` {
		t.Error(cqlddl.Ident(`a"b`))
	}
}

func TestRefusals(t *testing.T) {
	bad := &schema.Schema{Tables: []*schema.Table{{Name: "t", Columns: []*schema.Column{col("x", schema.TypeText, false)}}}}
	if _, err := cqlddl.Statements(bad); err == nil {
		t.Error("a table with no primary key")
	}
	if _, err := cqlddl.Create(bad); err == nil {
		t.Error("a table with no primary key")
	}
	if k := cqlddl.Kind(&schema.Column{Type: schema.Type{Name: schema.TypeInt4, Array: true}}); k != cqlddl.KindText {
		t.Error(k)
	}
	id := col("id", schema.TypeUUID, true)
	later := &schema.Schema{
		Unions: []*schema.Union{{Name: "u"}, {Name: "bad", Branches: []schema.UnionBranch{{Table: "t", Exprs: []schema.Expr{{Kind: schema.ExprAgg, Fn: "sum"}}}}}},
		Tables: []*schema.Table{{
			Name: "t", Pos: "m.go:3", PrimaryKey: []string{"id"}, Takes: true, Lockable: true,
			Columns: []*schema.Column{id,
				{Name: "g", Type: schema.Type{Name: schema.TypeInt4}, Generated: "d::int"},
				{Name: "d", Type: schema.Type{Name: schema.TypeInt4}, Default: "random()"}},
			Joins: []*schema.Join{{Name: "j", CTEs: []schema.CTE{{Alias: "x"}}},
				{Name: "j2", Select: []schema.JoinCol{{Expr: schema.Expr{Kind: schema.ExprAgg, Fn: "sum"}, As: "S"}}},
				{Name: "j3", OrderBy: []schema.JoinOrder{{Expr: schema.Expr{Kind: schema.ExprWindow, Fn: "rank"}}}},
				{Name: "j4", Where: &schema.Cond{Kind: schema.CondCmp, Op: "=", Left: schema.Expr{Kind: schema.ExprField}}},
				{Name: "ok", Select: []schema.JoinCol{{Expr: schema.Expr{Kind: schema.ExprCol, Col: "id"}, As: "ID"}}}},
			Aggregates: []*schema.Aggregate{{Name: "Sets", Sets: &schema.GroupingSets{}}, {Name: "Fine"}, {Name: "BadHaving",
				Having: &schema.Cond{Kind: schema.CondCmp, Left: schema.Expr{Kind: schema.ExprWindow, Fn: "rank"}}},
				{Name: "BadWhere", Where: &schema.Cond{Kind: 99}}},
			Relations: []*schema.Relation{{Field: "Parent", Target: "t", Column: "id"}, {Field: "Kids", Target: "t", ToMany: true}},
			Checks: []*schema.Check{
				{Name: "ck_ok", Expr: `g BETWEEN 1 AND 2 AND lower("d") IS NOT NULL OR CASE WHEN d > 0 THEN TRUE ELSE FALSE END`},
				{Name: "ck_fn", Expr: "random () > 0"}, {Name: "ck_col", Expr: "nope > 0"},
				{Name: "ck_op", Expr: "d ~ 'x'"}, {Name: "ck_q", Expr: `"nope" = 'it''s'`},
				{Name: "ck_open", Expr: "d = 'x"}, {Name: "arc", Expr: "(a IS NOT NULL)::int = 1", Arc: []string{"a"}},
			},
			Uniques: []*schema.Unique{{Name: "uq", Columns: []string{"lower(x)"}}},
			Indexes: []*schema.Index{
				{Name: "ix_w", Unique: true, Where: "g > 0", Columns: []schema.IndexColumn{{Name: "g"}}},
				{Name: "ix_e", Unique: true, Columns: []schema.IndexColumn{{Name: "lower(x)", Expr: true}}},
				{Name: "ix_plain", Columns: []schema.IndexColumn{{Name: "g"}}},
			},
			ForeignKeys: []*schema.ForeignKey{
				{Name: "fk_d", Columns: []string{"id"}, RefTable: "t", RefColumns: []string{"id"}, OnDelete: schema.SetDefault},
				{Name: "fk_u", Columns: []string{"id"}, RefTable: "t", RefColumns: []string{"id"}, OnUpdate: schema.Cascade, Deferrable: true},
			},
		}},
	}
	err := cqlddl.Check(later)
	if err == nil {
		t.Fatal("accepted")
	}
	if strings.Contains(err.Error(), "ck_ok") || strings.Contains(err.Error(), "arc") || strings.Contains(err.Error(), "join ok") || strings.Contains(err.Error(), "Fine") || strings.Contains(err.Error(), "union u:") || strings.Contains(err.Error(), "Parent") {
		t.Errorf("an evaluable check, or an arc's, was refused:\n%v", err)
	}
	for _, want := range []string{
		"union bad: compile/cql: not run on Cassandra yet: the aggregate sum", "aggregate Sets: compile/cql: not run on Cassandra yet: grouping sets", "aggregate BadHaving: compile/cql: not run on Cassandra yet: the window function rank", "aggregate BadWhere: compile/cql: not run on Cassandra yet: a predicate", "m.go:3: t: join j: compile/cql: a join over a declared aggregation", "join j2: compile/cql: not run on Cassandra yet: the aggregate sum", "join j3: compile/cql: not run on Cassandra yet: the window function rank", "join j4: compile/cql: not run on Cassandra yet: a JSON field", "Takes", "Lockable", "t.g's generated expression: a cast",
		"check ck_fn: the function random", "check ck_col: no column nope", "check ck_op: the operator ~",
		"check ck_q: no column nope", "check ck_open: an unterminated quote",
		"default random()", "unique key uq over an expression", "unique index ix_w with a WHERE",
		"unique index ix_e over an expression", "fk_d's ON DELETE SET DEFAULT", "fk_u's ON UPDATE action",
		"deferrable foreign key fk_u",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in\n%v", want, err)
		}
	}
}

func TestSpecRecordsTheRules(t *testing.T) {
	tb := &schema.Table{Name: "posts", PrimaryKey: []string{"id"},
		Columns: []*schema.Column{
			{Name: "id", Type: schema.Type{Name: schema.TypeUUID}, NotNull: true, Default: "uuidv7()"},
			{Name: "slug", Type: schema.Type{Name: schema.TypeText}, Default: "'x'::text"},
			{Name: "n", Type: schema.Type{Name: schema.TypeInt4}, Default: "0"},
			{Name: "at", Type: schema.Type{Name: schema.TypeTimestamptz}, Default: "now()"},
			{Name: "ok", Type: schema.Type{Name: schema.TypeBool}, Default: "TRUE"},
			{Name: "no", Type: schema.Type{Name: schema.TypeBool}, Default: "false"},
			{Name: "z", Type: schema.Type{Name: schema.TypeText}, Default: "NULL"},
			{Name: "author", Type: schema.Type{Name: schema.TypeUUID}},
			{Name: "gone", Type: schema.Type{Name: schema.TypeTimestamptz}},
			{Name: "n2", Type: schema.Type{Name: schema.TypeInt4}, Generated: "n * 2"},
		},
		Checks:  []*schema.Check{{Name: "ck_n", Expr: "n >= 0"}, {Name: "arc", Expr: "x", Arc: []string{"x"}}},
		Uniques: []*schema.Unique{{Name: "uq_slug", Columns: []string{"slug"}}},
		Indexes: []*schema.Index{{Name: "ix_live", Unique: true, LiveCol: "gone", NullsNotDistinct: true,
			Columns: []schema.IndexColumn{{Name: "n"}}}},
		ForeignKeys: []*schema.ForeignKey{
			{Name: "a", Columns: []string{"author"}, RefTable: "posts", RefColumns: []string{"id"}, OnDelete: schema.Cascade},
			{Name: "b", Columns: []string{"author"}, RefTable: "posts", RefColumns: []string{"id"}, OnDelete: schema.SetNull},
			{Name: "c", Columns: []string{"author"}, RefTable: "posts", RefColumns: []string{"id"}, OnDelete: schema.Restrict},
		},
	}
	got, err := cqlddl.Spec(tb)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`{"default":"uuid()","gen":"","kind":"uuid","name":"id","notnull":true}`, `"default":"'x'"`, `"default":"0"`,
		`"default":"now()"`, `"default":"TRUE"`, `"default":"FALSE"`, `{"default":"","gen":"","kind":"text","name":"z"`,
		`{"default":"","gen":"n * 2","kind":"int","name":"n2"`, `"checks":[{"expr":"n \u003e= 0","name":"ck_n"}]`,
		`{"cols":["slug"],"live":"","name":"uq_slug","nnd":false}`,
		`{"cols":["n"],"live":"gone","name":"ix_live","nnd":true}`,
		`"del":"CASCADE"`, `"del":"SET NULL"`, `"del":"RESTRICT"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s\nlacks %s", got, want)
		}
	}
	if _, err := cqlddl.Spec(&schema.Table{Name: "x", Columns: []*schema.Column{
		{Name: "d", Type: schema.Type{Name: schema.TypeText}, Default: "'a' || 'b'"}}}); err == nil {
		t.Error("an expression default was recorded")
	}
}
