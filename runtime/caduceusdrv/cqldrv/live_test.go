// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

// The adapter's own contract, against a server named by STORM_CQL_DSN, e.g.
// cassandra://localhost:9042. scripts/check/cassandra.sh runs it in CI, against
// Cassandra and against ScyllaDB.

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/gsoultan/caduceus/cassandra"
	"github.com/gsoultan/storm/v2/compile/cqlddl"
	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/schema"
)

func liveSchema() *schema.Schema {
	uuid := schema.Type{Name: schema.TypeUUID}
	text := schema.Type{Name: schema.TypeText}
	return &schema.Schema{Tables: []*schema.Table{
		{Name: "a_parents", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
			{Name: "id", Type: uuid, NotNull: true}, {Name: "email", Type: text, NotNull: true},
			{Name: "n", Type: schema.Type{Name: schema.TypeInt4}, NotNull: true, Default: "0"},
			{Name: "ok", Type: schema.Type{Name: schema.TypeBool}},
			{Name: "at", Type: schema.Type{Name: schema.TypeTimestamptz}, Default: "now()"},
			{Name: "gone", Type: schema.Type{Name: schema.TypeTimestamptz}}},
			Uniques: []*schema.Unique{{Name: "uq_a_parents_email", Columns: []string{"email"}}},
			Indexes: []*schema.Index{{Name: "ix_live_n", Unique: true, LiveCol: "gone",
				Columns: []schema.IndexColumn{{Name: "n"}}}}},
		{Name: "a_kids", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
			{Name: "id", Type: uuid, NotNull: true}, {Name: "parent", Type: uuid, NotNull: true}},
			ForeignKeys: []*schema.ForeignKey{{Name: "fk_a_kids_parent", Columns: []string{"parent"},
				RefTable: "a_parents", RefColumns: []string{"id"}, OnDelete: schema.Cascade}}},
		{Name: "a_notes", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
			{Name: "id", Type: uuid, NotNull: true}, {Name: "parent", Type: uuid}},
			ForeignKeys: []*schema.ForeignKey{{Name: "fk_a_notes_parent", Columns: []string{"parent"},
				RefTable: "a_parents", RefColumns: []string{"id"}, OnDelete: schema.SetNull}}},
		{Name: "a_pins", PrimaryKey: []string{"a", "b"}, Columns: []*schema.Column{
			{Name: "a", Type: schema.Type{Name: schema.TypeInt8}, NotNull: true},
			{Name: "b", Type: text, NotNull: true},
			{Name: "parent", Type: uuid}},
			ForeignKeys: []*schema.ForeignKey{{Name: "fk_a_pins_parent", Columns: []string{"parent"},
				RefTable: "a_parents", RefColumns: []string{"id"}, OnDelete: schema.Restrict}}},
		{Name: "a_items", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
			{Name: "id", Type: schema.Type{Name: schema.TypeInt8}, NotNull: true},
			{Name: "qty", Type: schema.Type{Name: schema.TypeInt4}, NotNull: true},
			{Name: "price", Type: schema.Type{Name: schema.TypeInt8}, NotNull: true},
			{Name: "label", Type: text},
			{Name: "total", Type: schema.Type{Name: schema.TypeInt8}, Generated: "qty * price"}},
			Checks: []*schema.Check{
				{Name: "ck_a_items_qty", Expr: "qty BETWEEN 0 AND 100"},
				{Name: "ck_a_items_label", Expr: "char_length(label) > 0"},
			}},
		{Name: "a_nodes", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
			{Name: "id", Type: schema.Type{Name: schema.TypeInt8}, NotNull: true},
			{Name: "parent", Type: schema.Type{Name: schema.TypeInt8}},
			{Name: "gone", Type: schema.Type{Name: schema.TypeTimestamptz}}}},
	}}
}

// liveSession opens a fresh keyspace on STORM_CQL_DSN, dropped at the end.
func liveSession(t *testing.T, name string) *cassandra.Session {
	t.Helper()
	dsn := os.Getenv("STORM_CQL_DSN")
	if dsn == "" {
		t.Skip("STORM_CQL_DSN unset")
	}
	ctx := context.Background()
	admin, err := cassandra.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	ks := name + strconv.Itoa(os.Getpid())
	for _, q := range []string{"DROP KEYSPACE IF EXISTS " + ks,
		"CREATE KEYSPACE " + ks + " WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}"} {
		if err := admin.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	admin.Close()
	u, _ := url.Parse(dsn)
	u.Path = "/" + ks
	s, err := cassandra.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Exec(context.Background(), "DROP KEYSPACE IF EXISTS "+ks)
		s.Close()
	})
	return s
}

