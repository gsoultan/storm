// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package sqlitecheck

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
	"github.com/gsoultan/storm/v2/internal/literawrow"
	"github.com/gsoultan/storm/v2/tool/litetool"
)

// storm.SQL on SQLite: validated by the linked driver against a scratch
// database built from the model, then generated, then RUN — the scanner is
// only proven by decoding what SQLite actually hands back.
func TestRawQueriesGenerateAndRunOnSQLite(t *testing.T) {
	ctx := context.Background()
	s, err := storm.Build(&literawrow.Account{})
	if err != nil {
		t.Fatal(err)
	}
	scanners, stmts, args, err := litetool.PrepareRaw(ctx, "", s, literawrow.Decls(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 3 || len(scanners) != 2 {
		t.Fatalf("%d statements and %d scanners, want 3 and 2", len(stmts), len(scanners))
	}
	_, ranked := storm.DeclOf(literawrow.Ranked)
	_, sums := storm.DeclOf(literawrow.Sums)
	for sql, want := range map[string]int{ranked: 2, sums: 1} {
		if args[sql] != want {
			t.Errorf("%d argument(s) recorded for %q, want %d", args[sql], sql, want)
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
		PackageImport: "github.com/gsoultan/storm/v2/internal/sqlitecheck/" + name,
		RawScanners:   scanners,
		RawStatements: stmts,
		RawArgs:       args,
		Dialect:       codegen.DialectSQLite,
		Shapes:        codegen.ShapesOf([]any{&literawrow.Account{}}),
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
	write(t, filepath.Join(dir, "raw_live_test.go"), strings.ReplaceAll(rawRunSrc, "PKG", name))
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

// The refusals name the statement and the problem.
func TestRawQueryRefusalsOnSQLite(t *testing.T) {
	ctx := context.Background()
	s, err := storm.Build(&literawrow.Account{})
	if err != nil {
		t.Fatal(err)
	}
	type wrong struct{ Email int64 }
	for _, c := range []struct {
		decl storm.RawDecl
		want string
	}{
		{storm.SQLExec(`SELECT id FROM accounts`), "returns 1 column"},
		{storm.SQLExec(`DELETE FROM nope WHERE id = ?`), "does not prepare against the model schema"},
		{storm.SQL[wrong](`SELECT email AS Email FROM accounts`), "is TEXT but wrong.Email is int64"},
		{storm.SQL[literawrow.Totals](`SELECT COUNT(*) AS N FROM accounts`), "Totals.Sum is fed by no result column"},
	} {
		_, _, _, err := litetool.PrepareRaw(ctx, "", s, []storm.RawDecl{c.decl}, true)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want an error containing %q, got %v", c.want, err)
		}
	}
}

// -raw-schema live validates against a COPY of the file, so a statement the
// check runs cannot change the database it was pointed at.
func TestRawQueryLiveValidatesAgainstACopy(t *testing.T) {
	ctx := context.Background()
	db := open(t)
	mustExec(t, db, `CREATE TABLE legacy (id INTEGER PRIMARY KEY, label TEXT NOT NULL)`)
	mustExec(t, db, `INSERT INTO legacy (label) VALUES ('kept')`)
	var path string
	if err := db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	type row struct {
		ID    int64
		Label string
	}
	s, err := storm.Build(&literawrow.Account{})
	if err != nil {
		t.Fatal(err)
	}
	decls := []storm.RawDecl{
		storm.SQL[row](`SELECT id AS ID, label AS Label FROM legacy WHERE id > ?`),
		storm.SQLExec(`DELETE FROM legacy`),
	}
	if _, _, _, err := litetool.PrepareRaw(ctx, path, s, decls, false); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM legacy`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the original lost its row: %d %v", n, err)
	}
}

const rawRunSrc = `package PKG

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/compile/liteddl"
	"github.com/gsoultan/storm/v2/internal/literawrow"
	"github.com/gsoultan/storm/v2/runtime/sqlitedrv"

	_ "modernc.org/sqlite"
)

func TestRawRuns(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open(sqlitedrv.DriverName, sqlitedrv.DSN(filepath.Join(t.TempDir(), "raw.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := storm.Build(&literawrow.Account{})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := liteddl.Create(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO accounts (id, email, \"rank\", score, active, balance, note, created_at, updated_at) VALUES " +
		"(?, 'a@x', 1, 1.5, 1, 10.25, 'hi', '2026-12-01T10:00:00.123456Z', '2026-12-01T10:00:00Z')," +
		"(?, 'b@x', 2, 2.5, 0, 99.99, NULL, '2026-12-01T11:00:00Z', '2026-12-01T11:00:00Z')",
		[]byte{0x00, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 0xFF},
		[]byte{0xFF, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 0xFF}); err != nil {
		t.Fatal(err)
	}
	ex := sqlitedrv.New(db)

	rows, err := literawrow.Ranked.Query(ctx, ex, int64(1), int64(10))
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
	if !a.Note.Valid || a.Note.V != "hi" || b.Note.Valid {
		t.Errorf("notes: %+v %+v", a.Note, b.Note)
	}

	tot, ok, err := literawrow.Sums.One(ctx, ex, true)
	if err != nil || !ok {
		t.Fatalf("Sums: %v %v", ok, err)
	}
	if tot.N != 1 || !tot.Sum.Valid || tot.Sum.V != 10.25 {
		t.Errorf("totals: %+v", tot)
	}

	n, err := literawrow.Bump.Exec(ctx, ex, "a@x")
	if err != nil || n != 1 {
		t.Fatalf("Bump: %d %v", n, err)
	}
	if _, err := literawrow.Ranked.Query(ctx, ex, int64(1)); err == nil ||
		!strings.Contains(err.Error(), "wants 2 argument") {
		t.Errorf("a call one argument short: %v", err)
	}
}
`
