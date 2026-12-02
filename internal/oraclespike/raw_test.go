// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package orabench

// storm.SQL on Oracle: validated by tool/oratool against a real server, then
// generated, then RUN — a scanner is only proven by decoding what go-ora
// actually hands back, and Oracle reports less about a result column than any
// other target (an expression, an unconstrained NUMBER and a BOOLEAN all read
// as NUMBER(38,255)).

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/compile/oraddl"
	"github.com/gsoultan/storm/v2/internal/orarawrow"
	"github.com/gsoultan/storm/v2/schema"
	"github.com/gsoultan/storm/v2/tool/oratool"
)

// adminDSNEnv names an account that may CREATE USER, which checking against
// the MODEL needs: the scratch schema is a scratch user. The application
// account the rest of the spike uses cannot, which is the point of it.
const adminDSNEnv = "STORM_ORACLE_ADMIN_DSN"

// rawSchema puts the model's tables into the connected account's own schema,
// for -raw-schema live and for the generated package to run against.
func rawSchema(t *testing.T) *schema.Schema {
	t.Helper()
	db := open(t)
	s, err := storm.Build(&orarawrow.Account{})
	if err != nil {
		t.Fatal(err)
	}
	stmts, err := oraddl.Statements(s)
	if err != nil {
		t.Fatal(err)
	}
	drop(db, "TABLE", `"accounts" CASCADE CONSTRAINTS PURGE`)
	for _, st := range stmts {
		mustExec(t, db, st)
	}
	t.Cleanup(func() { drop(db, "TABLE", `"accounts" CASCADE CONSTRAINTS PURGE`) })
	return s
}

