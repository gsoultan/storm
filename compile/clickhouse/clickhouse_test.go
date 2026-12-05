// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package clickhouse

import (
	"errors"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/schema"
)

func TestIdentAndQuoteEscapeBackslashes(t *testing.T) {
	if got := Ident(`a"b\c`); got != `"a\"b\\c"` {
		t.Errorf("Ident = %s", got)
	}
	if got := quote(`it's \n`); got != `'it\'s \\n'` {
		t.Errorf("quote = %s", got)
	}
}

func TestFrags(t *testing.T) {
	for _, c := range []struct{ op, a, b string }{
		{"Eq", `"c" = ?`, ""},
		{"In", `"c" IN ?`, ""},
		{"NotIn", `"c" NOT IN ?`, ""},
		{"Like", `"c" LIKE ?`, ""},
		{"ILike", `"c" ILIKE ?`, ""},
		{"EqLower", `lowerUTF8("c") = lowerUTF8(?`, ")"},
		{"TextHasPrefix", `startsWith("c", ?`, ")"},
		{"TextHasSuffix", `endsWith("c", ?`, ")"},
		{"TextContains", `(position("c", ?`, ") > 0)"},
		{"NullOrEmpty", `coalesce("c", '') = ''`, ""},
		{"IsNull", `"c" IS NULL`, ""},
	} {
		a, b, ok := Frag(c.op, `"c"`)
		if !ok || a != c.a || b != c.b {
			t.Errorf("%s: got %q %q %v, want %q %q", c.op, a, b, ok, c.a, c.b)
		}
	}
	if _, _, ok := Frag("Overlaps", `"c"`); ok {
		t.Error("an operator ClickHouse has no form for was lowered")
	}
	for _, op := range []string{"HasAnyKey", "HasAllKeys", "JSONTextLikeAny", "JSONIsEmpty"} {
		a, b, ok := Frag(op, `"c"`)
		if !ok || strings.Contains(a+b, keyHolder) || !strings.Contains(a+b, `"c"`) {
			t.Errorf("%s: %q %q %v", op, a, b, ok)
		}
	}
}

// Containment binds the document once, however often it is read.
func TestContainmentBindsOnce(t *testing.T) {
	for _, op := range []string{"JSONContains", "JSONContainedBy"} {
		a, b, ok := Frag(op, `"doc"`)
		if !ok {
			t.Fatalf("%s not lowered", op)
		}
		if strings.Count(a+b, Placeholder) != 1 {
			t.Errorf("%s binds %d times", op, strings.Count(a+b, Placeholder))
		}
		if !strings.HasPrefix(a, `arrayExists("_storm_j" -> `) || b != "])" {
			t.Errorf("%s: %q … %q", op, a, b)
		}
	}
}

func TestOrderTermPutsNullsWherePostgresDoes(t *testing.T) {
	for dir, want := range map[int]string{
		dirAsc: `"c"`, dirDesc: `"c" DESC NULLS FIRST`,
		dirAscNullsFirst: `"c" ASC NULLS FIRST`, dirDescNullsLast: `"c" DESC NULLS LAST`,
	} {
		if got := OrderTerm(dir, `"c"`); got != want {
			t.Errorf("dir %d: %s, want %s", dir, got, want)
		}
	}
	if RowCmpOp(cmpLt) != " < " || RowCmpOp(cmpGt) != " > " {
		t.Error("row comparison")
	}
}

func TestReadShapes(t *testing.T) {
	if got := SelectPrefix("t", []string{"a", "b"}); got != `SELECT "a", "b" FROM "t"` {
		t.Error(got)
	}
	if CountPrefix("t") != `SELECT count(*) FROM "t"` || ExistsPrefix("t") != `SELECT 1 FROM "t"` ||
		ExistsSuffix() != " LIMIT 1" {
		t.Error("count and exists")
	}
	if DefaultOrderBy(nil, "id") != `"id"` || DefaultOrderBy([]string{"a", "b"}, "") != `"a", "b"` {
		t.Error("default order")
	}
	if LimitOffsetSuffix(true) != " LIMIT ? OFFSET ?" || LimitOffsetSuffix(false) != " LIMIT ?" {
		t.Error("paging")
	}
	if SoftDeleteWhere("d") != `"d" IS NULL` {
		t.Error("soft delete")
	}
}

