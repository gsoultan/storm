// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package literawrow is the model, row types and storm.SQL declarations that
// internal/sqlitecheck generates a package from and runs against SQLite. They
// live outside a _test.go file because the generated scanners import the row
// types.
package literawrow

import (
	"time"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/runtime"
)

// Account is the model.
type Account struct {
	storm.Model
	Email   string
	Rank    int64
	Score   float64
	Active  bool
	Balance runtime.Decimal
	Note    *string
}

func (a *Account) Schema(t *storm.Table) {
	t.Col(&a.Balance).Numeric(12, 2)
}

// AccountRow reads every column kind the model has, one of them nullable,
// plus an expression, which SQLite never types.
type AccountRow struct {
	ID      [16]byte
	Email   string
	Rank    int64
	Score   float64
	Active  bool
	Balance runtime.Decimal
	Seen    time.Time
	Note    runtime.Null[string]
	Doubled int64
}

// Totals is an aggregate: expressions only.
type Totals struct {
	N   int64
	Sum runtime.Null[float64]
}

// Ranked takes two `?`. The third, inside the literal, is text.
var Ranked = storm.SQL[AccountRow](`SELECT id AS ID, email AS Email, "rank" AS Rank, ` +
	`score AS Score, active AS Active, balance AS Balance, created_at AS Seen, note AS Note, ` +
	`"rank" * 2 AS Doubled FROM accounts WHERE "rank" >= ? AND email <> '?' ORDER BY "rank" LIMIT ?`)

// Sums reads aggregates.
var Sums = storm.SQL[Totals](`SELECT COUNT(*) AS N, SUM(balance) AS "Sum" FROM accounts WHERE active = ?`)

// Bump is the exec half.
var Bump = storm.SQLExec(`UPDATE accounts SET "rank" = "rank" + 1 WHERE email = ?`)

// Decls is every declaration, for the generator.
func Decls() []storm.RawDecl { return []storm.RawDecl{Ranked, Sums, Bump} }
