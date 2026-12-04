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
	"testing"

	"github.com/gsoultan/caduceus/cassandra"
	"github.com/gsoultan/storm/v2/runtime"
)

func eq(a, b any) bool { return fmt.Sprintf("%#v", a) == fmt.Sprintf("%#v", b) }

func TestTablesIn(t *testing.T) {
	known := map[string]*table{"users": {}, "Posts": {}, `a"b`: {}, "tags": {}}
	got := tablesIn(`SELECT "x" FROM "users" JOIN posts ON 'users' = [tags] WHERE "a""b" = 1 AND `+"`users`"+` AND notatable`, known)
	if !eq(got, []string{"users", "Posts", "tags", `a"b`}) {
		t.Errorf("%q", got)
	}
	if got := tablesIn(`SELECT [users`, known); len(got) != 0 {
		t.Errorf("%q", got)
	}
	if got := tablesIn(`SELECT "users`, known); len(got) != 0 {
		t.Errorf("an unterminated quote: %q", got)
	}
}

func TestWrites(t *testing.T) {
	for q, want := range map[string]bool{
		`SELECT "update" FROM t WHERE x = 'delete'`:      false,
		`SELECT updated_at FROM t`:                       false,
		`insert into t values (1)`:                       true,
		`WITH d AS (DELETE FROM t RETURNING *) SELECT 1`: true,
		`UPDATE t SET a = 1`:                             true,
		`REPLACE INTO t VALUES (1)`:                      true,
		`SELECT 1`:                                       false,
		`SELECT 'it''s' FROM "a""b" -- nothing to write`: false,
	} {
		if writes(q) != want {
			t.Errorf("%s: %v", q, !want)
		}
	}
}

func TestConversions(t *testing.T) {
	u := cassandra.UUID{1, 2}
	for _, c := range []struct {
		kind    string
		in, out any
	}{
		{"uuid", nil, nil}, {"uuid", u, u[:]}, {"bool", true, int64(1)}, {"bool", false, int64(0)},
		{"int", int32(3), int64(3)}, {"smallint", int16(2), int64(2)}, {"int", int8(1), int64(1)},
		{"bigint", int64(4), int64(4)}, {"double", float32(0.5), 0.5}, {"double", 1.5, 1.5},
		{"text", "s", "s"}, {"blob", []byte("b"), []byte("b")},
	} {
		got, err := toMirror(c.kind, c.in)
		if err != nil || !eq(got, c.out) {
			t.Errorf("toMirror(%s, %#v) = %#v, %v", c.kind, c.in, got, err)
		}
	}
	if _, err := toMirror("text", struct{}{}); err == nil {
		t.Error("an unknown value")
	}
	for _, c := range []struct {
		kind    string
		in, out any
	}{
		{"uuid", nil, nil}, {"uuid", u[:], u}, {"bool", int64(2), true}, {"bool", false, false},
		{"bool", 0.0, false}, {"int", int64(5), int64(5)}, {"bigint", 6.0, int64(6)},
		{"smallint", true, int64(1)}, {"smallint", false, int64(0)}, {"double", 1.5, 1.5},
		{"double", int64(2), 2.0}, {"blob", []byte("x"), []byte("x")}, {"blob", "y", []byte("y")},
		{"text", "t", "t"}, {"text", []byte("u"), "u"}, {"text", int64(7), "7"}, {"text", 0.25, "0.25"},
	} {
		got, err := toStore(c.kind, c.in)
		if err != nil || !eq(got, c.out) {
			t.Errorf("toStore(%s, %#v) = %#v, %v", c.kind, c.in, got, err)
		}
	}
	for _, c := range []struct {
		kind string
		in   any
	}{{"uuid", []byte("short")}, {"uuid", "x"}, {"bool", "x"}, {"int", 1.5}, {"double", "x"}, {"blob", 1}, {"text", true}, {"what", 1}} {
		if _, err := toStore(c.kind, c.in); err == nil {
			t.Errorf("toStore(%s, %#v) succeeded", c.kind, c.in)
		}
	}
}

func TestSame(t *testing.T) {
	u := cassandra.UUID{9}
	for _, c := range []struct {
		a, b any
		want bool
	}{
		{[]byte("a"), []byte("a"), true}, {[]byte("a"), "a", false}, {u, u, true}, {u, cassandra.UUID{}, false},
		{int16(3), int64(3), true}, {int32(3), int64(3), true}, {int8(3), int64(3), true},
		{float32(0.5), 0.5, true}, {int64(3), int16(3), true}, {int64(3), int32(3), true},
		{"a", []byte("a"), false}, {"a", u, false}, {nil, nil, true}, {"a", "a", true}, {int64(1), int64(2), false},
	} {
		if same(c.a, c.b) != c.want {
			t.Errorf("same(%#v, %#v) = %v", c.a, c.b, !c.want)
		}
	}
	if !sameRow([]any{int32(1), "x"}, []any{int64(1), "x"}) || sameRow([]any{1}, []any{2}) {
		t.Error("sameRow")
	}
}

func TestTableStatements(t *testing.T) {
	tb := &table{name: `t"x`, cols: []string{"id", "doc", "n"}, kinds: []string{"uuid", "text", "int"}, pk: []int{0, 2}}
	if tb.selectAll() != `SELECT "id", "doc", "n" FROM "t""x"` {
		t.Error(tb.selectAll())
	}
	if tb.selectMirror() != `SELECT "id", CAST("doc" AS TEXT), "n" FROM "t""x"` {
		t.Error(tb.selectMirror())
	}
	if tb.insert() != `INSERT INTO "t""x" ("id", "doc", "n") VALUES (?, ?, ?)` {
		t.Error(tb.insert())
	}
	if tb.remove() != `DELETE FROM "t""x" WHERE "id" = ? AND "n" = ?` {
		t.Error(tb.remove())
	}
	u := cassandra.UUID{1}
	if tb.key([]any{u, "a", int32(1)}) != tb.key([]any{u[:], "b", int64(1)}) {
		t.Error("one key read two ways is two keys")
	}
	if tb.key([]any{u, nil, int16(1)}) != tb.key([]any{u, nil, int64(1)}) || tb.key([]any{u, nil, 1}) == tb.key([]any{u, nil, 2}) {
		t.Error("key")
	}
	if indexOf([]string{"a"}, "b") != -1 {
		t.Error("indexOf")
	}
}

type valueRows struct {
	vals [][]any
	i    int
	err  error
}

func (r *valueRows) Next() bool          { r.i++; return r.i <= len(r.vals) }
func (r *valueRows) RawValues() [][]byte { return nil }
func (r *valueRows) Values() []any       { return r.vals[r.i-1] }
func (r *valueRows) Close()              {}
func (r *valueRows) Err() error          { return r.err }

type byteRows struct{ valueRows }

func (byteRows) Values() {}

func TestDrain(t *testing.T) {
	r, err := drain(&valueRows{vals: [][]any{{int64(1)}, {"a"}}})
	if err != nil {
		t.Fatal(err)
	}
	var got []any
	for r.Next() {
		got = append(got, r.Values()[0])
	}
	r.Close()
	if !eq(got, []any{int64(1), "a"}) || r.RawValues() != nil || r.Err() != nil {
		t.Errorf("%#v", got)
	}
	boom := errors.New("boom")
	if _, err := drain(&valueRows{err: boom}); err != boom {
		t.Error(err)
	}
	var br runtime.Rows = &struct{ runtime.Rows }{&valueRows{}}
	if _, err := drain(br); !errors.Is(err, runtime.ErrByteRows) {
		t.Error(err)
	}
}
