// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package orarawrow is the model, row types and storm.SQL declarations that
// internal/oraclespike validates, generates a package from and runs against
// Oracle. They live outside a _test.go file because the generated scanners
// import the row types, and outside the spike module because the generator
// resolves them by import path.
package orarawrow

import (
	"time"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/runtime"
)

// Account is the model.
type Account struct {
	storm.Model
	Email    string
	Rank     int64
	Score    float64
	Active   bool
	Balance  runtime.Decimal
	ClosedAt *time.Time
}

func (a *Account) Schema(t *storm.Table) {
	t.Col(&a.Email).Size(120)
	t.Col(&a.Balance).Numeric(12, 2)
}

// AccountRow reads every column kind the model has, one of them nullable,
// plus an expression, which Oracle reports as an unconstrained NUMBER.
type AccountRow struct {
	ID       [16]byte
	Email    string
	Rank     int64
	Score    float64
	Active   bool
	Balance  runtime.Decimal
	Seen     time.Time
	ClosedAt runtime.Null[time.Time]
	Doubled  int64
}

// Totals is an aggregate: expressions only.
type Totals struct {
	N   int64
	Sum runtime.Null[runtime.Decimal]
}

// Ranked takes two binds. The `:3` inside the literal is text.
var Ranked = storm.SQL[AccountRow](`SELECT "id" AS "ID", "email" AS "Email", "rank" AS "Rank", ` +
	`"score" AS "Score", "active" AS "Active", "balance" AS "Balance", "created_at" AS "Seen", ` +
	`"closed_at" AS "ClosedAt", "rank" * 2 AS "Doubled" FROM "accounts" ` +
	`WHERE "rank" >= :1 AND "email" <> ':3' ORDER BY "rank" FETCH FIRST :2 ROWS ONLY`)

// Sums reads aggregates.
var Sums = storm.SQL[Totals](`SELECT COUNT(*) AS "N", SUM("balance") AS "Sum" FROM "accounts" WHERE "active" = :1`)

// Bump is the exec half.
var Bump = storm.SQLExec(`UPDATE "accounts" SET "rank" = "rank" + 1 WHERE "email" = :1`)

// Decls is every declaration, for the generator.
func Decls() []storm.RawDecl { return []storm.RawDecl{Ranked, Sums, Bump} }
