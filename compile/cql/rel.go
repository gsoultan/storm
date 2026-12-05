// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cql

import "strings"

// Relations.
//
// CQL has no subqueries and no joins, so none of this reaches the server as
// written: runtime/caduceusdrv/cqldrv reads each table the statement names
// and answers it over the rows. The text is therefore storm's own small
// dialect of SQL, which that driver parses — an EXISTS over one correlated
// table, and a per-key row limit.
//
// Inside an EXISTS an unqualified column is the inner table's, so a child's
// live predicate is written bare.

// existsAlias names the inner table of an EXISTS.
const existsAlias = "_storm_e"

// ExistsFrag lowers "a related row exists": the child's key equals the
// parent's.
func ExistsFrag(childTable, childFK, parentTable, parentPK string, childLive Live) string {
	return ExistsOpen(childTable, childFK, parentTable, parentPK, childLive) + ")"
}

// NotExistsFrag lowers "no related row exists".
func NotExistsFrag(childTable, childFK, parentTable, parentPK string, childLive Live) string {
	return "NOT " + ExistsFrag(childTable, childFK, parentTable, parentPK, childLive)
}

// ExistsOpen is ExistsFrag without its closing paren, for a child filter to
// follow.
func ExistsOpen(childTable, childFK, parentTable, parentPK string, childLive Live) string {
	return ExistsOnOpen(childTable, []string{childFK}, parentTable, []string{parentPK}, childLive)
}

// NotExistsOpen is ExistsOpen negated.
func NotExistsOpen(childTable, childFK, parentTable, parentPK string, childLive Live) string {
	return "NOT " + ExistsOpen(childTable, childFK, parentTable, parentPK, childLive)
}

// ExistsOnOpen is ExistsOpen correlated on several column pairs.
func ExistsOnOpen(childTable string, childCols []string, parentTable string, parentCols []string, childLive Live) string {
	var b strings.Builder
	b.WriteString("EXISTS (SELECT 1 FROM ")
	b.WriteString(Ident(childTable))
	b.WriteString(" AS ")
	b.WriteString(Ident(existsAlias))
	b.WriteString(" WHERE ")
	for i, c := range childCols {
		if i > 0 {
			b.WriteString(" AND ")
		}
		b.WriteString(Ident(existsAlias) + "." + Ident(c) + " = " + Ident(parentTable) + "." + Ident(parentCols[i]))
	}
	if childLive != "" {
		b.WriteString(" AND ")
		b.WriteString(string(childLive))
	}
	return b.String()
}

// NotExistsOnOpen is ExistsOnOpen negated.
func NotExistsOnOpen(childTable string, childCols []string, parentTable string, parentCols []string, childLive Live) string {
	return "NOT " + ExistsOnOpen(childTable, childCols, parentTable, parentCols, childLive)
}

// orderMarker is runtime.OrderMarker, where the generated package splices
// the ORDER BY.
const orderMarker = "\x00order\x00"

// TopN reads at most ?2 rows for each key in the list ?1, in the order spliced
// at the marker: `… ORDER BY … LIMIT ?2 PER "key"`.
func TopN(table string, cols []string, key string, live Live) string {
	var b strings.Builder
	b.WriteString("SELECT ")
	for i, c := range cols {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(Ident(c))
	}
	b.WriteString(" FROM " + Ident(table) + " WHERE " + Ident(key) + " IN " + Placeholder + "1")
	if live != "" {
		b.WriteString(" AND " + string(live))
	}
	b.WriteString(orderMarker + " LIMIT " + Placeholder + "2 PER " + Ident(key))
	return b.String()
}
