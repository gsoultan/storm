// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chdrv_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"testing"

	_ "github.com/gsoultan/caduceus/clickhouse/stdlib"

	"github.com/gsoultan/storm/v2/compile/chddl"
	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/runtime/chdrv"
	"github.com/gsoultan/storm/v2/schema"
)

func uuidCol(name string, notNull bool) *schema.Column {
	return &schema.Column{Name: name, Type: schema.Type{Name: schema.TypeUUID}, NotNull: notNull}
}

func keysSchema() *schema.Schema {
	text := schema.Type{Name: schema.TypeText}
	ts := schema.Type{Name: schema.TypeTimestamptz}
	child := func(name string, act schema.Action, nullable bool) *schema.Table {
		return &schema.Table{
			Name: name, PrimaryKey: []string{"id"},
			Columns: []*schema.Column{uuidCol("id", true), uuidCol("author_id", !nullable)},
			ForeignKeys: []*schema.ForeignKey{{Name: "fk_" + name, Columns: []string{"author_id"},
				RefTable: "k_authors", RefColumns: []string{"id"}, OnDelete: act}},
		}
	}
	return &schema.Schema{Tables: []*schema.Table{
		{
			Name: "k_authors", PrimaryKey: []string{"id"},
			Columns: []*schema.Column{uuidCol("id", true), {Name: "email", Type: text, NotNull: true},
				{Name: "handle", Type: text}, {Name: "deleted_at", Type: ts}},
			Uniques: []*schema.Unique{{Name: "uq_k_authors_handle", Columns: []string{"handle"}}},
			Indexes: []*schema.Index{{Name: "ux_k_authors_email", Unique: true, LiveCol: "deleted_at",
				Columns: []schema.IndexColumn{{Name: "lower(email)", Expr: true}}}},
		},
		child("k_posts", schema.Cascade, false),
		child("k_notes", schema.Restrict, false),
		child("k_tags", schema.SetNull, true),
	}}
}

func livePool(t *testing.T) chdrv.Pool {
	t.Helper()
	dsn := os.Getenv("STORM_CH_DSN")
	if dsn == "" {
		t.Skip("STORM_CH_DSN unset")
	}
	ctx := context.Background()
	setup, err := sql.Open("caduceus-clickhouse", chdrv.DSN(dsn))
	if err != nil {
		t.Fatal(err)
	}
	const db = "storm_ch_keys"
	for _, q := range []string{"DROP DATABASE IF EXISTS " + db, "CREATE DATABASE " + db} {
		if _, err := setup.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	setup.Close()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + db
	sdb, err := sql.Open("caduceus-clickhouse", chdrv.DSN(u.String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sdb.Close() })
	stmts, err := chddl.Statements(keysSchema())
	if err != nil {
		t.Fatal(err)
	}
	p := chdrv.NewPool(sdb)
	for _, st := range stmts {
		if _, err := p.Exec(ctx, st, nil); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	return p
}

func id(b byte) [16]byte { return [16]byte{15: b} }

func TestKeysAreEnforcedAgainstClickHouse(t *testing.T) {
	p := livePool(t)
	ctx := context.Background()
	ins := func(q string, args ...any) error {
		_, err := p.Exec(ctx, q, args)
		return err
	}
	count := func(table string) int64 {
		t.Helper()
		r, err := p.Query(ctx, `SELECT count() FROM "`+table+`"`, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var n int64
		if !r.Next() {
			t.Fatal(r.Err())
		}
		n = r.(runtime.ValueRows).Values()[0].(int64)
		return n
	}
	const author = `INSERT INTO "k_authors" ("id", "email", "handle") VALUES (?1, ?2, ?3)`
	if err := ins(author, id(1), "Ada@x", "ada"); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		q    string
		args []any
		want error
	}{
		"primary key":           {author, []any{id(1), "b@x", "b"}, runtime.ErrUniqueViolation},
		"unique":                {author, []any{id(2), "b@x", "ada"}, runtime.ErrUniqueViolation},
		"expression unique":     {author, []any{id(2), "ADA@X", "c"}, runtime.ErrUniqueViolation},
		"within one statement":  {`INSERT INTO "k_authors" ("id", "email") VALUES (?1, ?2), (?3, ?4)`, []any{id(5), "d@x", id(5), "e@x"}, runtime.ErrUniqueViolation},
		"a reference to no one": {`INSERT INTO "k_posts" ("id", "author_id") VALUES (?1, ?2)`, []any{id(9), id(99)}, runtime.ErrForeignKeyViolation},
	} {
		err := ins(c.q, c.args...)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if n := count("k_authors"); n != 1 {
		t.Fatalf("%d authors after the refusals", n)
	}

	// NULLs are distinct under a plain unique, and a soft-deleted row no
	// longer holds its live-scoped key.
	if err := ins(`INSERT INTO "k_authors" ("id", "email") VALUES (?1, ?2), (?3, ?4)`, id(2), "b@x", id(3), "c@x"); err != nil {
		t.Fatalf("two NULL handles: %v", err)
	}
	if _, err := p.Exec(ctx, `UPDATE "k_authors" SET "deleted_at" = now64(6) WHERE "id" = ?1`, []any{id(3)}); err != nil {
		t.Fatal(err)
	}
	if err := ins(author, id(4), "C@x", "c"); err != nil {
		t.Fatalf("a soft-deleted row's email: %v", err)
	}

	// ON DELETE: RESTRICT refuses, CASCADE deletes, SET NULL clears.
	for _, q := range []string{`INSERT INTO "k_posts" ("id", "author_id") VALUES (?1, ?2)`,
		`INSERT INTO "k_notes" ("id", "author_id") VALUES (?1, ?2)`,
		`INSERT INTO "k_tags" ("id", "author_id") VALUES (?1, ?2)`} {
		if err := ins(q, id(1), id(1)); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	del := `DELETE FROM "k_authors" WHERE "id" = ?1`
	if _, err := p.Exec(ctx, del, []any{id(1)}); !errors.Is(err, runtime.ErrForeignKeyViolation) {
		t.Fatalf("a restricted delete: %v", err)
	}
	if count("k_authors") != 4 || count("k_posts") != 1 {
		t.Fatal("a refused delete changed something")
	}
	if _, err := p.Exec(ctx, `DELETE FROM "k_notes" WHERE "author_id" = ?1`, []any{id(1)}); err != nil {
		t.Fatal(err)
	}
	if n, err := p.Exec(ctx, del, []any{id(1)}); err != nil || n != 1 {
		t.Fatalf("delete: %d, %v", n, err)
	}
	if count("k_posts") != 0 {
		t.Error("the cascade left the post")
	}
	r, err := p.Query(ctx, `SELECT count() FROM "k_tags" WHERE "author_id" IS NULL`, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if !r.Next() || r.(runtime.ValueRows).Values()[0].(int64) != 1 {
		t.Error("SET NULL left the tag's reference")
	}
}
