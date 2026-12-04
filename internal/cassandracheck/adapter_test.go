// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cassandracheck

// The adapter's own contract, against a server: what reaches Cassandra and
// when — a statement's changes at once, a transaction's at Commit and never
// after Rollback, a cascade's in the same batch.

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/gsoultan/caduceus/cassandra"
	"github.com/gsoultan/storm/v2/compile/cqlddl"
	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/runtime/caduceusdrv/cqldrv"
	"github.com/gsoultan/storm/v2/schema"
)

func adapterSchema() *schema.Schema {
	uuid := schema.Type{Name: schema.TypeUUID}
	text := schema.Type{Name: schema.TypeText}
	return &schema.Schema{Tables: []*schema.Table{
		{Name: "a_parents", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
			{Name: "id", Type: uuid, NotNull: true}, {Name: "email", Type: text, NotNull: true},
			{Name: "n", Type: schema.Type{Name: schema.TypeInt4}}, {Name: "ok", Type: schema.Type{Name: schema.TypeBool}}},
			Uniques: []*schema.Unique{{Name: "uq_a_parents_email", Columns: []string{"email"}}}},
		{Name: "a_kids", PrimaryKey: []string{"id"}, Columns: []*schema.Column{
			{Name: "id", Type: uuid, NotNull: true}, {Name: "parent", Type: uuid, NotNull: true}},
			ForeignKeys: []*schema.ForeignKey{{Name: "fk_a_kids_parent", Columns: []string{"parent"},
				RefTable: "a_parents", RefColumns: []string{"id"}, OnDelete: schema.Cascade}}},
	}}
}

