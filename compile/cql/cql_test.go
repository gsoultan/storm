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
	"math"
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

func TestJoinsAndExpressions(t *testing.T) {
	col := func(tbl, c string) schema.Expr { return schema.Expr{Kind: schema.ExprCol, Tbl: tbl, Col: c} }
	lit := func(l schema.Literal) schema.Expr { return schema.Expr{Kind: schema.ExprLit, Lit: l} }
	nf := false
	_ = nf
	j := &schema.Join{
		Tables: []schema.JoinTable{
			{Kind: schema.JoinInner, Table: "authors", Alias: "authors",
				On: schema.Cond{Kind: schema.CondCmp, Op: "=", Left: col("posts", "author_id"), Right: col("authors", "id")}},
			{Kind: schema.JoinLeft, Table: "tags", Alias: "t",
				On: schema.Cond{Kind: schema.CondIsNotNull, Left: col("t", "id")}},
		},
		Select: []schema.JoinCol{
			{Expr: col("posts", "title"), As: "Title"},
			{Expr: schema.Expr{Kind: schema.ExprFunc, Fn: "lower", Args: []schema.Expr{col("authors", "name")}}, As: "AuthorID"},
			{Expr: schema.Expr{Kind: schema.ExprBinary, Arith: schema.ArithMul, Args: []schema.Expr{col("", "views"), lit(schema.Literal{Kind: schema.TypeInt4, I: 2})}}, As: "Double"},
		},
		Where: &schema.Cond{Kind: schema.CondOr, Args: []schema.Cond{
			{Kind: schema.CondNot, Args: []schema.Cond{{Kind: schema.CondIsNull, Left: col("", "title")}}},
			{Kind: schema.CondAnd, Args: []schema.Cond{
				{Kind: schema.CondCmp, Op: ">", Left: col("", "views"), Right: schema.Expr{Kind: schema.ExprParam, Param: 0}},
				{Kind: schema.CondCmp, Op: "=", Left: col("", "ok"), Right: lit(schema.Literal{Kind: schema.TypeBool, B: true})},
				{Kind: schema.CondCmp, Op: "<>", Left: col("", "ok"), Right: lit(schema.Literal{Kind: schema.TypeBool})},
				{Kind: schema.CondCmp, Op: "=", Left: col("", "s"), Right: lit(schema.Literal{Kind: schema.TypeText, S: "it's"})},
				{Kind: schema.CondCmp, Op: "<", Left: col("", "f"), Right: lit(schema.Literal{Kind: schema.TypeFloat8, F: 1.5})},
				{Kind: schema.CondCmp, Op: "<", Left: col("", "at"), Right: lit(schema.Literal{Kind: schema.TypeTimestamptz, S: "2026-01-02T03:04:05+01:00"})},
			}},
		}},
		OrderBy: []schema.JoinOrder{{Expr: col("posts", "views"), Desc: true}, {Expr: col("posts", "id")}},
	}
	live := func(tb, al string) cql.Live { return cql.LiveFor(al, map[string]string{"tags": "gone"}[tb]) }
	sel, err := cql.JoinSelect("posts", j, live)
	want := `SELECT "posts"."title" AS "title", lower("authors"."name") AS "author_id", ("views" * 2) AS "double" ` +
		`FROM "posts" JOIN "authors" ON "posts"."author_id" = "authors"."id" LEFT JOIN "tags" AS "t" ON "t"."id" IS NOT NULL AND "t"."gone" IS NULL`
	if err != nil || sel != want {
		t.Errorf("got\n%s\nwant\n%s\n%v", sel, want, err)
	}
	ctes, s2, count, err := cql.JoinPieces("posts", j, live)
	if err != nil || ctes != nil || s2 != " "+want || !strings.HasPrefix(count, ` SELECT count(*) FROM "posts" JOIN`) {
		t.Errorf("pieces: %q %q %v", s2, count, err)
	}
	if suf, err := cql.JoinSuffix(j); err != nil || suf != ` ORDER BY "posts"."views" DESC, "posts"."id"` {
		t.Errorf("suffix: %q %v", suf, err)
	}
	w, err := cql.JoinDeclaredWhere(j, `"posts"."gone" IS NULL`)
	wantW := `((NOT ("title" IS NULL) OR ("views" > ?1 AND "ok" = TRUE AND "ok" <> FALSE AND "s" = 'it''s' AND "f" < 1.5 AND "at" < '2026-01-02T02:04:05.000000000Z'))) AND "posts"."gone" IS NULL`
	if err != nil || w != wantW {
		t.Errorf("where:\n%s\n%s\n%v", w, wantW, err)
	}
	if w, _ := cql.JoinDeclaredWhere(&schema.Join{}, "x"); w != "x" {
		t.Error(w)
	}
	if w, _ := cql.JoinDeclaredWhere(j, ""); w == "" || strings.HasSuffix(w, "NULL") {
		t.Error(w)
	}
	for name, bad := range map[string]schema.Expr{
		"the function now":         {Kind: schema.ExprFunc, Fn: "now"},
		"the aggregate sum":        {Kind: schema.ExprAgg, Fn: "sum"},
		"the window function rank": {Kind: schema.ExprWindow, Fn: "rank"},
		"a JSON field":             {Kind: schema.ExprField},
		"GROUPING":                 {Kind: schema.ExprGrouping},
		"a * or":                   {Kind: schema.ExprStar},
		"without two operands":     {Kind: schema.ExprBinary},
		"an arithmetic operator":   {Kind: schema.ExprBinary, Arith: "pow", Args: []schema.Expr{col("", "a"), col("", "b")}},
		"a NaN":                    lit(schema.Literal{Kind: schema.TypeFloat8, F: math.NaN()}),
		"the timestamp literal":    lit(schema.Literal{Kind: schema.TypeTimestamptz, S: "x"}),
		"a jsonb literal":          lit(schema.Literal{Kind: "jsonb"}),
	} {
		if _, err := cql.Expr(bad); err == nil || !strings.Contains(err.Error(), name) || !errors.Is(err, err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := cql.Cond(schema.Cond{Kind: 99}); err == nil {
		t.Error("an unknown predicate")
	}
	if _, err := cql.JoinSelect("posts", &schema.Join{CTEs: []schema.CTE{{}}}, nil); !errors.Is(err, cql.ErrJoinCTE) {
		t.Error(err)
	}
	if _, _, _, err := cql.JoinPieces("posts", &schema.Join{CTEs: []schema.CTE{{}}}, nil); !errors.Is(err, cql.ErrJoinCTE) {
		t.Error(err)
	}
	if _, err := cql.JoinSelect("posts", &schema.Join{Tables: []schema.JoinTable{{Alias: "c"}}}, nil); !errors.Is(err, cql.ErrJoinCTE) {
		t.Error(err)
	}
	if _, _, _, err := cql.JoinPieces("posts", &schema.Join{Select: []schema.JoinCol{{Expr: schema.Expr{Kind: schema.ExprAgg}}}}, nil); err == nil {
		t.Error("a bad output")
	}
}

func TestAggregates(t *testing.T) {
	col := func(c string) schema.Expr { return schema.Expr{Kind: schema.ExprCol, Col: c} }
	num := schema.Type{Name: schema.TypeNumeric, Scale: 2}
	n := schema.Expr{Kind: schema.ExprAgg, Fn: "count", Args: []schema.Expr{{Kind: schema.ExprStar}}}
	agg := &schema.Aggregate{
		By: []schema.GroupTerm{{Expr: col("status"), As: "Status"},
			{Expr: schema.Expr{Kind: schema.ExprFunc, Fn: "date_trunc", Args: []schema.Expr{
				{Kind: schema.ExprLit, Lit: schema.Literal{Kind: schema.TypeText, S: "day"}}, col("at")}}, As: "Day"}},
		Terms: []schema.AggregateTerm{
			{Expr: n, As: "N"},
			{Expr: schema.Expr{Kind: schema.ExprAgg, Fn: "sum", Distinct: true, Args: []schema.Expr{col("qty")}, Type: num,
				Filter: &schema.Cond{Kind: schema.CondCmp, Op: ">", Left: col("qty"), Right: schema.Expr{Kind: schema.ExprParam}}}, As: "Qty"},
			{Expr: schema.Expr{Kind: schema.ExprAgg, Fn: "count"}, As: "All"},
			{Expr: schema.Expr{Kind: schema.ExprBinary, Arith: schema.ArithDiv, Type: num, Args: []schema.Expr{
				{Kind: schema.ExprAgg, Fn: "sum", Args: []schema.Expr{col("qty")}}, n}}, As: "Per"},
		},
		Joins: []schema.JoinTable{
			{Kind: schema.JoinInner, Table: "users", Alias: "u", On: schema.Cond{Kind: schema.CondCmp, Op: "=", Left: col("uid"), Right: col("id")}},
			{Kind: schema.JoinLeft, Table: "tags", On: schema.Cond{Kind: schema.CondIsNotNull, Left: col("id")}},
		},
		Having:  &schema.Cond{Kind: schema.CondCmp, Op: ">", Left: n, Right: schema.Expr{Kind: schema.ExprLit, Lit: schema.Literal{Kind: schema.TypeInt4, I: 1}}},
		OrderBy: []schema.AggOrder{{As: "N", Desc: true}, {As: "Status"}},
		Where:   &schema.Cond{Kind: schema.CondIsNull, Left: col("gone")},
	}
	sel, err := cql.AggregateSelect("orders", agg)
	want := `SELECT "status" AS "status", date_trunc('day', "at") AS "day", count(*) AS "n", ` +
		`round(sum(DISTINCT "qty") FILTER (WHERE "qty" > ?1), 2) AS "qty", count(*) AS "all", ` +
		`round((sum("qty") * 1.0) / count(*), 2) AS "per" FROM "orders" JOIN "users" AS "u" ON "uid" = "id" LEFT JOIN "tags" ON "id" IS NOT NULL`
	if err != nil || sel != want {
		t.Errorf("got\n%s\nwant\n%s\n%v", sel, want, err)
	}
	suf, err := cql.AggregateSuffix(agg)
	if wantS := ` GROUP BY "status", date_trunc('day', "at") HAVING count(*) > 1 ORDER BY "n" DESC, "status", "day"`; err != nil || suf != wantS {
		t.Errorf("suffix %q %v", suf, err)
	}
	if w, err := cql.AggregateWhere(agg); err != nil || w != `"gone" IS NULL` {
		t.Errorf("where %q %v", w, err)
	}
	if w, err := cql.AggregateWhere(&schema.Aggregate{}); err != nil || w != "" {
		t.Error(w, err)
	}
	if s, _ := cql.AggregateSuffix(&schema.Aggregate{}); s != "" {
		t.Error(s)
	}
	for name, bad := range map[string]*schema.Aggregate{
		"grouping sets":    {Sets: &schema.GroupingSets{}},
		"JSON array":       {Joins: []schema.JoinTable{{Kind: schema.JoinElements}}},
		"over a window":    {Terms: []schema.AggregateTerm{{Expr: schema.Expr{Kind: schema.ExprAgg, Fn: "sum", Over: &schema.Window{}}}}},
		"FirstOf":          {Terms: []schema.AggregateTerm{{Expr: schema.Expr{Kind: schema.ExprAgg, Fn: "first"}}}},
		"the aggregate xx": {Terms: []schema.AggregateTerm{{Expr: schema.Expr{Kind: schema.ExprAgg, Fn: "xx"}}}},
		"window function":  {Terms: []schema.AggregateTerm{{Expr: schema.Expr{Kind: schema.ExprWindow, Fn: "rank"}}}},
	} {
		if _, err := cql.AggregateSelect("t", bad); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := cql.Expr(n); err == nil || !strings.Contains(err.Error(), "outside an aggregation") {
		t.Error(err)
	}
}

func TestUnions(t *testing.T) {
	col := func(c string) schema.Expr { return schema.Expr{Kind: schema.ExprCol, Col: c} }
	yes, no := true, false
	u := &schema.Union{
		Cols: []schema.UnionCol{{As: "Text"}, {As: "Kind"}},
		Branches: []schema.UnionBranch{
			{Table: "authors", Exprs: []schema.Expr{col("name"), {Kind: schema.ExprLit, Lit: schema.Literal{Kind: schema.TypeText, S: "a"}}}},
			{Table: "posts", Exprs: []schema.Expr{col("title"), {Kind: schema.ExprLit, Lit: schema.Literal{Kind: schema.TypeText, S: "p"}}},
				Where: &schema.Cond{Kind: schema.CondCmp, Op: ">=", Left: col("views"), Right: schema.Expr{Kind: schema.ExprParam}}},
			{Table: "tags", Exprs: []schema.Expr{col("label"), col("kind")},
				Where: &schema.Cond{Kind: schema.CondIsNotNull, Left: col("label")}},
		},
		OrderBy: []schema.UnionOrder{{Col: "Text", Desc: true, NullsFirst: &no}, {Col: "Kind", NullsFirst: &yes}},
		Params:  []schema.Param{{Name: "Min"}},
	}
	live := func(t string) cql.Live {
		if t == "authors" {
			return ""
		}
		return cql.LiveFor("", "gone")
	}
	sel, err := cql.UnionSelect(u, live)
	want := `(SELECT "name" AS "text", 'a' AS "kind" FROM "authors") UNION ALL ` +
		`(SELECT "title" AS "text", 'p' AS "kind" FROM "posts" WHERE ("views" >= ?1) AND "gone" IS NULL) UNION ALL ` +
		`(SELECT "label" AS "text", "kind" AS "kind" FROM "tags" WHERE ("label" IS NOT NULL) AND "gone" IS NULL)`
	if err != nil || sel != want {
		t.Errorf("got\n%s\nwant\n%s\n%v", sel, want, err)
	}
	u.Distinct = true
	sel, _ = cql.UnionSelect(u, nil)
	if !strings.Contains(sel, `FROM "authors") UNION (`) || !strings.Contains(sel, `FROM "tags" WHERE "label" IS NOT NULL)`) {
		t.Error(sel)
	}
	if suf, err := cql.UnionSuffix(u); err != nil || suf != ` ORDER BY "text" DESC NULLS LAST, "kind" NULLS FIRST LIMIT ?2` {
		t.Errorf("%q %v", suf, err)
	}
	u.Branches[0].Exprs[0] = schema.Expr{Kind: schema.ExprWindow, Fn: "rank"}
	if _, err := cql.UnionSelect(u, nil); err == nil {
		t.Error("a window in a union")
	}
}

func TestRecursive(t *testing.T) {
	down := cql.Recursive("nodes", []string{"id", "parent_id"}, "id", "parent_id", "uuid", 0, `"gone" IS NULL`)
	if down != `SELECT "id", "parent_id" FROM "nodes" WHERE "id" IN ?1 AND "gone" IS NULL DESCEND "parent_id" DEPTH ?2` {
		t.Error(down)
	}
	if up := cql.Recursive("nodes", []string{"id"}, "id", "parent_id", "uuid", cql.Ascend, ""); up != `SELECT "id" FROM "nodes" WHERE "id" IN ?1 ASCEND "parent_id" DEPTH ?2` {
		t.Error(up)
	}
}