func livePool(t *testing.T) (*Pool, *cassandra.Session) {
	t.Helper()
	s := liveSession(t, "storm_a")
	ctx := context.Background()
	sts, err := cqlddl.Statements(liveSchema())
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range sts {
		if err := s.Exec(ctx, st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	p, err := NewPool(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	return p, s
}

func k(b byte) [16]byte { var u [16]byte; u[15] = b; return u }

// stored counts a table's rows in Cassandra itself.
func stored(t *testing.T, s *cassandra.Session, table string) int64 {
	t.Helper()
	var n int64
	if err := s.QueryRow(context.Background(), `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func all(t *testing.T, p runtime.Executor, q string, args ...any) [][]any {
	t.Helper()
	r, err := p.Query(context.Background(), q, args)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer r.Close()
	var out [][]any
	for r.Next() {
		out = append(out, append([]any(nil), r.(runtime.ValueRows).Values()...))
	}
	return out
}

func exec(t *testing.T, p runtime.Executor, q string, args ...any) int64 {
	t.Helper()
	n, err := p.Exec(context.Background(), q, args)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

type source struct {
	rows [][]any
	i    int
}

func (s *source) Next() bool    { s.i++; return s.i <= len(s.rows) }
func (s *source) Values() []any { return s.rows[s.i-1] }
func (s *source) Err() error    { return nil }

const insParent = `INSERT INTO "a_parents" ("id", "email", "n", "ok") VALUES (?1, ?2, ?3, ?4)`

func TestTheAdapterAgainstCassandra(t *testing.T) {
	p, s := livePool(t)
	ctx := context.Background()
	one, two, three := k(1), k(2), k(3)
	if n := exec(t, p, insParent, &one, "a@x", int64(1), true); n != 1 {
		t.Fatal(n)
	}
	if stored(t, s, "a_parents") != 1 {
		t.Fatal("an insert did not reach Cassandra")
	}
	// Defaults: n's constant, at's now().
	exec(t, p, `INSERT INTO "a_parents" ("id", "email") VALUES (?1, ?2)`, two, "b@x")
	got := all(t, p, `SELECT "n", "at" FROM "a_parents" WHERE "id" = ?1`, two)
	if len(got) != 1 || got[0][0] != int64(0) || len(got[0][1].(string)) != len(TimestampFormat) {
		t.Errorf("defaults: %v", got)
	}

	for name, c := range map[string]struct {
		q    string
		args []any
		want error
	}{
		"a duplicate key":   {insParent, []any{one, "z@x", int64(9), nil}, runtime.ErrUniqueViolation},
		"a duplicate email": {insParent, []any{three, "a@x", int64(9), nil}, runtime.ErrUniqueViolation},
		"a live unique key": {insParent, []any{three, "c@x", int64(1), nil}, runtime.ErrUniqueViolation},
		"a NULL email":      {insParent, []any{three, nil, int64(9), nil}, runtime.ErrNotNullViolation},
		"a dangling kid": {`INSERT INTO "a_kids" ("id", "parent") VALUES (?1, ?2)`, []any{k(9), k(99)},
			runtime.ErrForeignKeyViolation},
		"an update onto a taken email": {`UPDATE "a_parents" SET "email" = ?1 WHERE "id" = ?2`,
			[]any{"a@x", two}, runtime.ErrUniqueViolation},
	} {
		if _, err := p.Exec(ctx, c.q, c.args); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// A live-scoped key: a soft-deleted row gives its value up.
	exec(t, p, `UPDATE "a_parents" SET "gone" = now() WHERE "id" = ?1`, one)
	exec(t, p, insParent, three, "c@x", int64(1), nil)
	if _, err := p.Exec(ctx, `UPDATE "a_parents" SET "gone" = NULL WHERE "id" = ?1`, []any{one}); !errors.Is(err, runtime.ErrUniqueViolation) {
		t.Errorf("restoring onto a taken live key: %v", err)
	}
	exec(t, p, `UPDATE "a_parents" SET "n" = 5 WHERE "id" = ?1`, three)
	exec(t, p, `UPDATE "a_parents" SET "gone" = NULL WHERE "id" = ?1`, one)

	// Reads: by key, by key list, by scan, ordered and cut.
	if got := all(t, p, `SELECT "email" FROM "a_parents" WHERE "id" IN ?1 ORDER BY "email" DESC`,
		&[][16]byte{one, three, k(77)}); len(got) != 2 || got[0][0] != "c@x" {
		t.Errorf("by key list: %v", got)
	}
	if got := all(t, p, `SELECT "email" FROM "a_parents" WHERE "n" > ?1 OR "ok" IS NOT NULL ORDER BY "n" DESC LIMIT ?2 OFFSET ?3`,
		int64(0), int64(1), int64(1)); len(got) != 1 || got[0][0] != "a@x" {
		t.Errorf("a scan: %v", got)
	}
	if got := all(t, p, `SELECT count(*) FROM "a_parents" WHERE "email" = ?1`, "b@x"); got[0][0] != int64(1) {
		t.Errorf("a filtered count: %v", got)
	}
	if got := all(t, p, `SELECT 1 FROM "a_parents" WHERE "email" LIKE ?1 LIMIT 1`, "%@x"); len(got) != 1 {
		t.Errorf("exists: %v", got)
	}

	// Writes by predicate count the rows they changed.
	if n := exec(t, p, `UPDATE "a_parents" SET "n" = "n" + ?1 WHERE "email" LIKE ?2`, int64(10), "%@x"); n != 3 {
		t.Errorf("an update by predicate changed %d", n)
	}
	if got := all(t, p, `SELECT "n" FROM "a_parents" WHERE "id" = ?1`, one); got[0][0] != int64(11) {
		t.Errorf("n is %v", got)
	}
	if n := exec(t, p, `UPDATE "a_parents" SET "n" = "n" WHERE "id" = ?1`, one); n != 1 {
		t.Errorf("an update that changes nothing still matched: %d", n)
	}
	if _, err := p.Exec(ctx, `UPDATE "a_parents" SET "id" = ?1 WHERE "id" = ?2`, []any{k(50), one}); err == nil {
		t.Error("a key was changed in place")
	}

	// ON DELETE: CASCADE, SET NULL, RESTRICT.
	exec(t, p, `INSERT INTO "a_kids" ("id", "parent") VALUES (?1, ?2)`, k(10), two)
	exec(t, p, `INSERT INTO "a_notes" ("id", "parent") VALUES (?1, ?2)`, k(11), two)
	exec(t, p, `INSERT INTO "a_pins" ("a", "b", "parent") VALUES (?1, ?2, ?3)`, int64(1), "x", three)
	if n := exec(t, p, `DELETE FROM "a_parents" WHERE "id" = ?1`, two); n != 1 {
		t.Fatal(n)
	}
	if stored(t, s, "a_kids") != 0 {
		t.Error("the cascade did not delete the kid")
	}
	if got := all(t, p, `SELECT "parent" FROM "a_notes"`); got[0][0] != nil {
		t.Errorf("SET NULL left %v", got)
	}
	if _, err := p.Exec(ctx, `DELETE FROM "a_parents" WHERE "id" = ?1`, []any{three}); !errors.Is(err, runtime.ErrForeignKeyViolation) {
		t.Errorf("RESTRICT: %v", err)
	}
	if got := all(t, p, `SELECT "b" FROM "a_pins" WHERE "a" = ?1 AND "b" = ?2`, int64(1), "x"); len(got) != 1 {
		t.Errorf("a composite key read: %v", got)
	}
	if n := exec(t, p, `DELETE FROM "a_pins" WHERE "b" = ?1`, "x"); n != 1 {
		t.Errorf("a delete by scan: %d", n)
	}

	// A unit of work: writes are made as they run.
	tx, _ := p.StartTx(ctx)
	if _, err := tx.Exec(ctx, insParent, []any{k(4), "d@x", int64(40), nil}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Batch(ctx, []runtime.BatchOp{{SQL: `SELECT count(*) FROM "a_parents"`, WantRows: true}}, nil); err != nil {
		t.Error(err)
	}
	if _, err := tx.CopyFrom(ctx, "a_kids", []string{"id", "parent"}, &source{rows: [][]any{{k(12), k(4)}}}); err != nil {
		t.Error(err)
	}
	if err := tx.Rollback(ctx); !errors.Is(err, ErrNoRollback) {
		t.Errorf("rolling back a write: %v", err)
	}
	if stored(t, s, "a_parents") != 3 {
		t.Error("a unit's write did not stand")
	}
	if _, err := tx.Exec(ctx, insParent, nil); !errors.Is(err, runtime.ErrTxDone) {
		t.Error(err)
	}
	if _, err := tx.Query(ctx, "SELECT 1", nil); !errors.Is(err, runtime.ErrTxDone) {
		t.Error(err)
	}
	if _, err := tx.CopyFrom(ctx, "a_kids", nil, nil); !errors.Is(err, runtime.ErrTxDone) {
		t.Error(err)
	}
	if tx.Batch(ctx, nil, nil) != runtime.ErrTxDone || tx.Commit(ctx) != runtime.ErrTxDone || tx.Rollback(ctx) != runtime.ErrTxDone {
		t.Error("ended twice")
	}
	tx, _ = p.StartTx(ctx)
	tx.Query(ctx, `SELECT count(*) FROM "a_parents"`, nil)
	if err := tx.Rollback(ctx); err != nil {
		t.Errorf("rolling back a read-only unit: %v", err)
	}
	tx, _ = p.StartTx(ctx)
	if err := tx.Commit(ctx); err != nil {
		t.Error(err)
	}

	// A bulk load, and a batch.
	rows := make([][]any, 30)
	for i := range rows {
		rows[i] = []any{k(byte(100 + i)), k(4)}
	}
	if n, err := p.CopyFrom(ctx, "a_kids", []string{"id", "parent"}, &source{rows: rows}); err != nil || n != 30 {
		t.Fatal(n, err)
	}
	if _, err := p.CopyFrom(ctx, "a_kids", []string{"id"}, &source{rows: [][]any{{k(1), k(2)}}}); err == nil {
		t.Error("a row of the wrong width")
	}
	if _, err := p.CopyFrom(ctx, "nope", nil, &source{}); err == nil {
		t.Error("an unknown table")
	}
	var seen []int64
	if err := p.Batch(ctx, []runtime.BatchOp{
		{SQL: `DELETE FROM "a_kids" WHERE "parent" = ?1`, Args: []any{k(4)}},
		{SQL: `SELECT count(*) FROM "a_kids"`, WantRows: true},
	}, func(i int, r runtime.Rows, n int64, err error) error {
		seen = append(seen, n)
		return err
	}); err != nil || seen[0] != 31 {
		t.Error(seen, err)
	}
	stop := errors.New("stop")
	if err := p.Batch(ctx, []runtime.BatchOp{{SQL: `SELECT 1 FROM "a_kids"`, WantRows: true}},
		func(int, runtime.Rows, int64, error) error { return stop }); err != stop {
		t.Error(err)
	}
	for _, bad := range []string{`SELECT "a" FROM "nowhere"`, `SELECT "nope" FROM "a_kids"`, `DROP TABLE "a_kids"`,
		`SELECT "id" FROM "a_kids" WHERE "nope" = 1`} {
		if _, err := p.Query(ctx, bad, nil); err == nil {
			t.Errorf("%s ran", bad)
		}
	}
	if _, err := p.Query(ctx, insParent, nil); err == nil {
		t.Error("Query ran a write")
	}
	if _, err := p.Exec(ctx, `SELECT 1 FROM "a_kids"`, nil); err == nil {
		t.Error("Exec ran a read")
	}
	if err := p.Batch(ctx, []runtime.BatchOp{{SQL: `SELECT "a" FROM "nowhere"`}}, nil); err == nil {
		t.Error("a failing batch")
	}
	if p.Session() != s {
		t.Error("Session")
	}
	if err := p.Refresh(ctx); err != nil {
		t.Error(err)
	}
}

func TestAPoolNeedsTheCatalogueAgainstCassandra(t *testing.T) {
	s := liveSession(t, "storm_e")
	if _, err := NewPool(context.Background(), s); err == nil {
		t.Error("a pool opened on a keyspace storm's DDL was never applied to")
	}
}

func TestChecksAndGeneratedColumnsAgainstCassandra(t *testing.T) {
	p, _ := livePool(t)
	ctx := context.Background()
	exec(t, p, `INSERT INTO "a_items" ("id", "qty", "price") VALUES (?1, ?2, ?3)`, int64(1), int64(3), int64(5))
	rows := all(t, p, `SELECT "total" FROM "a_items" WHERE "id" = ?1`, int64(1))
	if len(rows) != 1 || rows[0][0] != int64(15) {
		t.Fatalf("the generated column on insert: %v", rows)
	}
	exec(t, p, `UPDATE "a_items" SET "qty" = "qty" + ?1 WHERE "id" = ?2`, int64(1), int64(1))
	rows = all(t, p, `SELECT "qty", "total" FROM "a_items" WHERE "id" = ?1`, int64(1))
	if rows[0][0] != int64(4) || rows[0][1] != int64(20) {
		t.Fatalf("the generated column on update: %v", rows)
	}
	for _, c := range []struct {
		q    string
		args []any
		name string
	}{
		{`INSERT INTO "a_items" ("id", "qty", "price") VALUES (?1, ?2, ?3)`, []any{int64(2), int64(-1), int64(1)}, "ck_a_items_qty"},
		{`INSERT INTO "a_items" ("id", "qty", "price", "label") VALUES (?1, ?2, ?3, ?4)`,
			[]any{int64(2), int64(1), int64(1), ""}, "ck_a_items_label"},
		{`UPDATE "a_items" SET "qty" = ?1 WHERE "id" = ?2`, []any{int64(101), int64(1)}, "ck_a_items_qty"},
	} {
		_, err := p.Exec(ctx, c.q, c.args)
		var ce *runtime.ConstraintError
		if !errors.Is(err, runtime.ErrCheckViolation) || !errors.As(err, &ce) || ce.Constraint != c.name {
			t.Errorf("%s: %v, want %s", c.q, err, c.name)
		}
	}
	rows = all(t, p, `SELECT "id", "qty", "total" FROM "a_items"`)
	if len(rows) != 1 || rows[0][1] != int64(4) || rows[0][2] != int64(20) {
		t.Errorf("a refused write changed the table: %v", rows)
	}
}

func TestRelationsAgainstCassandra(t *testing.T) {
	p, _ := livePool(t)
	ctx := context.Background()
	for i, e := range []string{"r1@x", "r2@x", "r3@x"} {
		exec(t, p, insParent, k(byte(i+1)), e, int64(i+1), false)
	}
	for i, parent := range []byte{1, 1, 2} {
		exec(t, p, `INSERT INTO "a_kids" ("id", "parent") VALUES (?1, ?2)`, k(byte(10+i)), k(parent))
	}
	const has = `EXISTS (SELECT 1 FROM "a_kids" AS "_storm_e" WHERE "_storm_e"."parent" = "a_parents"."id")`
	ids := func(rows [][]any) []byte {
		var out []byte
		for _, r := range rows {
			out = append(out, r[0].([]byte)[15])
		}
		return out
	}
	q := `SELECT "id" FROM "a_parents" WHERE `
	if got := ids(all(t, p, q+has+` ORDER BY "id"`)); string(got) != "\x01\x02" {
		t.Errorf("EXISTS: %v", got)
	}
	if got := ids(all(t, p, q+"NOT "+has)); string(got) != "\x03" {
		t.Errorf("NOT EXISTS: %v", got)
	}
	// A filter on the child, and one on the parent written inside.
	withKid := `EXISTS (SELECT 1 FROM "a_kids" AS "_storm_e" WHERE "_storm_e"."parent" = "a_parents"."id" AND "_storm_e"."id" = ?1 AND "a_parents"."n" > 0)`
	if got := ids(all(t, p, q+withKid, k(12))); string(got) != "\x02" {
		t.Errorf("EXISTS with filters: %v", got)
	}
	if n := exec(t, p, `UPDATE "a_parents" SET "ok" = TRUE WHERE `+has); n != 2 {
		t.Errorf("an UPDATE over EXISTS wrote %d rows", n)
	}
	if got := all(t, p, `SELECT count(*) FROM "a_parents" WHERE "ok" = TRUE`); got[0][0] != int64(2) {
		t.Errorf("after the UPDATE: %v", got)
	}
	// At most one child per parent, the first by id.
	top := `SELECT "id" FROM "a_kids" WHERE "parent" IN ?1 ORDER BY "id" DESC LIMIT ?2 PER "parent"`
	if got := ids(all(t, p, top, []any{k(1), k(2)}, int64(1))); string(got) != "\x0c\x0b" {
		t.Errorf("LIMIT PER: %v", got)
	}
	for _, bad := range []string{
		q + `EXISTS (SELECT 1 FROM "nope" WHERE "x" = 1)`,
		q + `EXISTS (SELECT 1 FROM "a_kids" AS "e" WHERE "f"."id" = 1)`,
		q + `EXISTS (SELECT 1 FROM "a_kids" WHERE EXISTS (SELECT 1 FROM "a_kids" WHERE "id" = 1))`,
		`SELECT "id" FROM "a_kids" WHERE "parent" IN ?1 ORDER BY "id" LIMIT ?2 PER "nope"`,
	} {
		if _, err := p.Query(ctx, bad, []any{[]any{}, int64(1)}); err == nil {
			t.Errorf("ran %s", bad)
		}
	}
}

func TestJoinsAgainstCassandra(t *testing.T) {
	p, _ := livePool(t)
	ctx := context.Background()
	for i, e := range []string{"j1@x", "j2@x", "j3@x"} {
		exec(t, p, insParent, k(byte(i+1)), e, int64(i+1), false)
	}
	for i, parent := range []byte{1, 1, 2} {
		exec(t, p, `INSERT INTO "a_kids" ("id", "parent") VALUES (?1, ?2)`, k(byte(10+i)), k(parent))
	}
	inner := `SELECT "a_kids"."id" AS "kid", "a_parents"."email" AS "email", "a_parents"."n" * 10 AS "n10" ` +
		`FROM "a_kids" JOIN "a_parents" ON "a_kids"."parent" = "a_parents"."id" WHERE "a_parents"."n" >= ?1 ` +
		`ORDER BY "a_kids"."id" DESC LIMIT ?2`
	got := all(t, p, inner, int64(1), int64(10))
	if len(got) != 3 || got[0][0].([]byte)[15] != 12 || got[0][1] != "j2@x" || got[0][2] != int64(20) {
		t.Fatalf("an inner join: %v", got)
	}
	if got := all(t, p, inner, int64(2), int64(10)); len(got) != 1 {
		t.Errorf("an inner join's WHERE on the joined table: %v", got)
	}
	left := `SELECT "email", "k"."id" FROM "a_parents" LEFT JOIN "a_kids" AS "k" ON "k"."parent" = "a_parents"."id" ` +
		`ORDER BY "email", "k"."id"`
	got = all(t, p, left)
	if len(got) != 4 || got[3][0] != "j3@x" || got[3][1] != nil {
		t.Fatalf("a left join: %v", got)
	}
	n := all(t, p, `SELECT count(*) FROM "a_parents" LEFT JOIN "a_kids" AS "k" ON "k"."parent" = "a_parents"."id" WHERE "k"."id" IS NULL`)
	if n[0][0] != int64(1) {
		t.Errorf("a left join's unmatched rows: %v", n)
	}
	// An ON with no equality is a nested loop.
	got = all(t, p, `SELECT "a_parents"."n", "a_kids"."id" FROM "a_parents" JOIN "a_kids" ON "a_parents"."n" > 2`)
	if len(got) != 3 {
		t.Errorf("a non-equi join: %v", got)
	}
	for _, bad := range []string{
		`SELECT "id" FROM "a_parents" JOIN "a_kids" ON "a_kids"."parent" = "a_parents"."id"`,
		`SELECT "x"."id" FROM "a_parents" JOIN "a_kids" ON "a_kids"."parent" = "a_parents"."id"`,
		`SELECT "a_parents"."nope" FROM "a_parents" JOIN "a_kids" ON "a_kids"."parent" = "a_parents"."id"`,
		`SELECT "email" FROM "a_parents" JOIN "nope" ON 1 = 1`,
		`SELECT "email" FROM "a_parents" JOIN "a_kids" ON EXISTS (SELECT 1 FROM "a_kids" WHERE "id" = 1)`,
		`SELECT "email" FROM "a_parents" LEFT "a_kids" ON 1 = 1`,
		`SELECT "email" FROM "a_parents" JOIN "a_kids" 1 = 1`,
	} {
		if _, err := p.Query(ctx, bad, nil); err == nil {
			t.Errorf("ran %s", bad)
		}
	}
}

func TestAggregatesAgainstCassandra(t *testing.T) {
	p, _ := livePool(t)
	ctx := context.Background()
	ins := `INSERT INTO "a_items" ("id", "qty", "price", "label") VALUES (?1, ?2, ?3, ?4)`
	for i, r := range []struct {
		qty, price int64
		label      any
	}{{1, 10, "a"}, {2, 10, "a"}, {3, 5, "b"}, {4, 5, nil}, {2, 7, "b"}} {
		exec(t, p, ins, int64(i+1), r.qty, r.price, r.label)
	}
	q := `SELECT "label" AS "label", count(*) AS "n", count(DISTINCT "price") AS "prices", sum("qty") AS "qty", ` +
		`avg("qty") AS "mean", min("price") AS "lo", max("total") AS "hi", sum("qty") FILTER (WHERE "price" > 6) AS "dear", ` +
		`round(sum("qty") * 1.0 / count(*), 2) AS "per" ` +
		`FROM "a_items" WHERE "qty" < ?1 GROUP BY "label" HAVING count(*) >= ?2 ORDER BY "qty" DESC, "label" LIMIT ?3`
	got := all(t, p, q, int64(100), int64(1), int64(10))
	want := [][]any{
		{"b", int64(2), int64(2), int64(5), 2.5, int64(5), int64(15), int64(2), 2.5},
		{nil, int64(1), int64(1), int64(4), 4.0, int64(5), int64(20), nil, 4.0},
		{"a", int64(2), int64(1), int64(3), 1.5, int64(10), int64(20), int64(3), 1.5},
	}
	if len(got) != len(want) {
		t.Fatalf("groups: %v", got)
	}
	for i := range want {
		for j := range want[i] {
			if got[i][j] != want[i][j] {
				t.Errorf("row %d col %d: %#v, want %#v (%v)", i, j, got[i][j], want[i][j], got[i])
			}
		}
	}
	if got := all(t, p, q, int64(100), int64(2), int64(1)); len(got) != 1 || got[0][0] != "b" {
		t.Errorf("HAVING and LIMIT: %v", got)
	}
	// No GROUP BY: one row, however few rows were read.
	got = all(t, p, `SELECT count(*) AS "n", sum("qty") AS "s", avg("qty") AS "m" FROM "a_items" WHERE "qty" > ?1`, int64(50))
	if len(got) != 1 || got[0][0] != int64(0) || got[0][1] != nil || got[0][2] != nil {
		t.Errorf("an empty aggregation: %v", got)
	}
	// Grouped by an expression, across a join.
	exec(t, p, insParent, k(1), "g1@x", int64(1), true)
	exec(t, p, insParent, k(2), "g2@x", int64(2), false)
	for i, parent := range []byte{1, 1, 2} {
		exec(t, p, `INSERT INTO "a_kids" ("id", "parent") VALUES (?1, ?2)`, k(byte(10+i)), k(parent))
	}
	got = all(t, p, `SELECT "a_parents"."email" AS "email", date_trunc('year', "a_parents"."at") AS "y", count("k"."id") AS "kids" `+
		`FROM "a_parents" LEFT JOIN "a_kids" AS "k" ON "k"."parent" = "a_parents"."id" `+
		`GROUP BY "a_parents"."email", date_trunc('year', "a_parents"."at") ORDER BY "kids" DESC`)
	if len(got) != 2 || got[0][0] != "g1@x" || got[0][2] != int64(2) || !strings.HasSuffix(got[0][1].(string), "-01-01T00:00:00.000000000Z") {
		t.Errorf("a join's aggregation: %v", got)
	}
	for _, bad := range []string{
		`SELECT count(*) AS "n" FROM "a_items" ORDER BY "nope"`,
		`SELECT count(*) AS "n" FROM "a_items" ORDER BY count(*)`,
		`SELECT sum(count(*)) AS "n" FROM "a_items"`,
		`SELECT count(*) AS "n" FROM "a_items" GROUP "label"`,
		`SELECT count(*) FILTER "x" AS "n" FROM "a_items"`,
		`SELECT count(*) FILTER (WHERE ) AS "n" FROM "a_items"`,
		`SELECT count(* AS "n" FROM "a_items"`,
		`SELECT count(DISTINCT) AS "n" FROM "a_items"`,
		`SELECT count(*) AS "n" FROM "a_items" HAVING`,
		`SELECT count(*) AS "n" FROM "a_items" GROUP BY`,
		`SELECT count(*) FILTER (WHERE "id" > 0 AS "n" FROM "a_items"`,
	} {
		if _, err := p.Query(ctx, bad, nil); err == nil {
			t.Errorf("ran %s", bad)
		}
	}
}

func TestUnionsAgainstCassandra(t *testing.T) {
	p, _ := livePool(t)
	ctx := context.Background()
	exec(t, p, insParent, k(1), "u1@x", int64(1), true)
	exec(t, p, insParent, k(2), "dup", int64(2), false)
	ins := `INSERT INTO "a_items" ("id", "qty", "price", "label") VALUES (?1, ?2, ?3, ?4)`
	exec(t, p, ins, int64(1), int64(3), int64(1), "dup")
	exec(t, p, ins, int64(2), int64(4), int64(1), nil)
	q := `(SELECT "email" AS "name", "n" AS "rank" FROM "a_parents" WHERE "n" >= ?1) UNION ALL ` +
		`(SELECT "label" AS "name", "qty" AS "rank" FROM "a_items") ORDER BY "name" NULLS FIRST, "rank" DESC LIMIT ?2`
	got := all(t, p, q, int64(1), int64(10))
	want := [][]any{{nil, int64(4)}, {"dup", int64(3)}, {"dup", int64(2)}, {"u1@x", int64(1)}}
	if len(got) != len(want) {
		t.Fatalf("UNION ALL: %v", got)
	}
	for i := range want {
		if got[i][0] != want[i][0] || got[i][1] != want[i][1] {
			t.Errorf("row %d: %v, want %v", i, got[i], want[i])
		}
	}
	if got := all(t, p, q, int64(2), int64(1)); len(got) != 1 || got[0][0] != nil {
		t.Errorf("a branch's WHERE and the LIMIT: %v", got)
	}
	d := `(SELECT "email" AS "name" FROM "a_parents") UNION (SELECT "label" AS "name" FROM "a_items") ` +
		`UNION (SELECT "label" AS "name" FROM "a_items") ORDER BY "name" LIMIT ?1 OFFSET ?2`
	if got := all(t, p, d, int64(10), int64(1)); len(got) != 2 || got[0][0] != "u1@x" || got[1][0] != nil {
		t.Errorf("UNION: %v", got)
	}
	for _, bad := range []string{
		`(SELECT "email" AS "a" FROM "a_parents") UNION (SELECT "label" AS "a", "qty" AS "b" FROM "a_items")`,
		`(SELECT "email" FROM "a_parents") UNION (SELECT "label" FROM "a_items")`,
		`(SELECT "email" AS "a" FROM "a_parents") UNION (SELECT "label" AS "a" FROM "a_items") ORDER BY "nope"`,
		`(SELECT "email" AS "a" FROM "a_parents") UNION (SELECT "nope" AS "a" FROM "a_items")`,
		`(SELECT "email" AS "a" FROM "a_parents") UNION (SELECT "label" AS "a" FROM "nope")`,
		`(SELECT "email" AS "a" FROM "a_parents" UNION (SELECT "label" AS "a" FROM "a_items")`,
		`(UPDATE "a_parents" SET "n" = 1)`,
		`(SELECT "email" AS "a" FROM "a_parents") UNION (SELECT "label" AS "a" FROM "a_items") LIMIT "a"`,
	} {
		if _, err := p.Query(ctx, bad, nil); err == nil {
			t.Errorf("ran %s", bad)
		}
	}
}

func TestTraversalsAgainstCassandra(t *testing.T) {
	p, _ := livePool(t)
	ctx := context.Background()
	// 1 ← 2 ← 3 ← 4, 2 ← 5 (deleted) ← 6, and the cycle 7 ← 8 ← 7.
	for _, r := range [][3]any{{1, nil, nil}, {2, 1, nil}, {3, 2, nil}, {4, 3, nil}, {5, 2, "2026-01-01T00:00:00.000000000Z"},
		{6, 5, nil}, {7, 8, nil}, {8, 7, nil}} {
		exec(t, p, `INSERT INTO "a_nodes" ("id", "parent", "gone") VALUES (?1, ?2, ?3)`, int64(r[0].(int)), r[1], r[2])
	}
	ids := func(rows [][]any) map[int64]int {
		m := map[int64]int{}
		for _, r := range rows {
			m[r[0].(int64)]++
		}
		return m
	}
	down := `SELECT "id", "parent" FROM "a_nodes" WHERE "id" IN ?1 AND "gone" IS NULL DESCEND "parent" DEPTH ?2`
	if got := ids(all(t, p, down, []int64{1}, int64(10))); len(got) != 4 || got[5] != 0 || got[6] != 0 {
		t.Errorf("descendants, the deleted subtree out: %v", got)
	}
	if got := ids(all(t, p, down, []int64{1}, int64(2))); len(got) != 2 || got[2] != 1 {
		t.Errorf("descendants to depth 2: %v", got)
	}
	if got := ids(all(t, p, down, []int64{7}, int64(50))); len(got) != 2 || got[7] != 1 || got[8] != 1 {
		t.Errorf("a cycle: %v", got)
	}
	up := `SELECT "id" FROM "a_nodes" WHERE "id" IN ?1 AND "gone" IS NULL ASCEND "parent" DEPTH ?2`
	// Two roots on one chain: each path is its own, as with PostgreSQL's.
	if got := ids(all(t, p, up, []int64{4, 3}, int64(10))); got[1] != 2 || got[4] != 1 || got[3] != 2 {
		t.Errorf("ancestors: %v", got)
	}
	if got := all(t, p, down, []int64{5}, int64(3)); len(got) != 0 {
		t.Errorf("a deleted root: %v", got)
	}
	for _, bad := range []string{
		`SELECT "id" FROM "a_nodes" WHERE "id" = ?1 DESCEND "parent" DEPTH ?2`,
		`SELECT "id" FROM "a_nodes" WHERE "id" IN ?1 DESCEND "nope" DEPTH ?2`,
		`SELECT "id" FROM "a_nodes" WHERE "id" IN ?1 DESCEND "parent" ?2`,
		`SELECT "id" FROM "a_nodes" WHERE "id" IN ?1 DESCEND DEPTH ?2`,
	} {
		if _, err := p.Query(ctx, bad, []any{int64(1), int64(2)}); err == nil {
			t.Errorf("ran %s", bad)
		}
	}
	for _, depth := range []any{int64(0), "x"} {
		if _, err := p.Query(ctx, down, []any{[]int64{1}, depth}); err == nil {
			t.Errorf("a depth of %v", depth)
		}
	}
	if _, err := p.Query(ctx, `SELECT "id" FROM "a_nodes" WHERE "id" IN ?1 DESCEND "parent" DEPTH ?3`, []any{[]int64{1}}); err == nil {
		t.Error("an unbound depth")
	}
}
