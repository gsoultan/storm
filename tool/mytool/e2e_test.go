// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mytool

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/internal/myrawrow"
)

// Validating a statement is half the claim. The other half is that the
// scanner generated from the server's description DECODES what the server
// then sends — compiling and executing are different claims, which is the
// lesson the MySQL dialect taught this project once already.
//
// So: validate, generate a package into the module, and run a test inside it
// that writes rows, reads them back through storm.SQL, runs the SQLExec, and
// checks a call is held to the argument count the server reported.
func TestGeneratedRawQueriesRunAgainstMySQL(t *testing.T) {
	each(t, func(t *testing.T, dsn string, d codegen.Dialect) {
		s, err := storm.Build(&myrawrow.Account{})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := PrepareRaw(dsn, d, s, myrawrow.Decls(), true)
		if err != nil {
			t.Fatal(err)
		}
		root, err := filepath.Abs("../..")
		if err != nil {
			t.Fatal(err)
		}
		name := "myrawgen" + strconv.Itoa(os.Getpid()) + t.Name()[strings.LastIndexByte(t.Name(), '/')+1:]
		dir := filepath.Join(root, "internal", name)
		t.Cleanup(func() { os.RemoveAll(dir) })
		files, err := codegen.Package(s, codegen.PackageOptions{
			Dir:           dir,
			Import:        "github.com/gsoultan/storm/v2",
			Package:       name,
			PackageImport: "github.com/gsoultan/storm/v2/internal/" + name,
			RawScanners:   raw.Scanners,
			RawStatements: raw.Statements,
			RawArgs:       raw.Args,
			Dialect:       d,
			Shapes:        codegen.ShapesOf([]any{&myrawrow.Account{}}),
		})
		if err != nil {
			t.Fatal(err)
		}
		var ctxFile string
		for rel, src := range files {
			full := filepath.Join(dir, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, src, 0o644); err != nil {
				t.Fatal(err)
			}
			// The context file by name: there is more than one top-level file,
			// and map order picked among them.
			if rel == name+".gen.go" {
				ctxFile = string(src)
			}
		}
		for _, want := range []string{
			"storm.RegisterScanner(scanAccountRow)",
			"storm.RegisterScanner(scanTotals)",
			"storm.RegisterStatementArgs(",
		} {
			if !strings.Contains(ctxFile, want) {
				t.Errorf("the context file is missing %q", want)
			}
		}
		target := "MySQL"
		if d == codegen.DialectMariaDB {
			target = "MariaDB"
		}
		src := strings.NewReplacer("PKG", name, "TARGET", target).Replace(e2eSrc)
		if err := os.WriteFile(filepath.Join(dir, "raw_live_test.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "test", "-count=1", "-v", "-run", "TestRaw", "./internal/"+name+"/")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "STORM_RAW_DSN="+dsn)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("the generated package does not run:\n%s", out)
		}
		if !strings.Contains(string(out), "--- PASS: TestRawQueriesDecode") {
			t.Errorf("the generated test did not run:\n%s", out)
		}
	})
}

const e2eSrc = `package PKG

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/compile/myddl"
	"github.com/gsoultan/storm/v2/internal/myrawrow"
	"github.com/gsoultan/storm/v2/runtime/mydrv"
	"github.com/gsoultan/storm/v2/tool/mytool"
	"github.com/gsoultan/storm/v2"
)

func TestRawQueriesDecode(t *testing.T) {
	ctx := context.Background()
	cfg, err := mytool.ParseDSN(os.Getenv("STORM_RAW_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := mydrv.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	db := "PKG"
	exec := func(sql string) {
		t.Helper()
		if _, err := c.Exec(ctx, sql, nil); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("DROP DATABASE IF EXISTS ` + "`" + `" + db + "` + "`" + `")
	exec("CREATE DATABASE ` + "`" + `" + db + "` + "`" + `")
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP DATABASE ` + "`" + `"+db+"` + "`" + `", nil) })
	exec("USE ` + "`" + `" + db + "` + "`" + `")
	s, err := storm.Build(&myrawrow.Account{})
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := myddl.CreateFor(s, myddl.TARGET)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range strings.Split(ddl, ";") {
		if st := strings.TrimSpace(stmt); st != "" {
			exec(st)
		}
	}
	exec("INSERT INTO accounts (id, email, ` + "`" + `rank` + "`" + `, score, active, balance, note, created_at, updated_at) VALUES " +
		"(UNHEX('00112233445566778899AABBCCDDEEFF'), 'a@x', 1, 1.5, 1, 10.25, 'hi', '2026-12-01 10:00:00.123456', NOW(6))," +
		"(UNHEX('FF112233445566778899AABBCCDDEEFF'), 'b@x', 2, 2.5, 0, 99.99, NULL, '2026-12-01 11:00:00', NOW(6))")

	rows, err := myrawrow.Ranked.Query(ctx, c, int64(1), int64(10))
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
	if a.Email != "a@x" || a.Rank != 1 || a.Score != 1.5 || !a.Active {
		t.Errorf("row a: %+v", a)
	}
	if b.Active || b.Rank != 2 {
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

	tot, ok, err := myrawrow.Sums.One(ctx, c, true)
	if err != nil || !ok {
		t.Fatalf("Sums: %v %v", ok, err)
	}
	if tot.N != 1 || !tot.Sum.Valid || tot.Sum.V.String() != "10.25" {
		t.Errorf("totals: %+v", tot)
	}
	tot, _, err = myrawrow.Sums.One(ctx, c, false)
	if err != nil || tot.N != 1 {
		t.Errorf("inactive totals: %+v %v", tot, err)
	}

	n, err := myrawrow.Bump.Exec(ctx, c, "a@x")
	if err != nil || n != 1 {
		t.Fatalf("Bump: %d %v", n, err)
	}

	// The count the server reported, not the text's: Ranked's text has no
	// $n, so a scan of it would have demanded zero arguments.
	if _, err := myrawrow.Ranked.Query(ctx, c, int64(1)); err == nil ||
		!strings.Contains(err.Error(), "wants 2 argument") {
		t.Errorf("a call one argument short: %v", err)
	}
}
`
