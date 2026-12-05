// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cql_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/compile/cql"
	"github.com/gsoultan/storm/v2/schema"
)

func TestReads(t *testing.T) {
	for got, want := range map[string]string{
		cql.Ident(`a"b`): `"a""b"`,
		cql.SelectPrefix("t", []string{"a", "b"}):   `SELECT "a", "b" FROM "t"`,
		cql.CountPrefix("t"):                        `SELECT count(*) FROM "t"`,
		cql.ExistsPrefix("t") + cql.ExistsSuffix():  `SELECT 1 FROM "t" LIMIT 1`,
		cql.SoftDeleteWhere("d"):                    `"d" IS NULL`,
		cql.DefaultOrderBy([]string{"a", "b"}, "x"): `"a", "b"`,
		cql.DefaultOrderBy(nil, "x"):                `"x"`,
		cql.LimitOffsetSuffix(true):                 ` LIMIT ? OFFSET ?`,
		cql.LimitOffsetSuffix(false):                ` LIMIT ?`,
		cql.OrderTerm(0, "a"):                       `a`,
		cql.OrderTerm(1, "a"):                       `a DESC`,
		cql.OrderTerm(2, "a"):                       `a ASC NULLS FIRST`,
		cql.OrderTerm(3, "a"):                       `a DESC NULLS LAST`,
		cql.RowCmpOp(0) + cql.RowCmpOp(1):           ` >  < `,
		string(cql.LiveFor("", "d")):                `"d" IS NULL`,
		string(cql.LiveFor("x", "d")):               `"x"."d" IS NULL`,
		string(cql.LiveFor("x", "")):                ``,
		cql.ColumnType(&schema.Column{Type: schema.Type{Name: schema.TypeNumeric}}): "double",
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	for op, want := range map[string]string{
		"Eq": `"c" = ?`, "EqLower": `lower("c") = lower(?)`, "IsNull": `"c" IS NULL`,
		"TextHasPrefix": `starts_with("c", ?)`, "NullOrEmpty": `coalesce("c", '') = ''`,
		"JSONIsEmpty": `json_is_empty("c")`, "In": `"c" IN ?`,
	} {
		a, b, ok := cql.Frag(op, `"c"`)
		if !ok || a+b != want {
			t.Errorf("%s: %q, want %q", op, a+b, want)
		}
	}
	if _, _, ok := cql.Frag("Matches", `"c"`); ok {
		t.Error("full-text search has no lowering")
	}
}

func TestWrites(t *testing.T) {
	got, err := cql.InsertStmt("t", []string{"a", "b"}, nil)
	if err != nil || got != `INSERT INTO "t" ("a", "b") VALUES (?1, ?2)` {
		t.Error(got, err)
	}
	if _, err := cql.InsertStmt("t", []string{"a"}, []string{"a"}); !errors.Is(err, cql.ErrNoReturning) {
		t.Error(err)
	}
	pairs := func(a, b string) string { return a + b }
	for got, want := range map[string]string{
		cql.InsertPrefix("t"):              `INSERT INTO "t"`,
		cql.UpdatePrefix("t"):              `UPDATE "t" SET `,
		cql.DeletePrefix("t"):              `DELETE FROM "t"`,
		pairs(cql.SetFrag("a")):            `"a" = ?`,
		pairs(cql.BumpFrag("a")):           `"a" = "a" + 1`,
		pairs(cql.AddFrag("a")):            `"a" = "a" + ?`,
		pairs(cql.IncWhenFrag("a", "b")):   `"a" = "a" + CASE WHEN "b" = ? THEN 1 ELSE 0 END`,
		pairs(cql.NowFrag("a")):            `"a" = now()`,
		cql.SoftDeleteSet("t", "d"):        `UPDATE "t" SET "d" = now()`,
		cql.RestoreSet("t", "d"):           `UPDATE "t" SET "d" = NULL`,
		cql.ReturningClause([]string{"a"}): ``,
		cql.LockSuffix(1):                  ``,
	} {
		if got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	o, s, m, c := cql.InsertParts()
	if o+s+m+c != ` (, ) VALUES ()` {
		t.Error(o, s, m, c)
	}
	if !cql.LockOmitted(1) || cql.LockOmitted(0) || !strings.Contains(strings.Join(cql.LockNotes(), " "), "no row locks") {
		t.Error("locks")
	}
}

func TestRelations(t *testing.T) {
	const live = cql.Live(`"gone" IS NULL`)
	head := `EXISTS (SELECT 1 FROM "posts" AS "_storm_e" WHERE "_storm_e"."author_id" = "authors"."id"`
	for got, want := range map[string]string{
		cql.ExistsFrag("posts", "author_id", "authors", "id", ""):      head + ")",
		cql.ExistsFrag("posts", "author_id", "authors", "id", live):    head + ` AND "gone" IS NULL)`,
		cql.NotExistsFrag("posts", "author_id", "authors", "id", ""):   "NOT " + head + ")",
		cql.ExistsOpen("posts", "author_id", "authors", "id", ""):      head,
		cql.NotExistsOpen("posts", "author_id", "authors", "id", live): "NOT " + head + ` AND "gone" IS NULL`,
		cql.NotExistsOnOpen("posts", []string{"a", "b"}, "authors", []string{"x", "y"}, ""): `NOT EXISTS (SELECT 1 FROM "posts" AS "_storm_e" WHERE ` +
			`"_storm_e"."a" = "authors"."x" AND "_storm_e"."b" = "authors"."y"`,
		cql.TopN("posts", []string{"id", "title"}, "author_id", live): `SELECT "id", "title" FROM "posts" WHERE "author_id" IN ?1 AND "gone" IS NULL` +
			"\x00order\x00" + ` LIMIT ?2 PER "author_id"`,
		cql.TopN("posts", []string{"id"}, "author_id", ""): `SELECT "id" FROM "posts" WHERE "author_id" IN ?1` + "\x00order\x00" + ` LIMIT ?2 PER "author_id"`,
	} {
		if got != want {
			t.Errorf("got\n%q\nwant\n%q", got, want)
		}
	}
}