func TestExistsForms(t *testing.T) {
	live := LiveFor("", "deleted_at")
	got := ExistsFrag("c", "p_id", "p", "id", live)
	want := `EXISTS (SELECT 1 FROM "c" AS "_storm_e" WHERE "_storm_e"."p_id" = "p"."id" AND "_storm_e"."deleted_at" IS NULL)`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if NotExistsFrag("c", "p_id", "p", "id", "") != "NOT "+ExistsFrag("c", "p_id", "p", "id", "") {
		t.Error("not exists")
	}
	if ExistsOpen("c", "p_id", "p", "id", "")+")" != ExistsFrag("c", "p_id", "p", "id", "") {
		t.Error("open")
	}
	if !strings.HasPrefix(NotExistsOpen("c", "p_id", "p", "id", ""), "NOT EXISTS") {
		t.Error("not open")
	}
	on := ExistsOnOpen("c", []string{"a", "b"}, "p", []string{"x", "y"}, "")
	if on != `EXISTS (SELECT 1 FROM "c" AS "_storm_e" WHERE "_storm_e"."a" = "p"."x" AND "_storm_e"."b" = "p"."y"` {
		t.Error(on)
	}
	if !strings.HasPrefix(NotExistsOnOpen("c", []string{"a"}, "p", []string{"x"}, ""), "NOT ") {
		t.Error("not on")
	}
}

func TestWrites(t *testing.T) {
	got, err := InsertStmt("t", []string{"a", "b"}, nil)
	if err != nil || got != `INSERT INTO "t" ("a", "b") VALUES (?1, ?2)` {
		t.Errorf("%s %v", got, err)
	}
	if _, err := InsertStmt("t", []string{"a"}, []string{"a"}); !errors.Is(err, ErrNoReturning) {
		t.Error("RETURNING was accepted")
	}
	if ReturningClause([]string{"a"}) != "" || InsertPrefix("t") != `INSERT INTO "t"` {
		t.Error("returning, prefix")
	}
	if UpdatePrefix("t") != `UPDATE "t" SET ` || DeletePrefix("t") != `DELETE FROM "t"` {
		t.Error("update, delete")
	}
	for _, c := range [][3]string{} {
		_ = c
	}
	a, _ := SetFrag("c")
	if a != `"c" = ?` {
		t.Error(a)
	}
	a, _ = BumpFrag("v")
	if a != `"v" = "v" + 1` {
		t.Error(a)
	}
	a, _ = AddFrag("n")
	if a != `"n" = "n" + ?` {
		t.Error(a)
	}
	a, b := IncWhenFrag("n", "s")
	if a+"1"+b != `"n" = "n" + if("s" = ?1, 1, 0)` {
		t.Error(a + b)
	}
	a, _ = NowFrag("at")
	if a != `"at" = now64(6)` {
		t.Error(a)
	}
	if SoftDeleteSet("t", "d") != `UPDATE "t" SET "d" = now64(6)` || RestoreSet("t", "d") != `UPDATE "t" SET "d" = NULL` {
		t.Error("soft delete sets")
	}
	if TrimOpen("t", []string{"id"}) != ` WHERE "id" IN (SELECT "id" FROM "t"` ||
		TrimOpen("t", []string{"a", "b"}) != ` WHERE ("a", "b") IN (SELECT "a", "b" FROM "t"` {
		t.Error("trim")
	}
	if KeyFrom("t", "id") != `"id" FROM "t"` {
		t.Error("key from")
	}
	o, s, m, c := InsertParts()
	if o+s+m+c != " (, ) VALUES ()" {
		t.Error("parts")
	}
}