func TestRawQueriesGenerateAndRunOnOracle(t *testing.T) {
	s := rawSchema(t)
	ctx := context.Background()
	scanners, stmts, args, err := oratool.PrepareRaw(ctx, os.Getenv(dsnEnv), s, orarawrow.Decls(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 3 || len(scanners) != 2 {
		t.Fatalf("%d statements and %d scanners, want 3 and 2", len(stmts), len(scanners))
	}
	_, ranked := storm.DeclOf(orarawrow.Ranked)
	_, sums := storm.DeclOf(orarawrow.Sums)
	_, bump := storm.DeclOf(orarawrow.Bump)
	for sql, want := range map[string]int{ranked: 2, sums: 1, bump: 1} {
		if args[sql] != want {
			t.Errorf("%d bind(s) recorded for %q, want %d", args[sql], sql, want)
		}
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	name := "rawgen" + strconv.Itoa(os.Getpid())
	dir := filepath.Join(wd, name)
	t.Cleanup(func() { os.RemoveAll(dir) })
	files, err := codegen.Package(s, codegen.PackageOptions{
		Dir:           dir,
		Import:        "github.com/gsoultan/storm/v2",
		Package:       name,
		PackageImport: "github.com/gsoultan/storm/v2/internal/oraclespike/" + name,
		RawScanners:   scanners,
		RawStatements: stmts,
		RawArgs:       args,
		Dialect:       codegen.DialectOracle,
		Shapes:        codegen.ShapesOf([]any{&orarawrow.Account{}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	for rel, src := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, src, 0o644); err != nil {
			t.Fatal(err)
		}
		if rel == name+".gen.go" && !strings.Contains(string(src), "storm.RegisterValueScanner(scanAccountRow)") {
			t.Errorf("the context file does not register a value scanner:\n%s", src)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "raw_live_test.go"),
		[]byte(strings.ReplaceAll(oraRawRunSrc, "PKG", name)), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", "-v", "-run", "TestRaw", "./"+name+"/")
	cmd.Dir = wd
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the generated package does not run:\n%s", out)
	}
	if !strings.Contains(string(out), "--- PASS: TestRawRuns") {
		t.Errorf("the generated test did not run:\n%s", out)
	}
}

// The refusals name the statement and the problem, and a statement that
// changes rows changes none: it ran inside a transaction that was rolled back.
func TestRawQueryRefusalsOnOracle(t *testing.T) {
	s := rawSchema(t)
	db := open(t)
	mustExec(t, db, `INSERT INTO "accounts" ("id", "email", "rank", "score", "active", "balance") `+
		`VALUES (HEXTORAW('000102030405060708090A0B0C0D0E0F'), 'kept', 1, 1, TRUE, 1)`)
	ctx := context.Background()
	type wrong struct{ Email int64 }
	type unsigned struct{ N uint64 }
	for _, c := range []struct {
		decl storm.RawDecl
		want string
	}{
		{storm.SQLExec(`SELECT "id" FROM "accounts"`), "returns 1 column"},
		{storm.SQLExec(`DELETE FROM "nope" WHERE "id" = :1`), "does not prepare against the live schema"},
		{storm.SQL[wrong](`SELECT "email" AS "Email" FROM "accounts"`), "is VARCHAR2 but wrong.Email is int64"},
		{storm.SQL[orarawrow.Totals](`SELECT COUNT(*) AS "N" FROM "accounts"`), "Totals.Sum is fed by no result column"},
		{storm.SQL[unsigned](`SELECT COUNT(*) AS "N" FROM "accounts"`), "unsigned.N"},
		{storm.SQLExec(`DELETE FROM "accounts"`), ""},
	} {
		_, _, _, err := oratool.PrepareRaw(ctx, os.Getenv(dsnEnv), s, []storm.RawDecl{c.decl}, false)
		if c.want == "" {
			if err != nil {
				t.Errorf("a DELETE should validate: %v", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want an error containing %q, got %v", c.want, err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM "accounts"`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("validating a DELETE removed the row: %d %v", n, err)
	}
}

// Against the MODEL: a scratch user holds the model's tables for the run and
// is dropped after it, so the check needs no table of the application's.
func TestRawQueriesValidateAgainstTheModelOnOracle(t *testing.T) {
	dsn := os.Getenv(adminDSNEnv)
	if dsn == "" {
		t.Skip(adminDSNEnv + " unset: checking against the model needs an account that may CREATE USER")
	}
	s, err := storm.Build(&orarawrow.Account{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	scanners, stmts, _, err := oratool.PrepareRaw(ctx, dsn, s, orarawrow.Decls(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 3 || len(scanners) != 2 {
		t.Fatalf("%d statements and %d scanners, want 3 and 2", len(stmts), len(scanners))
	}
	db := open(t)
	var users int
	if err := db.QueryRow(`SELECT COUNT(*) FROM all_users WHERE username LIKE 'STORM_SQLCHECK_%'`).
		Scan(&users); err != nil || users != 0 {
		t.Errorf("the scratch user outlived the check: %d %v", users, err)
	}
	// And an account that may not create one is told what to do instead.
	_, _, _, err = oratool.PrepareRaw(ctx, os.Getenv(dsnEnv), s, orarawrow.Decls(), true)
	if err == nil || !strings.Contains(err.Error(), "-raw-schema live") {
		t.Errorf("an application account checking against the model: %v", err)
	}
}

const oraRawRunSrc = `package PKG

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/storm/v2/internal/orarawrow"
	"github.com/gsoultan/storm/v2/runtime/sqldrv"

	_ "github.com/sijms/go-ora/v2"
)

func TestRawRuns(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("oracle", os.Getenv("STORM_ORACLE_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO \"accounts\" (\"id\", \"email\", \"rank\", \"score\", \"active\", \"balance\", \"created_at\", \"closed_at\") " +
		"SELECT HEXTORAW('000102030405060708090A0B0C0D0EFF'), 'a@x', 1, 1.5, TRUE, 10.25, " +
		"TIMESTAMP '2026-12-01 10:00:00.123456 +00:00', TIMESTAMP '2026-12-02 10:00:00 +00:00' FROM dual UNION ALL " +
		"SELECT HEXTORAW('FF0102030405060708090A0B0C0D0EFF'), 'b@x', 2, 2.5, FALSE, 99.99, " +
		"TIMESTAMP '2026-12-01 11:00:00 +00:00', NULL FROM dual"); err != nil {
		t.Fatal(err)
	}
	ex := sqldrv.New(db)

	rows, err := orarawrow.Ranked.Query(ctx, ex, int64(1), int64(10))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2", len(rows))
	}
	a, b := rows[0], rows[1]
	if a.ID[0] != 0x00 || a.ID[15] != 0xFF || b.ID[0] != 0xFF {
		t.Errorf("ids: %x %x", a.ID, b.ID)
	}
	if a.Email != "a@x" || a.Rank != 1 || a.Score != 1.5 || !a.Active || a.Doubled != 2 {
		t.Errorf("row a: %+v", a)
	}
	if b.Active || b.Rank != 2 || b.Doubled != 4 {
		t.Errorf("row b: %+v", b)
	}
	if got := a.Balance.String(); got != "10.25" {
		t.Errorf("balance = %s, want 10.25", got)
	}
	if a.Seen.UTC().Format("2006-01-02 15:04:05.000000") != "2026-12-01 10:00:00.123456" {
		t.Errorf("seen = %v", a.Seen)
	}
	if !a.ClosedAt.Valid || !a.ClosedAt.V.Equal(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)) || b.ClosedAt.Valid {
		t.Errorf("closed: %+v %+v", a.ClosedAt, b.ClosedAt)
	}

	tot, ok, err := orarawrow.Sums.One(ctx, ex, true)
	if err != nil || !ok {
		t.Fatalf("Sums: %v %v", ok, err)
	}
	if tot.N != 1 || !tot.Sum.Valid || tot.Sum.V.String() != "10.25" {
		t.Errorf("totals: %+v", tot)
	}

	n, err := orarawrow.Bump.Exec(ctx, ex, "a@x")
	if err != nil || n != 1 {
		t.Fatalf("Bump: %d %v", n, err)
	}
	if _, err := orarawrow.Ranked.Query(ctx, ex, int64(1)); err == nil ||
		!strings.Contains(err.Error(), "wants 2 argument") {
		t.Errorf("a call one argument short: %v", err)
	}
}
`
