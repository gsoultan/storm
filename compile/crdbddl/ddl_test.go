// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package crdbddl_test

import (
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/compile/crdbddl"
	"github.com/gsoultan/storm/v2/compile/pgddl"
	"github.com/gsoultan/storm/v2/schema"
)

func tbl() *schema.Table {
	return &schema.Table{Name: "docs", Columns: []*schema.Column{
		{Name: "id", Type: schema.Type{Name: schema.TypeUUID}, NotNull: true},
		{Name: "slug", Type: schema.Type{Name: schema.TypeText}, NotNull: true},
		{Name: "title", Type: schema.Type{Name: schema.TypeText}},
		{Name: "meta", Type: schema.Type{Name: schema.TypeJSONB}},
		{Name: "score", Type: schema.Type{Name: schema.TypeInt4}},
	}, PrimaryKey: []string{"id"}}
}

// What only changes cost is widened, and CockroachDB's own spellings are used.
func TestCreateIndex_Widens(t *testing.T) {
	for _, c := range []struct {
		name string
		ix   *schema.Index
		want string
	}{
		{"plain", &schema.Index{Name: "i", Columns: []schema.IndexColumn{{Name: "slug"}}},
			`CREATE INDEX "i" ON "docs" ("slug");`},
		{"hash is an ordinary index", &schema.Index{Name: "i", Method: "hash",
			Columns: []schema.IndexColumn{{Name: "slug"}}},
			`CREATE INDEX "i" ON "docs" ("slug");`},
		{"brin and its storage parameter", &schema.Index{Name: "i", Method: "brin",
			Columns: []schema.IndexColumn{{Name: "score"}},
			With:    []schema.StorageParam{{Name: "pages_per_range", Value: "32"}}},
			`CREATE INDEX "i" ON "docs" ("score");`},
		{"include is storing", &schema.Index{Name: "i", Unique: true,
			Columns: []schema.IndexColumn{{Name: "slug", Desc: true, NullsLast: true}},
			Include: []string{"title"}, Where: "score > 0"},
			`CREATE UNIQUE INDEX "i" ON "docs" ("slug" DESC NULLS LAST) STORING ("title") WHERE score > 0;`},
		{"invisible is not visible", &schema.Index{Name: "i", Invisible: true,
			Columns: []schema.IndexColumn{{Name: "slug"}}},
			`CREATE INDEX "i" ON "docs" ("slug") NOT VISIBLE;`},
		{"jsonb_path_ops is the default inverted index", &schema.Index{Name: "i", Method: "gin",
			Columns: []schema.IndexColumn{{Name: "meta", OpClass: "jsonb_path_ops"}}},
			`CREATE INDEX "i" ON "docs" USING gin ("meta");`},
		{"text_pattern_ops is dropped", &schema.Index{Name: "i",
			Columns: []schema.IndexColumn{{Name: "slug", OpClass: "text_pattern_ops"}}},
			`CREATE INDEX "i" ON "docs" ("slug");`},
		{"trigram classes are built in", &schema.Index{Name: "i", Method: "gin",
			Columns: []schema.IndexColumn{{Name: "title", OpClass: "extensions.gin_trgm_ops"}}},
			`CREATE INDEX "i" ON "docs" USING gin ("title" gin_trgm_ops);`},
		{"a trigram gist is the inverted index", &schema.Index{Name: "i", Method: "gist",
			Columns: []schema.IndexColumn{{Name: "title", OpClass: "gist_trgm_ops"}}},
			`CREATE INDEX "i" ON "docs" USING gin ("title" gin_trgm_ops);`},
		{"expression", &schema.Index{Name: "i",
			Columns: []schema.IndexColumn{{Name: "lower(slug)", Expr: true}}},
			`CREATE INDEX "i" ON "docs" ((lower(slug)));`},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := crdbddl.CreateIndex(tbl(), c.ix); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

// What would change an answer is refused, every reason at once.
func TestCheck_RefusesWhatChangesAnswers(t *testing.T) {
	tb := tbl()
	tb.Columns = append(tb.Columns,
		&schema.Column{Name: "net", Type: schema.Type{Name: schema.TypeCIDR}},
		&schema.Column{Name: "doc", Type: schema.Type{Name: schema.TypeJSON}},
		&schema.Column{Name: "during", Type: schema.Type{Name: schema.TypeTstzRange}})
	tb.Indexes = []*schema.Index{
		{Name: "nnd", Unique: true, NullsNotDistinct: true, Columns: []schema.IndexColumn{{Name: "score"}}},
		{Name: "coll", Columns: []schema.IndexColumn{{Name: "slug", Collate: "C"}}},
		{Name: "sp", Method: "spgist", Columns: []schema.IndexColumn{{Name: "slug"}}},
		{Name: "gst", Method: "gist", Columns: []schema.IndexColumn{{Name: "score"}}},
	}
	tb.Excludes = []*schema.Exclude{{Name: "no_overlap", Method: "gist"}}
	tb.Partition = &schema.Partition{Strategy: "RANGE", Columns: []string{"score"}}
	tb.ForeignKeys = []*schema.ForeignKey{{Name: "fk_d", Columns: []string{"score"}, RefTable: "docs",
		RefColumns: []string{"id"}, Deferrable: true}}
	err := crdbddl.Check(&schema.Schema{Tables: []*schema.Table{tb}})
	if err == nil {
		t.Fatal("an unportable model was accepted")
	}
	for _, want := range []string{
		"docs.net is cidr", "docs.doc is json", "docs.during is tstzrange",
		"index nnd is NULLS NOT DISTINCT", "index coll orders slug by collation C",
		"index sp uses spgist", "index gst is a gist index",
		"exclusion constraint no_overlap", "PARTITION BY RANGE", "foreign key fk_d is DEFERRABLE",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q:\n%v", want, err)
		}
	}
	if _, err := crdbddl.Create(&schema.Schema{Tables: []*schema.Table{tb}}); err == nil {
		t.Error("Create rendered a model Check refuses")
	}
}

// PostgreSQL's own refusals are CockroachDB's too.
func TestCheck_IncludesPostgresRefusals(t *testing.T) {
	tb := tbl()
	tb.Indexes = []*schema.Index{{Name: "ft", Method: "fulltext", Columns: []schema.IndexColumn{{Name: "title"}}}}
	err := crdbddl.Check(&schema.Schema{Tables: []*schema.Table{tb}})
	if err == nil || !strings.Contains(err.Error(), "FULLTEXT") {
		t.Fatalf("a MySQL FULLTEXT index was not refused: %v", err)
	}
}

// A serial is an identity column at the declared width. CockroachDB's own
// serial is an INT8 of unique_rowid(), whatever width the model said.
func TestCreateTable_SerialIsIdentity(t *testing.T) {
	tb := &schema.Table{Name: "seq", Columns: []*schema.Column{
		{Name: "n", Type: schema.Type{Name: schema.TypeInt4}, Serial: true, NotNull: true},
	}, PrimaryKey: []string{"n"}}
	got := crdbddl.CreateTable(tb)
	if !strings.Contains(got, `"n" int4 GENERATED BY DEFAULT AS IDENTITY NOT NULL`) {
		t.Errorf("serial was not rendered as identity:\n%s", got)
	}
	if !tb.Columns[0].Serial {
		t.Error("CreateTable changed the caller's column")
	}
}

// The table itself is pgddl's, so the two cannot drift; indexes follow it and
// comments come last, as pgddl orders them.
func TestCreateTable_IsPgddlWithItsOwnIndexes(t *testing.T) {
	tb := tbl()
	tb.Comment = "the docs"
	tb.Indexes = []*schema.Index{{Name: "i", Method: "hash", Columns: []schema.IndexColumn{{Name: "slug"}}}}
	bare := *tb
	bare.Indexes = nil
	pg := pgddl.CreateTable(&bare)
	got := crdbddl.CreateTable(tb)
	head, _, _ := strings.Cut(pg, ";\n")
	want := head + ";\n" + `CREATE INDEX "i" ON "docs" ("slug");` + "\n" + `COMMENT ON TABLE "docs" IS 'the docs';` + "\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// No extension is installed: the trigram classes are built in.
func TestCreate_InstallsNoExtension(t *testing.T) {
	tb := tbl()
	tb.Indexes = []*schema.Index{{Name: "i", Method: "gin", Columns: []schema.IndexColumn{{Name: "title", OpClass: "gin_trgm_ops"}}}}
	got, err := crdbddl.Create(&schema.Schema{Tables: []*schema.Table{tb}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "EXTENSION") || strings.Contains(got, "DO $storm$") {
		t.Errorf("an extension was installed:\n%s", got)
	}
}