func TestEveryLockModeIsOmitted(t *testing.T) {
	if LockOmitted(0) {
		t.Error("the unlocked read was omitted")
	}
	for m := 1; m < NumLockModes; m++ {
		if !LockOmitted(m) || LockSuffix(m) != "" {
			t.Errorf("mode %d has a form", m)
		}
	}
	if len(LockNotes()) == 0 {
		t.Error("no notes")
	}
}

func col(name string) schema.Expr { return schema.Expr{Kind: schema.ExprCol, Col: name} }

func TestExpressions(t *testing.T) {
	num := schema.Type{Name: schema.TypeNumeric, Scale: 2}
	for _, c := range []struct {
		e    schema.Expr
		want string
	}{
		{schema.Expr{Kind: schema.ExprFunc, Fn: "lower", Args: []schema.Expr{col("n")}}, `lowerUTF8("n")`},
		{schema.Expr{Kind: schema.ExprFunc, Fn: "nullif", Args: []schema.Expr{col("n"), {Kind: schema.ExprLit,
			Lit: schema.Literal{Kind: schema.TypeInt4, I: 0}}}}, `nullIf("n", 0)`},
		{schema.Expr{Kind: schema.ExprBinary, Arith: schema.ArithDiv, Type: num, Args: []schema.Expr{col("a"), col("b")}},
			`toDecimal128(round(toDecimal256("a", 8) / nullIf("b", 0), 2), 2)`},
		{schema.Expr{Kind: schema.ExprBinary, Arith: schema.ArithAdd, Args: []schema.Expr{col("a"), col("b")}}, `("a" + "b")`},
		{schema.Expr{Kind: schema.ExprAgg, Fn: "avg", Type: num, Args: []schema.Expr{col("p")}},
			`toDecimal128(round(avg("p"), 2), 2)`},
		{schema.Expr{Kind: schema.ExprAgg, Fn: "count", Type: schema.Type{Name: schema.TypeInt8},
			Distinct: true, Args: []schema.Expr{col("p")}}, `count(DISTINCT "p")`},
		{schema.Expr{Kind: schema.ExprGrouping, Args: []schema.Expr{col("g")}}, `grouping("g")`},
		{schema.Expr{Kind: schema.ExprWindow, Fn: "lag", Args: []schema.Expr{col("x")},
			Over: &schema.Window{OrderBy: []schema.OrderTerm{{Expr: col("t"), Desc: true}}}},
			`lagInFrame(toNullable("x")) OVER (ORDER BY "t" DESC NULLS FIRST ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)`},
		{schema.Expr{Kind: schema.ExprWindow, Fn: "first_value", Args: []schema.Expr{col("x")},
			Over: &schema.Window{PartitionBy: []schema.Expr{col("g")}}},
			`first_value_respect_nulls(toNullable("x")) OVER (PARTITION BY "g")`},
		{schema.Expr{Kind: schema.ExprWindow, Fn: "row_number", Over: &schema.Window{}}, `row_number() OVER ()`},
		{schema.Expr{Kind: schema.ExprAgg, Fn: string(schema.AggFirst), Args: []schema.Expr{col("x")},
			Within: []schema.OrderTerm{{Expr: col("t"), Desc: true}}}, `argMax(toNullable("x"), ("t",))`},
		{schema.Expr{Kind: schema.ExprParam, Param: 2}, `?3`},
		{schema.Expr{Kind: schema.ExprStar}, `*`},
		{schema.Expr{Kind: schema.ExprField, Tbl: "e", Col: "k"}, JSONField(`"e"`, "k")},
	} {
		got, err := Expr(c.e)
		if err != nil || got != c.want {
			t.Errorf("got  %s (%v)\nwant %s", got, err, c.want)
		}
	}
	_, err := Expr(schema.Expr{Kind: schema.ExprAgg, Fn: string(schema.AggFirst), Args: []schema.Expr{col("x")},
		Within: []schema.OrderTerm{{Expr: col("a")}, {Expr: col("b"), Desc: true}}})
	if !errors.Is(err, ErrNoFirstOf) {
		t.Errorf("mixed directions: %v", err)
	}
}

