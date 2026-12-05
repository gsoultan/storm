// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package codegen_test

import (
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/compile/cqlddl"
	"github.com/gsoultan/storm/v2/schema"
)

// cqlModel is what compile/cqlddl accepts today: keys, uniques, foreign keys,
// soft delete, a version, a counter, a document, a CHECK, a generated column
// and the scalar kinds.
func cqlModel() *schema.Schema {
	uuid := func(n string, nn bool) *schema.Column {
		return &schema.Column{Name: n, Type: schema.Type{Name: schema.TypeUUID}, NotNull: nn}
	}
	return &schema.Schema{Tables: []*schema.Table{
		{Name: "authors", GoName: "Author", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
			{Name: "id", Type: schema.Type{Name: schema.TypeUUID}, NotNull: true, Default: "uuidv7()"},
			{Name: "email", Type: schema.Type{Name: schema.TypeText}, NotNull: true},
		}, Uniques: []*schema.Unique{{Name: "uq_authors_email", Columns: []string{"email"}}}},
		{Name: "posts", GoName: "Post", PrimaryKey: []string{"id"}, SoftDelete: "deleted_at", Columns: []*schema.Column{
			{Name: "id", Type: schema.Type{Name: schema.TypeUUID}, NotNull: true, Default: "uuidv7()"},
			uuid("author_id", true),
			{Name: "title", Type: schema.Type{Name: schema.TypeText}, NotNull: true},
			{Name: "hits", Type: schema.Type{Name: schema.TypeInt8}, NotNull: true, Default: "0"},
			{Name: "ver", Type: schema.Type{Name: schema.TypeInt8}, NotNull: true, Default: "1", Version: true},
			{Name: "meta", Type: schema.Type{Name: schema.TypeJSONB}},
			{Name: "at", Type: schema.Type{Name: schema.TypeTimestamptz}, NotNull: true, Default: "now()"},
			{Name: "deleted_at", Type: schema.Type{Name: schema.TypeTimestamptz}},
			{Name: "title_len", Type: schema.Type{Name: schema.TypeInt4}, Generated: "char_length(title)"},
		}, Checks: []*schema.Check{{Name: "ck_posts_hits", Expr: "hits >= 0"}}, ForeignKeys: []*schema.ForeignKey{{Name: "fk_posts_author", Columns: []string{"author_id"},
			RefTable: "authors", RefColumns: []string{"id"}, OnDelete: schema.Cascade}}},
	}}
}

// A Cassandra package sends compile/cql's statements: CQL's shape, with the
// functions cqldrv finishes on the client, and nothing SQLite-only.
func TestCassandraGeneratesCQL(t *testing.T) {
	if codegen.DialectCassandra.String() != "cassandra" {
		t.Error(codegen.DialectCassandra.String())
	}
	s := cqlModel()
	if err := cqlddl.Check(s); err != nil {
		t.Fatal(err)
	}
	files, err := codegen.Package(s, codegen.PackageOptions{
		Dir: t.TempDir(), Import: "github.com/gsoultan/storm/v2", Dialect: codegen.DialectCassandra,
		Package: "store", PackageImport: "example.com/store",
	})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, src := range files {
		b.Write(src)
	}
	src := b.String()
	for _, want := range []string{
		"runtime.SQLitePlaceholder",
		`SELECT "id", "author_id", "title"`,
		`UPDATE "posts" SET "deleted_at" = now()`,
		`json_contains(\"meta\", ?`,
		`starts_with(\"title\", ?`,
		`DELETE FROM "posts"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the Cassandra package lacks %s", want)
		}
	}
	for _, absent := range []string{
		"json_each", "strftime", "ON CONFLICT", "` RETURNING", "FOR UPDATE",
		"func (q Query) ForUpdate()", "func (q Query) Take(",
	} {
		if strings.Contains(src, absent) {
			t.Errorf("the Cassandra package has %s", absent)
		}
	}
}
