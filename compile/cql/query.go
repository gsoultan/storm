// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package cql lowers query structure to the statements storm sends a
// Cassandra or ScyllaDB cluster.
//
// The statements are CQL's own shape — SELECT … FROM … WHERE, INSERT INTO …
// VALUES, UPDATE … SET … WHERE, DELETE FROM … WHERE — and a statement that
// names a row by its whole primary key runs on the server as written. What CQL
// cannot answer by itself, runtime/caduceusdrv/cqldrv finishes on the client,
// reading only the partitions the key narrows a statement to:
//
//   - A predicate on a column that is not the key: CQL has no OR, no NOT, no
//     <>, no IS NULL and no LIKE, and filters a regular column only with ALLOW
//     FILTERING. The key's part of a WHERE goes to the server; the rest is
//     evaluated over the rows it returns.
//   - An ORDER BY on anything but a clustering column, and OFFSET, which CQL
//     has neither of.
//   - A write by predicate. CQL updates and deletes one row by its key, so a
//     write whose WHERE is not the key reads the matching keys first and then
//     writes each row, as a lightweight transaction that also checks the row
//     still holds what was read.
//
// Parameters are written `?1`, `?2`, as SQLite's are; cqldrv binds them by
// number. A list — In, NotIn, a key list — is one bound value.
//
// Every value is bound and compared as runtime/sqlitedrv binds it: a time is
// fixed-width UTC text, so text order is time order, a uuid 16 bytes and a
// document its JSON text. The generated package's decoders are SQLite's.
//
// Output is byte-deterministic: same input, same bytes, always.
package cql

import "strings"

// Ident quotes an identifier. Cassandra folds an unquoted name to lower case;
// a quoted one keeps the model's spelling.
func Ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Placeholder marks where a bound parameter goes inside a fragment. The
// runtime appends the ordinal, so `?` becomes `?3`.
const Placeholder = "?"

// SelectPrefix is everything before the WHERE clause of a row read.
func SelectPrefix(table string, cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = Ident(c)
	}
	return "SELECT " + strings.Join(q, ", ") + " FROM " + Ident(table)
}

// SoftDeleteWhere is the predicate that keeps marked rows out of a read.
func SoftDeleteWhere(col string) string { return Ident(col) + " IS NULL" }

// CountPrefix is everything before the WHERE clause of a count.
func CountPrefix(table string) string { return "SELECT count(*) FROM " + Ident(table) }

// ExistsPrefix projects nothing: an existence probe answers a boolean.
func ExistsPrefix(table string) string { return "SELECT 1 FROM " + Ident(table) }

// ExistsSuffix caps an existence probe.
func ExistsSuffix() string { return " LIMIT 1" }

// DefaultOrderBy is the ordering used when the caller names none: the primary
// key.
func DefaultOrderBy(primaryKey []string, fallback string) string {
	if len(primaryKey) == 0 {
		return Ident(fallback)
	}
	parts := make([]string, len(primaryKey))
	for i, k := range primaryKey {
		parts[i] = Ident(k)
	}
	return strings.Join(parts, ", ")
}

// frags is the text for each operator, split where its placeholder goes: A,
// then the ordinal the runtime appends, then B. An operator absent here has no
// lowering, and asking for it is a generation error.
//
// The function names are cqldrv's: CQL has none of these, so the driver
// evaluates them over the rows the server returned.
var frags = map[string]struct{ a, b string }{
	"Eq":    {" = " + Placeholder, ""},
	"NotEq": {" <> " + Placeholder, ""},
	"Gt":    {" > " + Placeholder, ""},
	"Gte":   {" >= " + Placeholder, ""},
	"Lt":    {" < " + Placeholder, ""},
	"Lte":   {" <= " + Placeholder, ""},
	// LIKE is case-sensitive and a backslash escapes, as PostgreSQL's
	// default is; ILIKE folds case.
	"Like":    {" LIKE " + Placeholder, ""},
	"ILike":   {" ILIKE " + Placeholder, ""},
	"EqLower": {") = lower(" + Placeholder, ")"},
	"In":      {" IN " + Placeholder, ""},
	"NotIn":   {" NOT IN " + Placeholder, ""},

	"IsNull":    {" IS NULL", ""},
	"IsNotNull": {" IS NOT NULL", ""},

	"TextHasPrefix": {"starts_with(" + keyHolder + ", " + Placeholder, ")"},
	"TextHasSuffix": {"ends_with(" + keyHolder + ", " + Placeholder, ")"},
	"TextContains":  {"has_substring(" + keyHolder + ", " + Placeholder, ")"},
	"NullOrEmpty":   {"coalesce(" + keyHolder + ", '') = ''", ""},

	"JSONContains":    {"json_contains(" + keyHolder + ", " + Placeholder, ")"},
	"JSONContainedBy": {"json_contained_by(" + keyHolder + ", " + Placeholder, ")"},
	"HasAnyKey":       {"json_has_any_key(" + keyHolder + ", " + Placeholder, ")"},
	"HasAllKeys":      {"json_has_all_keys(" + keyHolder + ", " + Placeholder, ")"},
	"JSONTextLikeAny": {"like_any(coalesce(" + keyHolder + ", ''), " + Placeholder, ")"},
	"JSONIsEmpty":     {"json_is_empty(" + keyHolder + ")", ""},
}

// keyHolder stands for the column where a fragment needs it somewhere other
// than at its start. Frag substitutes it.
const keyHolder = "\x00col\x00"

// Frag lowers one operator applied to one already-quoted identifier. ok is
// false when this back end has no lowering for the operator.
func Frag(op, ident string) (a, b string, ok bool) {
	f, ok := frags[op]
	if !ok {
		return "", "", false
	}
	if strings.Contains(f.a, keyHolder) {
		return strings.ReplaceAll(f.a, keyHolder, ident), f.b, true
	}
	if op == "EqLower" {
		return "lower(" + ident + f.a, f.b, true
	}
	return ident + f.a, f.b, true
}

// OrderLead and OrderSep punctuate the clause.
const (
	OrderLead = " ORDER BY "
	OrderSep  = ", "
)

// Directions, in the order runtime's constants number them.
const (
	dirAsc = iota
	dirDesc
	dirAscNullsFirst
	dirDescNullsLast
)

// OrderTerm lowers one ordering term. NULLs sort as PostgreSQL sorts them:
// last ascending, first descending.
func OrderTerm(dir int, ident string) string {
	switch dir {
	case dirDesc:
		return ident + " DESC"
	case dirAscNullsFirst:
		return ident + " ASC NULLS FIRST"
	case dirDescNullsLast:
		return ident + " DESC NULLS LAST"
	default:
		return ident
	}
}

// NDirections is how many orderings OrderTerm distinguishes.
const NDirections = 4

// LimitOffsetSuffix is the tail of a paged read.
func LimitOffsetSuffix(withOffset bool) string {
	s := " LIMIT " + Placeholder
	if withOffset {
		s += " OFFSET " + Placeholder
	}
	return s
}

// Row comparison, for a keyset cursor: tuples compare lexicographically.
const (
	TupleOpen  = "("
	TupleSep   = ", "
	TupleClose = ")"
)

const (
	cmpGt = iota
	cmpLt
)

// RowCmpOp lowers a row-comparison operator.
func RowCmpOp(op int) string {
	if op == cmpLt {
		return " < "
	}
	return " > "
}
