// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package cockroach holds the SQL in which CockroachDB differs from
// PostgreSQL.
//
// Everything else a generated CockroachDB package runs is compile/pgsql's
// text, assigned across unchanged in codegen's cockroachLowering — the way
// compile/mariadb holds only what MariaDB does not share with MySQL. The list
// is short because CockroachDB implements PostgreSQL's grammar; what it does
// not implement is refused rather than approximated:
//
//   - GROUPING SETS, ROLLUP, CUBE and GROUPING() do not exist. An aggregation
//     declaring them would have to return fewer rows than it asked for.
//   - LOCK TABLE does not exist, so a generated context has no LockTables.
//   - SKIP LOCKED is applied AFTER the read's filter, sort and limit, not
//     beneath them as PostgreSQL applies it. `… ORDER BY created_at LIMIT 1
//     FOR UPDATE SKIP LOCKED` locks the row the read chose and returns
//     nothing if another worker holds it, rather than stepping to the next
//     one — a second worker on a queue claims nothing until the first
//     commits. That is the queue claim's whole contract, so the skip-locked
//     modes and Take are not generated (see LockOmitted).
//   - There is no ctid, so a bounded purge names the rows it removes by
//     primary key (TrimOpen).
//
// Measured against CockroachDB 25.2 in serializable and read committed
// isolation; scripts/check/cockroach.sh runs a generated package against one.
package cockroach

import (
	"errors"
	"strings"

	"github.com/gsoultan/storm/v2/compile/pgsql"
	"github.com/gsoultan/storm/v2/schema"
)

// ErrNoGroupingSets is why an aggregation over grouping sets cannot be
// lowered.
var ErrNoGroupingSets = errors.New(
	"compile/cockroach: CockroachDB has no GROUPING SETS, ROLLUP, CUBE or GROUPING() — " +
		"an aggregation declaring them would have to return fewer rows than it asked " +
		"for, so it is refused. Declare one aggregation per grouping instead")

// AggregateSelect is pgsql's, refusing what CockroachDB does not have.
func AggregateSelect(table string, agg *schema.Aggregate) (string, error) {
	if err := groupingRefused(agg); err != nil {
		return "", err
	}
	return pgsql.AggregateSelect(table, agg), nil
}

// AggregateSuffix is pgsql's, refusing what CockroachDB does not have.
func AggregateSuffix(agg *schema.Aggregate) (string, error) {
	if err := groupingRefused(agg); err != nil {
		return "", err
	}
	return pgsql.AggregateSuffix(agg), nil
}

func groupingRefused(agg *schema.Aggregate) error {
	if agg.Sets != nil {
		return ErrNoGroupingSets
	}
	for _, t := range agg.Terms {
		if hasGrouping(t.Expr) {
			return ErrNoGroupingSets
		}
	}
	return nil
}

func hasGrouping(e schema.Expr) bool {
	if e.Kind == schema.ExprGrouping {
		return true
	}
	for _, a := range e.Args {
		if hasGrouping(a) {
			return true
		}
	}
	return false
}

// TrimOpen narrows a DELETE to the rows a read selects, by primary key.
//
// PostgreSQL's form names rows by ctid, which CockroachDB does not have. The
// key is the next best thing and the only other stable name a row has; the
// subquery still carries the read's predicate, order and limit, so a purge
// removes at most the rows the read would have returned.
func TrimOpen(table string, key []string) string {
	cols := make([]string, len(key))
	for i, k := range key {
		cols[i] = pgsql.Ident(k)
	}
	list := strings.Join(cols, ", ")
	lhs := list
	if len(key) > 1 {
		lhs = "(" + list + ")"
	}
	return " WHERE " + lhs + " IN (SELECT " + list + " FROM " + pgsql.Ident(table)
}

// TrimClose ends what TrimOpen began.
const TrimClose = ")"

// LockOmitted reports whether a lock mode has no generated method here.
//
// Omitted rather than generated and refused at run time: a method that does
// not exist is a compile error at the call site, which names the problem
// before anything runs.
func LockOmitted(m int) bool {
	switch pgsql.LockMode(m) {
	case pgsql.LockUpdateSkipLocked, pgsql.LockShareSkipLocked:
		return true
	}
	return false
}

// LockNotes is what a generated package's doc comment says about locking.
func LockNotes() []string {
	return []string{
		"A lock is held to the end of the TRANSACTION, so one taken outside a",
		"transaction is released before the next statement runs and protects",
		"nothing — pass a caduceusdrv.Tx, not a pool.",
		"",
		"Locking is refused on Count and Exists, and on the declared",
		"aggregations and joins, as on PostgreSQL.",
		"",
		"CockroachDB has no SKIP LOCKED of PostgreSQL's kind: it locks the rows",
		"a read has already chosen, after its filter and limit, so a capped",
		"read steps over nothing and returns fewer rows instead. The",
		"skip-locked modes and Take are therefore not generated for this",
		"target. Under SERIALIZABLE isolation the shared modes take no lock",
		"(a conflicting write makes one transaction retry instead), and",
		"ForNoKeyUpdate takes the exclusive lock ForUpdate does.",
	}
}
