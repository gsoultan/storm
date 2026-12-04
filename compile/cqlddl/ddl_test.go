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
				col(`id`, schema.TypeUUID, true), col("name", schema.TypeText, true)}},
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
		`INSERT INTO "_storm_schema" ("tbl", "ord", "ddl", "cols", "kinds", "pk") VALUES ('it''s', 1, ['CREATE TABLE "it''s" (`,
		`REFERENCES "authors"`,
		`['a', 'b', 'c', 'ok', 'p', 'f', 'raw', 'at', 'm', 'author'], ['bigint', 'int', 'smallint', 'bool', 'double', 'double', 'blob', 'text', 'text', 'uuid'], ['a', 'b'])`,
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
}