func TestDateTrunc(t *testing.T) {
	unit := func(u string) schema.Expr {
		return schema.Expr{Kind: schema.ExprFunc, Fn: "date_trunc", Args: []schema.Expr{
			{Kind: schema.ExprLit, Lit: schema.Literal{Kind: schema.TypeText, S: u}}, col("at")}}
	}
	got, err := Expr(unit("week"))
	if err != nil || got != `toDateTime64(date_trunc('week', "at"), 6, 'UTC')` {
		t.Errorf("%s %v", got, err)
	}
	if _, err := Expr(unit("century")); err == nil {
		t.Error("century was lowered")
	}
}

func TestLiterals(t *testing.T) {
	for _, c := range []struct {
		l    schema.Literal
		want string
	}{
		{schema.Literal{Kind: schema.TypeText, S: "a'b"}, `'a\'b'`},
		{schema.Literal{Kind: schema.TypeInt8, I: -3}, `-3`},
		{schema.Literal{Kind: schema.TypeFloat8, F: 2}, `2e+00`},
		{schema.Literal{Kind: schema.TypeNumeric, S: "1.50"}, `toDecimal128('1.50', 2)`},
		{schema.Literal{Kind: schema.TypeNumeric, S: "7"}, `toDecimal128('7', 0)`},
		{schema.Literal{Kind: schema.TypeTimestamptz, S: "2026-01-02T03:04:05.5Z"},
			`toDateTime64('2026-01-02 03:04:05.5', 6, 'UTC')`},
		{schema.Literal{Kind: schema.TypeBool, B: true}, `true`},
		{schema.Literal{Kind: schema.TypeBool}, `false`},
	} {
		got, err := Expr(schema.Expr{Kind: schema.ExprLit, Lit: c.l})
		if err != nil || got != c.want {
			t.Errorf("got %s (%v), want %s", got, err, c.want)
		}
	}
	for _, l := range []schema.Literal{
		{Kind: schema.TypeNumeric, S: "1;DROP"},
		{Kind: schema.TypeTimestamptz, S: "yesterday"},
		{Kind: schema.TypeUUID},
	} {
		if _, err := Expr(schema.Expr{Kind: schema.ExprLit, Lit: l}); err == nil {
			t.Errorf("%v was written", l)
		}
	}
}

func TestConditions(t *testing.T) {
	c := schema.Cond{Kind: schema.CondOr, Args: []schema.Cond{
		{Kind: schema.CondCmp, Left: col("a"), Op: ">", Right: schema.Expr{Kind: schema.ExprParam}},
		{Kind: schema.CondNot, Args: []schema.Cond{{Kind: schema.CondIsNull, Left: col("b")}}},
		{Kind: schema.CondIsNotNull, Left: col("c")},
	}}
	got, err := Cond(c)
	if err != nil || got != `("a" > ?1 OR NOT ("b" IS NULL) OR "c" IS NOT NULL)` {
		t.Errorf("%s %v", got, err)
	}
}

