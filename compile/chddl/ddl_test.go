// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chddl_test

import (
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/compile/chddl"
	"github.com/gsoultan/storm/v2/schema"
)

func docs() *schema.Schema {
	return &schema.Schema{
		Enums: []*schema.Enum{{Name: "mood", Labels: []string{"sad", "ok", "happy"}}},
		Tables: []*schema.Table{{
			Name: "docs", Comment: "the docs", PrimaryKey: []string{"id"},
			Columns: []*schema.Column{
				{Name: "id", Type: schema.Type{Name: schema.TypeUUID}, NotNull: true, Default: "uuidv7()"},
				{Name: "slug", Type: schema.Type{Name: schema.TypeText}, NotNull: true, Comment: "it's the slug"},
				{Name: "score", Type: schema.Type{Name: schema.TypeInt4}, Default: "0"},
				{Name: "at", Type: schema.Type{Name: schema.TypeTimestamptz}, NotNull: true, Default: "now()"},
				{Name: "mood", Type: schema.Type{Name: "mood", Enum: true}},
				{Name: "meta", Type: schema.Type{Name: schema.TypeJSONB}, Default: "'{}'::jsonb"},
				{Name: "flag", Type: schema.Type{Name: schema.TypeBool}, NotNull: true, Default: "false"},
				{Name: "twice", Type: schema.Type{Name: schema.TypeInt4}, Generated: "score * 2"},
			},
			Uniques: []*schema.Unique{{Name: "uq_docs_slug", Columns: []string{"slug"}}},
			Checks:  []*schema.Check{{Name: "ck_score", Expr: "score >= 0"}},
			Indexes: []*schema.Index{
				{Name: "ix_score", Columns: []schema.IndexColumn{{Name: "score"}}},
				{Name: "ix_pair", Unique: true, Columns: []schema.IndexColumn{{Name: "slug"}, {Name: "lower(slug)", Expr: true}}},
			},
		}},
	}
}