func adapterPool(t *testing.T) (*cqldrv.Pool, *cassandra.Session) {
	t.Helper()
	needCassandra(t)
	ctx := context.Background()
	dsn := os.Getenv("STORM_CQL_DSN")
	admin, err := cassandra.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	ks := "storm_a" + strconv.Itoa(os.Getpid())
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
	sts, err := cqlddl.Statements(adapterSchema())
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range sts {
		if err := s.Exec(ctx, st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	p, err := cqldrv.NewPool(ctx, s, func() (*sql.DB, error) { return sql.Open("sqlite", ":memory:") })
	if err != nil {
		t.Fatal(err)
	}
	return p, s
}

func key(b byte) []byte { k := make([]byte, 16); k[15] = b; return k }

// stored counts a table's rows in Cassandra itself.
func stored(t *testing.T, s *cassandra.Session, table string) int64 {
	t.Helper()
	var n int64
	if err := s.QueryRow(context.Background(), `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTheAdapterAgainstCassandra(t *testing.T) {
	p, s := adapterPool(t)
	ctx := context.Background()
	const ins = `INSERT INTO "a_parents" ("id", "email", "n", "ok") VALUES (?1, ?2, ?3, ?4)`
	if n, err := p.Exec(ctx, ins, []any{key(1), "a@x", int64(1), true}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if stored(t, s, "a_parents") != 1 {
		t.Fatal("a statement's write did not reach Cassandra")
	}
	// The mirror enforces the model's unique key.
	if _, err := p.Exec(ctx, ins, []any{key(2), "a@x", nil, nil}); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Errorf("a duplicate email: %v", err)
	}
	// RETURNING is a write read back.
	r, err := p.Query(ctx, `UPDATE "a_parents" SET "n" = "n" + 1 WHERE "email" = ?1 RETURNING "n"`, []any{"a@x"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Next() || r.(runtime.ValueRows).Values()[0] != int64(2) {
		t.Error("RETURNING did not hand back the new value")
	}
	r.Close()
	var n int32
	if err := s.QueryRow(ctx, `SELECT "n" FROM "a_parents" WHERE "id" = ?`, cassandra.UUID(key(1))).Scan(&n); err != nil || n != 2 {
		t.Errorf("Cassandra holds %d, %v", n, err)
	}

	// A transaction: seen inside, nowhere else until Commit, and never
	// after Rollback.
	tx, err := p.StartTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, ins, []any{key(3), "c@x", nil, false}); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO "a_kids" ("id", "parent") VALUES (?1, ?2)`, []any{key(4), key(3)}); err != nil {
		t.Fatal(err)
	}
	r, err = tx.Query(ctx, `SELECT count(*) FROM "a_parents"`, nil)
	if err != nil || !r.Next() || r.(runtime.ValueRows).Values()[0] != int64(2) {
		t.Fatal("the transaction did not see its own write", err)
	}
	if stored(t, s, "a_parents") != 1 {
		t.Fatal("an uncommitted write reached Cassandra")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if stored(t, s, "a_parents") != 1 || stored(t, s, "a_kids") != 0 {
		t.Fatal("a rolled-back write reached Cassandra")
	}
	if _, err := tx.Exec(ctx, "SELECT 1", nil); !errors.Is(err, runtime.ErrTxDone) {
		t.Error(err)
	}
	if _, err := tx.Query(ctx, "SELECT 1", nil); !errors.Is(err, runtime.ErrTxDone) {
		t.Error(err)
	}
	if _, err := tx.CopyFrom(ctx, "a_kids", []string{"id"}, nil); !errors.Is(err, runtime.ErrTxDone) {
		t.Error(err)
	}
	if tx.Commit(ctx) != runtime.ErrTxDone || tx.Rollback(ctx) != runtime.ErrTxDone {
		t.Error("ended twice")
	}

	tx, _ = p.StartTx(ctx)
	if err := tx.Batch(ctx, []runtime.BatchOp{
		{SQL: ins, Args: []any{key(3), "c@x", nil, false}},
		{SQL: `INSERT INTO "a_kids" ("id", "parent") VALUES (?1, ?2)`, Args: []any{key(4), key(3)}},
		{SQL: `SELECT "id" FROM "a_kids"`, WantRows: true},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if stored(t, s, "a_parents") != 2 || stored(t, s, "a_kids") != 1 {
		t.Fatal("a committed transaction did not reach Cassandra")
	}

	// A cascade's deletes are written back with the delete that caused them.
	if n, err := p.Exec(ctx, `DELETE FROM "a_parents" WHERE "id" = ?1`, []any{key(3)}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if stored(t, s, "a_kids") != 0 {
		t.Error("the cascade did not reach Cassandra")
	}

	// A bulk load larger than one batch.
	rows := make([][]any, 250)
	for i := range rows {
		rows[i] = []any{key(byte(i)), key(1)}
	}
	if n, err := p.CopyFrom(ctx, "a_kids", []string{"id", "parent"}, &source{rows: rows}); err != nil || n != 250 {
		t.Fatal(n, err)
	}
	if stored(t, s, "a_kids") != 250 {
		t.Error("the bulk load did not reach Cassandra whole")
	}
	tx, _ = p.StartTx(ctx)
	if _, err := tx.CopyFrom(ctx, "a_kids", []string{"id", "parent"}, &source{rows: [][]any{{key(1), key(9)}}}); err == nil {
		t.Error("a bulk load naming no parent")
	}
	tx.Rollback(ctx)

	var seen []int64
	if err := p.Batch(ctx, []runtime.BatchOp{
		{SQL: `DELETE FROM "a_kids" WHERE "parent" = ?1`, Args: []any{key(1)}},
		{SQL: `SELECT count(*) FROM "a_kids"`, WantRows: true},
	}, func(i int, r runtime.Rows, n int64, err error) error {
		seen = append(seen, n)
		return err
	}); err != nil || seen[0] != 250 {
		t.Error(seen, err)
	}
	stop := errors.New("stop")
	if err := p.Batch(ctx, []runtime.BatchOp{{SQL: "SELECT 1", WantRows: true}},
		func(int, runtime.Rows, int64, error) error { return stop }); err != stop {
		t.Error(err)
	}
	if err := p.Batch(ctx, []runtime.BatchOp{{SQL: "SELECT nonsense FROM nowhere"}}, nil); err == nil {
		t.Error("a failing statement in a batch")
	}
	if _, err := p.Query(ctx, "SELECT nonsense FROM nowhere", nil); err == nil {
		t.Error("a failing read")
	}
	if p.Session() != s {
		t.Error("Session")
	}
	if err := p.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, ins, []any{key(5), "e@x", nil, nil}); err != nil {
		t.Errorf("after Refresh: %v", err)
	}
}

type source struct {
	rows [][]any
	i    int
}

func (s *source) Next() bool    { s.i++; return s.i <= len(s.rows) }
func (s *source) Values() []any { return s.rows[s.i-1] }
func (s *source) Err() error    { return nil }

func TestAPoolNeedsTheCatalogue(t *testing.T) {
	needCassandra(t)
	ctx := context.Background()
	s, err := cassandra.Connect(ctx, os.Getenv("STORM_CQL_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := cqldrv.NewPool(ctx, s, nil); err == nil {
		t.Error("a pool over a session with no keyspace opened")
	}
}