func TestGroupingSets(t *testing.T) {
	by := []schema.GroupTerm{{Expr: col("a"), As: "A"}, {Expr: col("b"), As: "B"}}
	for kind, want := range map[schema.GroupingSetsKind]string{
		schema.SetsRollup: ` GROUP BY ROLLUP("a", "b")`,
		schema.SetsCube:   ` GROUP BY CUBE("a", "b")`,
	} {
		got, err := GroupBy(&schema.Aggregate{By: by, Sets: &schema.GroupingSets{Kind: kind}})
		if err != nil || got != want {
			t.Errorf("%s %v", got, err)
		}
	}
	got, _ := GroupBy(&schema.Aggregate{By: by, Sets: &schema.GroupingSets{Sets: [][]int{{0}, {0, 1}}}})
	if got != ` GROUP BY GROUPING SETS (("a"), ("a", "b"))` {
		t.Error(got)
	}
	suf, err := AggregateSuffix(&schema.Aggregate{By: by, Sets: &schema.GroupingSets{Kind: schema.SetsRollup},
		OrderBy: []schema.AggOrder{{As: "B", Desc: true}}})
	if err != nil || suf != ` GROUP BY ROLLUP("a", "b") ORDER BY "b" DESC NULLS FIRST, "a" NULLS FIRST` {
		t.Errorf("%s %v", suf, err)
	}
	suf, _ = AggregateSuffix(&schema.Aggregate{By: by[:1]})
	if suf != ` GROUP BY "a" ORDER BY "a"` {
		t.Error(suf)
	}
}

func TestRecursiveUsesAnArrayPath(t *testing.T) {
	got := Recursive("n", []string{"id", "parent"}, "id", "parent", Descend, LiveFor("", "deleted_at"))
	for _, want := range []string{
		`WITH RECURSIVE "_storm_r" AS (SELECT "id", "parent", toInt64(1) AS "_storm_d", ["id"] AS "_storm_path"`,
		`WHERE "id" IN ?1 AND "deleted_at" IS NULL`,
		`"_storm_rc"."parent" = "_storm_r"."id"`,
		`"_storm_r"."_storm_d" < ?2 AND "_storm_rc"."deleted_at" IS NULL`,
		`NOT has("_storm_r"."_storm_path", "_storm_rc"."id")`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in\n%s", want, got)
		}
	}
	up := Recursive("n", []string{"id"}, "id", "parent", Ascend, "")
	if !strings.Contains(up, `"_storm_r"."parent" = "_storm_rc"."id"`) {
		t.Error(up)
	}
}