func TestCreateTable(t *testing.T) {
	got, err := chddl.Create(docs())
	if err != nil {
		t.Fatal(err)
	}
	want := chddl.KeysTableDDL + `;
CREATE TABLE "docs" (
    "id" UUID,
    "slug" String COMMENT 'it\'s the slug',
    "score" Nullable(Int32) DEFAULT 0,
    "at" DateTime64(6, 'UTC') DEFAULT now64(6),
    "mood" Nullable(Enum8('sad' = 1, 'ok' = 2, 'happy' = 3)),
    "meta" Nullable(String) DEFAULT '{}',
    "flag" Bool DEFAULT false,
    "twice" Nullable(Int32) MATERIALIZED score * 2,
    CONSTRAINT "ck_score" CHECK (ifNull((score >= 0), true)),
    INDEX "uq_docs_slug" "slug" TYPE bloom_filter GRANULARITY 1,
    INDEX "ix_score" "score" TYPE minmax GRANULARITY 1,
    INDEX "ix_pair" ("slug", (lower(slug))) TYPE bloom_filter GRANULARITY 1
) ENGINE = MergeTree ORDER BY ("id") SETTINGS enable_block_number_column = 1, enable_block_offset_column = 1 COMMENT 'the docs';
INSERT INTO "_storm_keys" VALUES ('docs', 'docs_pkey', 'primary', ['"id"'], '', false, '', [], ''), ('docs', 'uq_docs_slug', 'unique', ['"slug"'], '', false, '', [], ''), ('docs', 'ix_pair', 'unique', ['"slug"', '(lower(slug))'], '', false, '', [], '');
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestEnum16PastAHundredAndTwentySevenLabels(t *testing.T) {
	labels := make([]string, 130)
	for i := range labels {
		labels[i] = strings.Repeat("x", i+1)
	}
	if got := chddl.EnumType(&schema.Enum{Labels: labels}); !strings.HasPrefix(got, "Enum16(") {
		t.Error(got[:10])
	}
}

func TestCheckRefusesWhatClickHouseCannotHold(t *testing.T) {
	s := &schema.Schema{Tables: []*schema.Table{{
		Name:      "bad",
		Excludes:  []*schema.Exclude{{Name: "x"}},
		Partition: &schema.Partition{Strategy: "RANGE"},
		Columns: []*schema.Column{
			{Name: "n", Type: schema.Type{Name: schema.TypeInt8}, Serial: true},
			{Name: "net", Type: schema.Type{Name: schema.TypeCIDR}},
			{Name: "tags", Type: schema.Type{Name: schema.TypeText, Array: true}},
			{Name: "m", Type: schema.Type{Name: "nope", Enum: true}},
		},
	}}}
	err := chddl.Check(s)
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{
		"exclusion constraints", "partitioning", "no primary key", "bad.n: ClickHouse generates no integer key",
		"bad.net is cidr", "bad.tags is an array", "enum nope is not declared",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in\n%v", want, err)
		}
	}
	if _, err := chddl.Create(s); err == nil {
		t.Error("Create rendered a refused schema")
	}
	if _, err := chddl.CreateTable(s.Tables[0], nil); err == nil {
		t.Error("an undeclared enum was rendered")
	}
}

func TestDefaults(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "now()": "now64(6)", "CURRENT_TIMESTAMP": "now64(6)", "gen_random_uuid()": "",
		"TRUE": "true", "NULL": "null", "'a'::text": "'a'", "0::numeric": "0", "lower(x)::text": "lower(x)::text",
		"42": "42",
	} {
		if got := chddl.Default(&schema.Column{Default: in}); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestNoKeyOrdersByTuple(t *testing.T) {
	got, err := chddl.CreateTable(&schema.Table{Name: "k", Columns: []*schema.Column{
		{Name: "v", Type: schema.Type{Name: schema.TypeText}, NotNull: true}}}, nil)
	if err != nil || !strings.Contains(got, "ORDER BY tuple()") {
		t.Error(got, err)
	}
}

func TestKeyRows(t *testing.T) {
	tbl := &schema.Table{
		Name:       "posts",
		Columns:    []*schema.Column{{Name: "id"}, {Name: "author_id"}, {Name: "slug"}, {Name: "deleted_at"}},
		PrimaryKey: []string{"id"},
		Indexes: []*schema.Index{
			{Name: "ix_live", Unique: true, LiveCol: "deleted_at", NullsNotDistinct: true,
				Columns: []schema.IndexColumn{{Name: "slug"}}},
			{Name: "ix_where", Unique: true, Where: "slug <> ''", Columns: []schema.IndexColumn{{Name: "slug"}}},
		},
		ForeignKeys: []*schema.ForeignKey{{Name: "fk_author", Columns: []string{"author_id"},
			RefTable: "authors", RefColumns: []string{"id"}, OnDelete: schema.Cascade}},
	}
	got := chddl.KeyRows(tbl)
	for _, want := range []string{
		`('posts', 'posts_pkey', 'primary', ['"id"'], '', false, '', [], '')`,
		`('posts', 'ix_live', 'unique', ['"slug"'], '"deleted_at" IS NULL', true, '', [], '')`,
		`('posts', 'ix_where', 'unique', ['"slug"'], 'slug <> \'\'', false, '', [], '')`,
		`('posts', 'fk_author', 'foreign', ['"author_id"'], '', false, 'authors', ['"id"'], 'CASCADE')`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s\nlacks\n%s", got, want)
		}
	}
	if chddl.KeyRows(&schema.Table{Name: "bare"}) != "" {
		t.Error("a table with no keys recorded some")
	}
	bad := &schema.Schema{Tables: []*schema.Table{{Name: "c", PrimaryKey: []string{"id"},
		Columns:     []*schema.Column{{Name: "id", Type: schema.Type{Name: schema.TypeUUID}, NotNull: true}},
		ForeignKeys: []*schema.ForeignKey{{Name: "fk", Columns: []string{"id"}, RefTable: "p", RefColumns: []string{"id"}, OnDelete: schema.SetDefault}}}}}
	if err := chddl.Check(bad); err == nil || !strings.Contains(err.Error(), "SET DEFAULT") {
		t.Errorf("SET DEFAULT: %v", err)
	}
}
