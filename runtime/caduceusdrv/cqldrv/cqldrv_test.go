// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/caduceus/cassandra"
	"github.com/gsoultan/storm/v2/runtime"
)

func users() *table {
	t, err := newTable("users", 0, map[string]any{
		"cols": []any{
			map[string]any{"name": "id", "kind": "uuid", "notnull": true},
			map[string]any{"name": "email", "kind": "text", "notnull": true},
			map[string]any{"name": "score", "kind": "bigint", "notnull": true, "default": "0"},
			map[string]any{"name": "meta", "kind": "text"},
			map[string]any{"name": "at", "kind": "text", "default": "now()"},
		},
		"pk": []any{"id"},
	})
	if err != nil {
		panic(err)
	}
	return t
}

func mustParse(t *testing.T, q string, tb *table) *stmt {
	t.Helper()
	st, err := parse(q)
	if err != nil {
		t.Fatal(err)
	}
	st = st.clone()
	for _, n := range st.nodes() {
		if err := bindCols(n, tb); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func TestParseTheStatementsCompileCQLWrites(t *testing.T) {
	tb := users()
	for _, q := range []string{
		`SELECT "id", "email" FROM "users" WHERE ("email" = ?1 OR NOT ("score" > ?2)) AND "meta" IS NOT NULL ORDER BY "score" DESC, "id" ASC NULLS FIRST LIMIT ?3 OFFSET ?4`,
		`SELECT count(*) FROM "users" WHERE lower("email") = lower(?1)`,
		`SELECT 1 FROM "users" WHERE "id" IN ?1 LIMIT 1`,
		`INSERT INTO "users" ("id", "email") VALUES (?1, ?2), (?3, ?4)`,
		`UPDATE "users" SET "score" = "score" + CASE WHEN "email" = ?1 THEN 1 ELSE 0 END, "at" = now() WHERE "id" = ?2`,
		`DELETE FROM "users" WHERE starts_with("email", ?1) AND json_is_empty("meta")`,
		`SELECT "id" FROM "users" WHERE ("score", "id") > (?1, ?2) ORDER BY "score" DESC NULLS LAST`,
	} {
		mustParse(t, q, tb)
	}
	for _, bad := range []string{
		`SELECT FROM "users"`, `SELECT "a" FROM "users" WHERE`, `INSERT INTO "users" ("a") VALUES (?1, ?2)`,
		`DROP TABLE "users"`, `SELECT "a" FROM "users" WHERE "a" = ?`, `SELECT "a" FROM "users" WHERE 'x`,
		`SELECT "a" FROM "users" WHERE "a" NOT = 1`, `UPDATE "users" SET "a" = CASE END`,
		`SELECT "a" FROM "users" WHERE "a" = 1 extra`, `SELECT "a" FROM "users" ORDER BY "a" NULLS MAYBE`,
		`SELECT "a" FROM "users" WHERE bare bare`, `SELECT "a" FROM "users" WHERE ?0 = 1`,
		`SELECT "a" FROM "users" WHERE "a" BETWEEN 1 OR 2`, `SELECT "a" FROM "users" WHERE "a" BETWEEN OR`,
		`SELECT "a" FROM "users" WHERE "a" BETWEEN 1 AND OR`,
		`SELECT "a" FROM "users" WHERE EXISTS (SELECT 2 FROM "t")`, `SELECT "a" FROM "users" WHERE EXISTS (SELECT 1 "t")`,
		`SELECT "a" FROM "users" WHERE EXISTS (SELECT 1 FROM 't')`, `SELECT "a" FROM "users" WHERE EXISTS (SELECT 1 FROM "t" AS)`,
		`SELECT "a" FROM "users" WHERE EXISTS (SELECT 1 FROM "t" WHERE)`, `SELECT "a" FROM "users" WHERE EXISTS (SELECT 1 FROM "t"`,
		`SELECT "a" FROM "users" LIMIT ?1 PER`, `SELECT "a" FROM "users" WHERE EXISTS SELECT`,
	} {
		if _, err := parse(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := parseExpr("1 +"); err == nil {
		t.Error("a broken default")
	}
	if err := bindCols(mustParse(t, `SELECT "id" FROM "users"`, tb).where, tb); err != nil {
		t.Error(err)
	}
	st, _ := parse(`SELECT "nope" FROM "users" WHERE "nope" = 1`)
	if err := bindCols(st.where, tb); err == nil {
		t.Error("an unknown column was bound")
	}
}

func run(t *testing.T, expr string, row, args []any) any {
	t.Helper()
	st := mustParse(t, `SELECT "id" FROM "users" WHERE `+expr, users())
	v, err := eval(st.where, mkEnv(row, args, "NOW"))
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	return v
}

func TestEvaluation(t *testing.T) {
	row := []any{[]byte{1}, "Ada@x.org", int64(7), `{"a":{"b":[1,2]},"t":"x"}`, nil}
	for expr, want := range map[string]any{
		`"score" = 7`: int64(1), `"score" <> 7.0`: int64(0), `"score" > '6'`: int64(1),
		`"at" = 1`: nil, `"at" IS NULL`: int64(1), `"score" IS NOT NULL`: int64(1),
		`"at" = 1 OR "score" = 7`: int64(1), `"at" = 1 AND "score" = 8`: int64(0), `"at" = 1 AND "score" = 7`: nil,
		`"at" = 1 OR "score" = 8`: nil, `NOT ("at" = 1)`: nil, `NOT ("score" = 1)`: int64(1),
		`"email" LIKE 'Ada%'`: int64(1), `"email" LIKE 'ada%'`: int64(0), `"email" ILIKE 'ada%'`: int64(1),
		`"email" LIKE '_da@x\.org'`: int64(1), `"email" NOT LIKE '%z%'`: int64(1), `"email" LIKE "at"`: nil,
		`lower("email") = lower('ADA@X.ORG')`: int64(1), `lower("at") IS NULL`: int64(1),
		`starts_with("email", 'Ada')`: int64(1), `ends_with("email", '.org')`: int64(1),
		`has_substring("email", '@x')`: int64(1), `starts_with("at", 'x')`: nil,
		`coalesce("at", '') = ''`: int64(1), `coalesce("email", '') = ''`: int64(0),
		`"score" + 1 = 8`: int64(1), `"score" * 2 - 4 / 2 = 12`: int64(1), `-"score" = -7`: int64(1),
		`"score" / 2.0 = 3.5`: int64(1), `"email" || '!' = 'Ada@x.org!'`: int64(1), `"at" + 1 IS NULL`: int64(1),
		`CASE WHEN "score" = 7 THEN 1 ELSE 0 END = 1`: int64(1), `CASE WHEN "score" = 8 THEN 1 END IS NULL`: int64(1),
		`CASE WHEN "score" = 8 THEN 1 ELSE 2 END = 2`: int64(1),
		`("score", "email") > (7, 'A')`:               int64(1), `("score", "email") < (7, 'A')`: int64(0),
		`("score", "email") = (7, 'Ada@x.org')`: int64(1), `("at", "email") > (1, 'A')`: nil,
		`json_contains("meta", '{"a":{"b":[2]}}')`: int64(1), `json_contains("meta", '{"a":{"b":[3]}}')`: int64(0),
		`json_contained_by("meta", '{"a":{"b":[1,2,3]},"t":"x","u":1}')`: int64(1),
		`json_has_any_key("meta", ?1)`:                                   int64(1), `json_has_all_keys("meta", ?1)`: int64(0),
		`json_is_empty("meta")`: int64(0), `json_is_empty("at")`: int64(1), `json_is_empty('[]')`: int64(1),
		`json_is_empty('{}')`: int64(1), `json_is_empty('null')`: int64(1), `json_is_empty('3')`: int64(0),
		`like_any(coalesce("meta", ''), ?2)`: int64(1), `like_any('', ?2)`: int64(0),
		`json_contains('[1,2]', '2')`: int64(1), `json_contains('[1,[2]]', '[[2]]')`: int64(1),
		`json_contains('{"a":1}', '[1]')`: int64(0), `json_contains('"s"', '"s"')`: int64(1),
		`json_contains('true', 'false')`: int64(0), `json_contains('null', 'null')`: int64(1),
		`json_contains('1', '{"a":1}')`: int64(0), `json_has_any_key('[1]', ?1)`: int64(0),
		`json_contains("at", '1')`: nil, `json_has_any_key("at", ?1)`: nil,
		`"score" IN ?3`: int64(1), `"score" NOT IN ?3`: int64(0), `"score" IN ?4`: nil, `"score" NOT IN ?4`: nil,
		`"at" IN ?3`: nil, `"score" IN ?5`: int64(1), `"score" IN ?6`: nil,
		`"id" = ?7`: int64(1), `"id" < 'a'`: int64(1), `TRUE`: int64(1), `FALSE OR NULL`: nil,
		`'abc' < 'abd'`: int64(1), `0.5 < 1`: int64(1), `'1.5' > 1`: int64(1), `'x' > 1`: int64(1),
		`1 <= 1 AND 2 >= 1 AND 1 < 2`: int64(1),
		`length("email") = 9`:         int64(1), `char_length('héllo') = 5`: int64(1), `length("id") = 1`: int64(1),
		`upper("email") = 'ADA@X.ORG'`: int64(1), `trim(' x ') = 'x'`: int64(1), `abs(-"score") = 7`: int64(1),
		`abs(-1.5) = 1.5`: int64(1), `abs("at") IS NULL`: int64(1), `upper("at") IS NULL`: int64(1),
		`length("at") IS NULL`: int64(1), `score BETWEEN 1 AND 7`: int64(1), `Score NOT BETWEEN 8 AND 9`: int64(1),
		`"score" BETWEEN 8 AND 9`: int64(0), `abs(score) = 7`: int64(1),
	} {
		got := run(t, expr, row, []any{[]any{"t", "zz"}, []any{"%a%", nil}, []any{int64(1), int64(7)},
			[]any{int64(1), nil}, int64(7), nil, []byte{1}})
		if got != want {
			t.Errorf("%s = %v, want %v", expr, got, want)
		}
	}
	for _, bad := range []string{`"email" + 1 = 1`, `abs("email") = 1`, `"score" / 0 = 1`, `"score" / 0.0 = 1`, `nope('x')`,
		`json_contains("email", '1')`, `"score" = ?9`} {
		st := mustParse(t, `SELECT "id" FROM "users" WHERE `+bad, users())
		if _, err := eval(st.where, mkEnv(row, nil, "")); err == nil {
			t.Errorf("%s evaluated", bad)
		}
	}
	n := &node{op: opCall, text: "UUID"}
	if v, _ := eval(n, mkEnv(nil, nil, "")); len(v.([]byte)) != 16 {
		t.Error("uuid()", v)
	}
	if v, _ := eval(&node{op: opCall, text: "NOW"}, mkEnv(nil, nil, "T")); v != "T" {
		t.Error("now()", v)
	}
	if _, err := eval(&node{op: 99}, mkEnv(nil, nil, "")); !errors.Is(err, errEval) {
		t.Error(err)
	}
	if _, err := eval(&node{op: opIdent, col: 9}, mkEnv(row, nil, "")); err == nil {
		t.Error("a column past the row")
	}
}

func TestOrderAndWindow(t *testing.T) {
	tb := users()
	st := mustParse(t, `SELECT "id" FROM "users" ORDER BY "score" DESC, "at" NULLS FIRST LIMIT ?1 OFFSET ?2`, tb)
	rows := [][]any{
		{[]byte{1}, "a", int64(1), nil, "b"},
		{[]byte{2}, "b", nil, nil, "a"},
		{[]byte{3}, "c", int64(1), nil, nil},
		{[]byte{4}, "d", int64(5), nil, "a"},
	}
	if err := order(st, rows, nil, ""); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for _, r := range rows {
		got = append(got, r[0].([]byte)[0])
	}
	if string(got) != "\x02\x04\x03\x01" {
		t.Errorf("%v", got)
	}
	lo, hi, err := window(st, 4, []any{int64(2), int64(1)})
	if err != nil || lo != 1 || hi != 3 {
		t.Error(lo, hi, err)
	}
	if lo, hi, _ := window(st, 4, []any{int64(9), int64(9)}); lo != 4 || hi != 4 {
		t.Error(lo, hi)
	}
}

func TestPlan(t *testing.T) {
	tb := users()
	id := make([]byte, 16)
	st := mustParse(t, `SELECT "id" FROM "users" WHERE "id" IN ?1 AND "email" = ?2 AND "score" > 1`, tb)
	keys, keyed, eq := plan(tb, st.where, []any{[]any{id, id, nil}, "a"})
	if !keyed || len(keys) != 1 || eq[1] != "a" {
		t.Error(keys, keyed, eq)
	}
	st = mustParse(t, `SELECT "id" FROM "users" WHERE ?1 = "id"`, tb)
	if _, keyed, _ := plan(tb, st.where, []any{id}); !keyed {
		t.Error("a reversed equality is a key")
	}
	st = mustParse(t, `SELECT "id" FROM "users" WHERE "email" = ?1 OR "id" = ?2`, tb)
	if _, keyed, eq := plan(tb, st.where, []any{"a", id}); keyed || len(eq) != 0 {
		t.Error("an OR pins nothing")
	}
	st = mustParse(t, `SELECT "id" FROM "users" WHERE "id" = "email"`, tb)
	if _, keyed, _ := plan(tb, st.where, nil); keyed {
		t.Error("a column is not a constant")
	}
}

func TestValues(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
	s, i32, i64, f, b, u, j := "s", int32(3), int64(4), 1.5, true, [16]byte{9}, runtime.JSON(`{}`)
	var nilStr *string
	for _, c := range []struct{ in, want any }{
		{nil, nil}, {true, int64(1)}, {int(2), int64(2)}, {int8(2), int64(2)}, {int16(2), int64(2)},
		{int32(2), int64(2)}, {uint8(2), int64(2)}, {uint16(2), int64(2)}, {uint32(2), int64(2)},
		{float32(0.5), 0.5}, {when, "2026-01-02T03:04:05.000006000Z"}, {&s, "s"}, {&i32, int64(3)},
		{&i64, int64(4)}, {&f, 1.5}, {&b, int64(1)}, {nilStr, nil}, {j, "{}"}, {&j, "{}"}, {runtime.JSON(nil), nil},
	} {
		if got := lite(c.in); got != c.want {
			t.Errorf("lite(%#v) = %#v, want %#v", c.in, got, c.want)
		}
	}
	if got := lite(u); string(got.([]byte)) != string(u[:]) {
		t.Error(got)
	}
	if got := lite(&[]string{"a"}).([]any); len(got) != 1 || got[0] != "a" {
		t.Error(got)
	}
	if got := lite([][16]byte{u}).([]any); len(got) != 1 {
		t.Error(got)
	}
	for _, c := range []struct {
		kind string
		in   any
		want any
	}{
		{"boolean", int64(1), true}, {"smallint", int64(3), int16(3)}, {"int", 3.0, int32(3)},
		{"bigint", "7", int64(7)}, {"double", int64(2), 2.0}, {"text", int64(5), "5"}, {"text", nil, nil},
	} {
		if got, err := toStore(c.kind, c.in); err != nil || got != c.want {
			t.Errorf("toStore(%s, %v) = %#v, %v", c.kind, c.in, got, err)
		}
	}
	if got, err := toStore("uuid", u[:]); err != nil || got != cassandra.UUID(u) {
		t.Error(got, err)
	}
	if got, err := toStore("blob", "ab"); err != nil || string(got.([]byte)) != "ab" {
		t.Error(got, err)
	}
	for _, bad := range []struct {
		kind string
		in   any
	}{{"uuid", []byte{1}}, {"smallint", int64(1 << 20)}, {"int", int64(1 << 40)}, {"bigint", 1.5},
		{"double", "x"}, {"blob", int64(1)}, {"nope", "x"}} {
		if _, err := toStore(bad.kind, bad.in); err == nil {
			t.Errorf("stored %v as %s", bad.in, bad.kind)
		}
	}
	for _, c := range []struct{ in, want any }{
		{cassandra.UUID{1}, nil}, {true, int64(1)}, {int8(1), int64(1)}, {int16(1), int64(1)},
		{int32(1), int64(1)}, {float32(1), 1.0}, {"x", "x"}, {nil, nil},
	} {
		got, err := toLite(c.in)
		if err != nil || c.want != nil && got != c.want {
			t.Errorf("toLite(%#v) = %#v, %v", c.in, got, err)
		}
	}
	if _, err := toLite(struct{}{}); err == nil {
		t.Error("an unknown type")
	}
}

func TestCatalogueSpec(t *testing.T) {
	parent := users()
	child, err := newTable("posts", 1, map[string]any{
		"cols": []any{
			map[string]any{"name": "id", "kind": "uuid", "notnull": true},
			map[string]any{"name": "author", "kind": "uuid"},
			map[string]any{"name": "slug", "kind": "text"},
			map[string]any{"name": "gone", "kind": "text"},
		},
		"pk": []any{"id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cat := map[string]*table{"users": parent, "posts": child}
	err = child.bindKeys(map[string]any{
		"uniques": []any{map[string]any{"name": "uq", "cols": []any{"slug"}, "live": "gone", "nnd": true}},
		"fks": []any{map[string]any{"name": "fk", "cols": []any{"author"}, "ref": "users",
			"refcols": []any{"id"}, "del": "CASCADE"}},
	}, cat)
	if err != nil {
		t.Fatal(err)
	}
	if len(parent.refs) != 1 || child.uniques[0].live != 3 || !child.uniques[0].nnd {
		t.Error(parent.refs, child.uniques[0])
	}
	if _, ok := child.uniques[0].values([]any{nil, nil, nil, "x"}); ok {
		t.Error("a deleted row holds a live-scoped key")
	}
	if vs, ok := child.uniques[0].values([]any{nil, nil, nil, nil}); !ok || vs[0] != nil {
		t.Error("NULLS NOT DISTINCT holds a NULL")
	}
	if _, ok := child.fks[0].values([]any{nil, nil, nil, nil}); ok {
		t.Error("a NULL foreign key constrains nothing")
	}
	for _, bad := range []map[string]any{
		{"fks": []any{map[string]any{"cols": []any{"author"}, "ref": "nope"}}},
		{"fks": []any{map[string]any{"cols": []any{"nope"}, "ref": "users"}}},
		{"fks": []any{map[string]any{"cols": []any{"author"}, "ref": "users", "refcols": []any{"nope"}}}},
		{"uniques": []any{map[string]any{"cols": []any{"nope"}}}},
		{"uniques": []any{map[string]any{"cols": []any{"slug"}, "live": "nope"}}},
	} {
		if err := child.bindKeys(bad, cat); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for _, bad := range []map[string]any{
		{"cols": []any{map[string]any{"name": "a", "kind": "text"}}, "pk": []any{"b"}},
		{"cols": []any{map[string]any{"name": "a", "kind": "text"}}},
		{"cols": []any{map[string]any{"name": "a", "kind": "text", "default": "1 +"}}, "pk": []any{"a"}},
	} {
		if _, err := newTable("x", 0, bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	if !strings.Contains(parent.selectAll()+parent.byKey(), `FROM "users" WHERE "id" = ?`) {
		t.Error(parent.selectAll())
	}
}

func TestChecksAndGeneratedColumns(t *testing.T) {
	tb, err := newTable("items", 0, map[string]any{
		"cols": []any{
			map[string]any{"name": "id", "kind": "int", "notnull": true},
			map[string]any{"name": "a", "kind": "int"},
			map[string]any{"name": "b", "kind": "int"},
			map[string]any{"name": "s", "kind": "text"},
			map[string]any{"name": "g", "kind": "int", "gen": "a * 2"},
			map[string]any{"name": "n", "kind": "int", "gen": "char_length(s)"},
		},
		"pk": []any{"id"},
		"checks": []any{
			map[string]any{"name": "ck_range", "expr": "a >= 0 AND b BETWEEN 0 AND 10"},
			map[string]any{"name": "ck_s", "expr": "upper(s) <> 'BAD' AND trim(s) = s"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	row := []any{int64(1), int64(3), int64(4), "ok", nil, nil}
	if err := tb.derive(row, ""); err != nil || row[4] != int64(6) || row[5] != int64(2) {
		t.Fatal(row, err)
	}
	if err := tb.holds(row, ""); err != nil {
		t.Error(err)
	}
	for i, bad := range [][]any{
		{int64(1), int64(-1), int64(4), "ok", nil, nil},
		{int64(1), int64(1), int64(11), "ok", nil, nil},
		{int64(1), int64(1), int64(1), "bad", nil, nil},
		{int64(1), int64(1), int64(1), " ok", nil, nil},
	} {
		err := tb.holds(bad, "")
		var ce *runtime.ConstraintError
		if !errors.As(err, &ce) || !errors.Is(err, runtime.ErrCheckViolation) {
			t.Errorf("%d: %v", i, err)
		}
	}
	// NULL passes a CHECK, as in SQL.
	if err := tb.holds([]any{int64(1), nil, nil, nil, nil, nil}, ""); err != nil {
		t.Error(err)
	}
	watched := map[int]bool{}
	old := []any{int64(1), int64(3), int64(4), "ok", int64(6), int64(2)}
	changed := []any{int64(1), int64(5), int64(4), "ok", int64(10), int64(2)}
	tb.deps(changed, old, watched)
	if !watched[1] || !watched[2] || watched[3] {
		t.Error("watched", watched)
	}
	bad := &table{name: "x", cols: []string{"a"}, gens: []*node{{op: opCall, text: "NOPE"}},
		checks: []*node{{op: opCall, text: "NOPE"}}, checkNames: []string{"ck"}}
	if err := bad.derive([]any{nil}, ""); err == nil {
		t.Error("an unevaluable generated column")
	}
	if err := bad.holds([]any{nil}, ""); err == nil {
		t.Error("an unevaluable check")
	}
	for _, spec := range []map[string]any{
		{"cols": []any{map[string]any{"name": "a", "kind": "int", "gen": "a +"}}, "pk": []any{"a"}},
		{"cols": []any{map[string]any{"name": "a", "kind": "int", "gen": "nope + 1"}}, "pk": []any{"a"}},
		{"cols": []any{map[string]any{"name": "a", "kind": "int"}}, "pk": []any{"a"},
			"checks": []any{map[string]any{"name": "ck", "expr": "a >"}}},
	} {
		if _, err := newTable("x", 0, spec); err == nil {
			t.Errorf("accepted %v", spec)
		}
	}
}

func TestExistsBindsAcrossScopes(t *testing.T) {
	u := users()
	posts, err := newTable("posts", 1, map[string]any{
		"cols": []any{map[string]any{"name": "id", "kind": "uuid"}, map[string]any{"name": "author", "kind": "uuid"}},
		"pk":   []any{"id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	look := func(n string) (*table, error) {
		if n == "posts" {
			return posts, nil
		}
		return nil, errors.New("no " + n)
	}
	st, err := parse(`SELECT "id" FROM "users" WHERE EXISTS (SELECT 1 FROM "posts" AS "e" WHERE "e"."author" = "users"."id" AND "id" = ?1) AND NOT EXISTS (SELECT 1 FROM "posts" WHERE "posts"."author" = "users"."id")`)
	if err != nil {
		t.Fatal(err)
	}
	if err := bindIn(st.where, []*table{u}, []string{""}, look); err != nil {
		t.Fatal(err)
	}
	var depths []int
	walk(st.where, func(n *node) {
		if n.op == opIdent {
			depths = append(depths, n.arg)
		}
	})
	if fmt.Sprint(depths) != "[0 1 0 0 1]" {
		t.Errorf("scopes: %v", depths)
	}
	for _, bad := range []string{
		`SELECT "id" FROM "users" WHERE EXISTS (SELECT 1 FROM "nope" WHERE "id" = 1)`,
		`SELECT "id" FROM "users" WHERE EXISTS (SELECT 1 FROM "posts" AS "e" WHERE "posts"."id" = 1)`,
		`SELECT "id" FROM "users" WHERE EXISTS (SELECT 1 FROM "posts" WHERE "nope" = 1)`,
		`SELECT "id" FROM "users" WHERE EXISTS (SELECT 1 FROM "posts" WHERE EXISTS (SELECT 1 FROM "posts" WHERE "id" = 1))`,
	} {
		st, err := parse(bad)
		if err != nil {
			t.Fatal(err)
		}
		if err := bindIn(st.where, []*table{u}, []string{""}, look); err == nil {
			t.Errorf("bound %s", bad)
		}
	}
	if err := bindCols(st.where, u); err == nil {
		t.Error("an EXISTS bound where none can be read")
	}
	// A NULL outer key matches nothing; a group's rest is evaluated per row.
	s := &sub{outer: []int{0}, groups: map[string][][]any{keyID([]any{int64(1)}): {{int64(5)}}}}
	if v, _ := s.match([]any{nil}, env{}); v != int64(0) {
		t.Error(v)
	}
	if v, _ := s.match([]any{int64(1)}, env{}); v != int64(1) {
		t.Error(v)
	}
	s.rest = &node{op: opBinary, text: ">", kids: []*node{{op: opIdent, col: 0}, {op: opLit, lit: int64(6)}}}
	if v, _ := s.match([]any{int64(1)}, env{}); v != int64(0) {
		t.Error(v)
	}
	s.rest = &node{op: opCall, text: "NOPE"}
	if _, err := s.match([]any{int64(1)}, env{}); err == nil {
		t.Error("a broken rest")
	}
	if _, err := eval(&node{op: opExists}, env{}); err == nil {
		t.Error("an EXISTS evaluated unread")
	}
}

func TestScalarsAggregationsUse(t *testing.T) {
	row := []any{[]byte{1}, "Ada@x.org", int64(7), nil, "2026-08-19T13:14:15.123456789Z"}
	for expr, want := range map[string]any{
		`nullif("score", 7) IS NULL`: int64(1), `nullif("score", 8) = 7`: int64(1), `nullif("meta", 1) IS NULL`: int64(1),
		`round(2.345, 2) = 2.35`: int64(1), `round("score", 2) = 7`: int64(1), `round("meta", 2) IS NULL`: int64(1),
		`date_trunc('day', "meta") IS NULL`: int64(1), `date_trunc('year', "at") = '2026-01-01T00:00:00.000000000Z'`: int64(1),
	} {
		if got := run(t, expr, row, nil); got != want {
			t.Errorf("%s = %v, want %v", expr, got, want)
		}
	}
	for _, bad := range []string{`round("email", 1) = 1`, `date_trunc('day', "email") = 1`, `date_trunc('fortnight', '2026-01-01') = 1`} {
		st := mustParse(t, `SELECT "id" FROM "users" WHERE `+bad, users())
		if _, err := eval(st.where, mkEnv(row, nil, "")); err == nil {
			t.Errorf("%s evaluated", bad)
		}
	}
	at := "2026-08-19T13:14:15.123456789Z"
	for unit, want := range map[string]string{
		"microseconds": "2026-08-19T13:14:15.123456000Z", "milliseconds": "2026-08-19T13:14:15.123000000Z",
		"second": "2026-08-19T13:14:15.000000000Z", "minute": "2026-08-19T13:14:00.000000000Z",
		"hour": "2026-08-19T13:00:00.000000000Z", "day": "2026-08-19T00:00:00.000000000Z",
		"week": "2026-08-17T00:00:00.000000000Z", "month": "2026-08-01T00:00:00.000000000Z",
		"quarter": "2026-07-01T00:00:00.000000000Z", "year": "2026-01-01T00:00:00.000000000Z",
		"decade": "2020-01-01T00:00:00.000000000Z", "century": "2001-01-01T00:00:00.000000000Z",
		"millennium": "2001-01-01T00:00:00.000000000Z",
	} {
		if got, err := dateTrunc(unit, at); err != nil || got != want {
			t.Errorf("%s: %v %v", unit, got, err)
		}
	}
	if got, _ := dateTrunc("month", "2026-02-03"); got != "2026-02-01T00:00:00.000000000Z" {
		t.Error(got)
	}
	if _, err := eval(&node{op: opAgg}, mkEnv(nil, nil, "")); err == nil {
		t.Error("an aggregate outside an aggregation")
	}
	var a acc
	sum := &node{op: opAgg, text: "SUM", kids: []*node{{op: opLit, lit: "x"}}}
	if a.add(sum, mkEnv(nil, nil, "")) != nil || a.add(sum, mkEnv(nil, nil, "")) == nil {
		t.Error("a sum of text")
	}
	bad := &node{op: opAgg, text: "SUM", kids: []*node{{op: opIdent, col: 9}}}
	if a.add(bad, mkEnv(nil, nil, "")) == nil {
		t.Error("a bad argument")
	}
	if a.add(&node{op: opAgg, kids: []*node{{op: opStar}, {op: opIdent, col: 9}}}, mkEnv(nil, nil, "")) == nil {
		t.Error("a bad filter")
	}
}