func TestUnionIsOrderedFromOutside(t *testing.T) {
	u := &schema.Union{Cols: []schema.UnionCol{{As: "Name"}}, Branches: []schema.UnionBranch{
		{Table: "a", Exprs: []schema.Expr{col("n")}}, {Table: "b", Exprs: []schema.Expr{col("n")}}},
		OrderBy: []schema.UnionOrder{{Col: "Name", Desc: true}}, Distinct: true}
	sel, err := UnionSelect(u, func(string) Live { return "" })
	if err != nil {
		t.Fatal(err)
	}
	got := sel + UnionSuffix(u)
	want := `SELECT * FROM (SELECT "n" AS "name" FROM "a" UNION DISTINCT SELECT "n" AS "name" FROM "b") AS "_storm_u" ORDER BY "name" DESC NULLS FIRST LIMIT ?1`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestTopNWindow(t *testing.T) {
	got := TopNWindow("c", []string{"id", "p"}, "p", "")
	want := `SELECT "id", "p" FROM (SELECT "id", "p", row_number() OVER (PARTITION BY "p` + "\"\x00order\x00" +
		`) AS "_storm_rn" FROM "c" WHERE "p" IN ?1) AS "_storm_t" WHERE "_storm_rn" <= ?2`
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestColumnTypes(t *testing.T) {
	for typ, want := range map[schema.Type]string{
		{Name: schema.TypeBool}:                             "Bool",
		{Name: schema.TypeInt2}:                             "Int16",
		{Name: schema.TypeInt4}:                             "Int32",
		{Name: schema.TypeInt8}:                             "Int64",
		{Name: schema.TypeFloat4}:                           "Float32",
		{Name: schema.TypeFloat8}:                           "Float64",
		{Name: schema.TypeNumeric}:                          "Decimal(38, 10)",
		{Name: schema.TypeNumeric, Precision: 10, Scale: 2}: "Decimal(10, 2)",
		{Name: schema.TypeUUID}:                             "UUID",
		{Name: schema.TypeTimestamptz}:                      "DateTime64(6, 'UTC')",
		{Name: schema.TypeDate}:                             "Date32",
		{Name: schema.TypeJSONB}:                            "String",
		{Name: "mood", Enum: true}:                          "String",
	} {
		if got := ColumnType(&schema.Column{Type: typ}); got != want {
			t.Errorf("%v: %s, want %s", typ, got, want)
		}
	}
}

func eq(l, r schema.Expr) schema.Cond {
	return schema.Cond{Kind: schema.CondCmp, Left: l, Op: "=", Right: r}
}

func qcol(t, c string) schema.Expr { return schema.Expr{Kind: schema.ExprCol, Tbl: t, Col: c} }

func TestJoins(t *testing.T) {
	j := &schema.Join{
		CTEs:    []schema.CTE{{Alias: "tot", Table: "o", Aggregate: "Totals"}},
		Tables:  []schema.JoinTable{{Kind: schema.JoinLeft, Table: "o", Alias: "x", On: eq(qcol("x", "c"), qcol("c", "id"))}, {Alias: "tot", On: eq(qcol("tot", "c"), qcol("c", "id"))}},
		Select:  []schema.JoinCol{{Expr: qcol("c", "name"), As: "Name"}, {Expr: qcol("x", "n"), As: "OrderN"}},
		Where:   &schema.Cond{Kind: schema.CondIsNotNull, Left: qcol("c", "name")},
		OrderBy: []schema.JoinOrder{{Expr: qcol("c", "name"), Desc: true}},
	}
	aggFor := func(schema.CTE) (string, string) { return "SELECT 1", " GROUP BY 1" }
	live := func(table, alias string) Live { return LiveFor(alias, "deleted_at") }
	got, err := JoinSelect("c", j, aggFor, live)
	want := `WITH "tot" AS (SELECT 1 GROUP BY 1) SELECT "c"."name" AS "name", "x"."n" AS "order_n" FROM "c" ` +
		`LEFT JOIN "o" AS "x" ON "x"."c" = "c"."id" AND "x"."deleted_at" IS NULL JOIN "tot" ON "tot"."c" = "c"."id"`
	if err != nil || got != want {
		t.Errorf("got  %s (%v)\nwant %s", got, err, want)
	}
	ctes, sel, count, err := JoinPieces("c", j, aggFor, live)
	if err != nil || len(ctes) != 1 || !strings.HasPrefix(sel, " SELECT ") || !strings.HasPrefix(count, " SELECT count(*) FROM") {
		t.Errorf("%v %q %q %v", ctes, sel, count, err)
	}
	if suf, _ := JoinSuffix(j); suf != ` ORDER BY "c"."name" DESC` {
		t.Error(suf)
	}
	w, err := JoinDeclaredWhere(j, LiveFor("c", "deleted_at"))
	if err != nil || w != `("c"."name" IS NOT NULL) AND "c"."deleted_at" IS NULL` {
		t.Error(w, err)
	}
	if w, _ := JoinDeclaredWhere(&schema.Join{}, ""); w != "" {
		t.Error(w)
	}
}

func TestAggregateSelectWithElements(t *testing.T) {
	of := col("doc")
	agg := &schema.Aggregate{
		By:    []schema.GroupTerm{{Expr: schema.Expr{Kind: schema.ExprField, Tbl: "el", Col: "kind"}, As: "Kind"}},
		Terms: []schema.AggregateTerm{{Expr: schema.Expr{Kind: schema.ExprAgg, Fn: "count", Args: []schema.Expr{{Kind: schema.ExprStar}}}, As: "N"}},
		Joins: []schema.JoinTable{{Kind: schema.JoinElements, Alias: "el", Of: &of},
			{Kind: schema.JoinLeft, Table: "u", Alias: "uu", On: eq(qcol("uu", "id"), col("u_id"))},
			{Kind: schema.JoinInner, Table: "v", On: eq(qcol("v", "id"), col("v_id"))}},
		Where: &schema.Cond{Kind: schema.CondIsNull, Left: col("deleted_at")},
	}
	got, err := AggregateSelect("t", agg)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		` AS "kind", count(*) AS "n" FROM "t"`,
		` ARRAY JOIN JSONExtractArrayRaw(coalesce("doc", '')) AS "el"`,
		` LEFT JOIN "u" AS "uu" ON "uu"."id" = "u_id"`,
		` JOIN "v" ON "v"."id" = "v_id"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	if w, _ := AggregateWhere(agg); w != `"deleted_at" IS NULL` {
		t.Error(w)
	}
	if w, _ := AggregateWhere(&schema.Aggregate{}); w != "" {
		t.Error(w)
	}
	if ColumnCase("OrderID") != "order_id" || ColumnCase("HTTPCode") != "http_code" {
		t.Error(ColumnCase("OrderID"), ColumnCase("HTTPCode"))
	}
}

func TestLive(t *testing.T) {
	l := LiveFor("", "d")
	if l.And("") != `"d" IS NULL` || l.And("x") != `(x) AND "d" IS NULL` || Live("").And("x") != "x" {
		t.Error("And")
	}
	if l.Clause() != ` WHERE "d" IS NULL` || Live("").Clause() != "" || !Live("").Empty() || LiveFor("a", "") != "" {
		t.Error("Clause")
	}
	if liveCol(Live("nothing")) != "" {
		t.Error("liveCol")
	}
}

func TestWindowFrames(t *testing.T) {
	for _, b := range []schema.FrameBound{
		{Kind: schema.UnboundedPreceding}, {Kind: schema.Preceding, N: 2}, {Kind: schema.CurrentRow},
		{Kind: schema.Following, N: 1}, {Kind: schema.UnboundedFollowing},
	} {
		got, err := Expr(schema.Expr{Kind: schema.ExprWindow, Fn: "rank", Over: &schema.Window{
			OrderBy: []schema.OrderTerm{{Expr: col("a"), NullsFirst: new(bool)}},
			Frame:   &schema.Frame{Kind: schema.FrameRange, Start: b, End: b}}})
		if err != nil || !strings.Contains(got, "RANGE BETWEEN") || !strings.Contains(got, "NULLS LAST") {
			t.Errorf("%s %v", got, err)
		}
	}
	yes := true
	got, _ := Expr(schema.Expr{Kind: schema.ExprAgg, Fn: "sum", Args: []schema.Expr{col("a")},
		Filter: &schema.Cond{Kind: schema.CondIsNotNull, Left: col("a")},
		Over:   &schema.Window{OrderBy: []schema.OrderTerm{{Expr: col("a"), NullsFirst: &yes}}}})
	if got != `sum("a") FILTER (WHERE "a" IS NOT NULL) OVER (ORDER BY "a" NULLS FIRST)` {
		t.Error(got)
	}
	if _, err := Expr(schema.Expr{Kind: schema.ExprBinary, Arith: "mod", Args: []schema.Expr{col("a"), col("b")}}); err == nil {
		t.Error("an unknown operator was written")
	}
	if _, err := Expr(schema.Expr{Kind: schema.ExprFunc, Fn: "date_trunc", Args: []schema.Expr{col("a"), col("b")}}); err == nil {
		t.Error("a column unit was written")
	}
	sub, _ := Expr(schema.Expr{Kind: schema.ExprBinary, Arith: schema.ArithSub, Args: []schema.Expr{col("a"), col("b")}})
	mul, _ := Expr(schema.Expr{Kind: schema.ExprBinary, Arith: schema.ArithMul, Args: []schema.Expr{col("a"), col("b")}})
	if sub != `("a" - "b")` || mul != `("a" * "b")` {
		t.Error(sub, mul)
	}
}
