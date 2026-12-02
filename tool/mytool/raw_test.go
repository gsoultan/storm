// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mytool

// storm.SQL validated against a real MySQL and MariaDB.
//
// What is checked is the server's opinion of each statement, so it cannot be
// asserted on text: these run against the servers CI starts, and skip without
// one.

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/schema"
)

type rawUser struct {
	storm.Model
	Email string
	Rank  int64
	Score float64
	Ok    bool
	Total runtime.Decimal
}

func (u *rawUser) Schema(t *storm.Table) {
	t.Col(&u.Email).Size(255)
	t.Col(&u.Total).Numeric(12, 2)
}

type rawRow struct {
	ID    [16]byte
	Email string
	Rank  int64
	Score float64
	Ok    bool
	Total runtime.Decimal
	Seen  time.Time
	Note  runtime.Null[string]
}

type countRow struct {
	N   int64
	Top runtime.Null[runtime.Decimal]
}

type target struct {
	name    string
	dialect codegen.Dialect
	env     string
}

var targets = []target{
	{"mysql", codegen.DialectMySQL, "STORM_MYSQL_ADDR"},
	{"mariadb", codegen.DialectMariaDB, "STORM_MARIADB_ADDR"},
}

// each runs fn against every server the environment names.
func each(t *testing.T, fn func(t *testing.T, dsn string, d codegen.Dialect)) {
	for _, tg := range targets {
		t.Run(tg.name, func(t *testing.T) {
			addr := os.Getenv(tg.env)
			if addr == "" {
				t.Skip(tg.env + " unset")
			}
			fn(t, "mysql://root:storm@"+addr+"/storm?allow-cleartext-password=true", tg.dialect)
		})
	}
}

func model(t *testing.T) *schema.Schema {
	t.Helper()
	s, err := storm.Build(&rawUser{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The whole path: a scratch database built from the MODEL, statements
// described against it, a scanner resolved from what the server reported,
// and the server's argument count recorded for each statement.
func TestRawQueriesValidateAgainstMySQL(t *testing.T) {
	each(t, func(t *testing.T, dsn string, d codegen.Dialect) {
		decls := []storm.RawDecl{
			storm.SQL[rawRow]("SELECT id AS ID, email AS Email, `rank` AS `Rank`, score AS Score, " +
				"ok AS Ok, total AS Total, created_at AS Seen, NULLIF(email, '?') AS Note " +
				"FROM raw_users WHERE `rank` > ? AND email <> ?"),
			storm.SQL[countRow]("SELECT COUNT(*) AS N, MAX(total) AS Top FROM raw_users"),
			storm.SQLExec("UPDATE raw_users SET `rank` = `rank` + 1 WHERE id = ?"),
		}
		r, err := PrepareRaw(dsn, d, model(t), decls, true)
		if err != nil {
			t.Fatalf("validating against the model: %v", err)
		}
		if len(r.Statements) != 3 {
			t.Errorf("%d statement(s) pinned, want 3", len(r.Statements))
		}
		if len(r.Scanners) != 2 {
			t.Fatalf("%d scanner(s), want 2 — SQLExec has no row type", len(r.Scanners))
		}
		// The '?' inside the literal is text to the server.
		want := []int{2, 0, 1}
		for i, s := range r.Statements {
			if r.Args[s] != want[i] {
				t.Errorf("statement %d: %d argument(s) recorded, want %d", i, r.Args[s], want[i])
			}
		}
	})
}

// A column the row type has no field for is named, with its MySQL type.
func TestRawQueryNamesAMissingField(t *testing.T) {
	each(t, func(t *testing.T, dsn string, d codegen.Dialect) {
		decls := []storm.RawDecl{
			storm.SQL[rawRow]("SELECT id AS ID, email AS Nope FROM raw_users"),
		}
		_, err := PrepareRaw(dsn, d, model(t), decls, true)
		if err == nil {
			t.Fatal("a column with no field was accepted")
		}
		for _, want := range []string{"Nope", "varchar"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the error does not mention %q: %v", want, err)
			}
		}
	})
}

// A column whose wire form storm would decode at the wrong width is refused,
// with the cast that fixes it, rather than read wrong.
func TestRawQueryRefusesWhatItCannotDecode(t *testing.T) {
	type row struct{ N int64 }
	each(t, func(t *testing.T, dsn string, d codegen.Dialect) {
		for _, sql := range []string{
			"SELECT CAST(`rank` AS UNSIGNED) AS N FROM raw_users",
			"SELECT CAST(1 AS UNSIGNED) + 0 AS N",
		} {
			_, err := PrepareRaw(dsn, d, model(t), []storm.RawDecl{storm.SQL[row](sql)}, true)
			if err == nil {
				t.Errorf("%s: an unsigned column was accepted", sql)
				continue
			}
			if !strings.Contains(err.Error(), "unsigned") || !strings.Contains(err.Error(), "cast") {
				t.Errorf("%s: the error does not name the type and the fix: %v", sql, err)
			}
		}
	})
}

// An exec that returns rows, and a statement the server refuses, both fail.
func TestRawQueryRefusalsNameTheStatement(t *testing.T) {
	each(t, func(t *testing.T, dsn string, d codegen.Dialect) {
		_, err := PrepareRaw(dsn, d, model(t),
			[]storm.RawDecl{storm.SQLExec("SELECT id FROM raw_users")}, true)
		if err == nil || !strings.Contains(err.Error(), "returns 1 column") {
			t.Errorf("an exec returning rows: %v", err)
		}
		_, err = PrepareRaw(dsn, d, model(t),
			[]storm.RawDecl{storm.SQLExec("DELETE FROM nope WHERE id = ?")}, true)
		if err == nil || !strings.Contains(err.Error(), "does not prepare against the model schema") {
			t.Errorf("a statement the server refuses: %v", err)
		}
	})
}
