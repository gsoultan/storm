// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package clickhouse lowers query structure to ClickHouse text.
//
// It began as a copy of compile/sqlite, whose grammar is the closest to
// ClickHouse's of storm's targets: double-quoted identifiers, LIMIT and OFFSET,
// row values, window functions, FILTER on an aggregate and WITH RECURSIVE.
// Measured against ClickHouse 26.8. What differs is listed where it differs;
// the headline items:
//
//   - Parameters are written `?1`, `?2`, as SQLite's are, so a lowering may
//     bind one value twice. ClickHouse binds only bare `?`, in order;
//     runtime/chdrv rewrites the numbered form into that before it sends a
//     statement, repeating a value where its number repeats.
//   - A list — In, NotIn, the roots of a traversal, the parents of a batch
//     load — is ONE bound Array, so a statement has one parameter whatever the
//     list's length.
//   - NULL is opt-in at the server. A LEFT JOIN's missing row, a rolled-up
//     grouping column and an aggregate over no rows answer a type's DEFAULT
//     (0, ”) unless the session sets join_use_nulls, group_by_use_nulls and
//     aggregate_functions_null_for_empty, which runtime/chdrv's DSN does. The
//     text here assumes them.
//   - There are no row locks and no transactions, so nothing is generated
//     that needs either: no ForUpdate, no Take, no LockTables.
//   - There is no RETURNING and no conflict clause.
//
// Output is byte-deterministic: same input, same bytes, always.
package clickhouse

import (
	"strconv"
	"strings"
)

// Ident quotes an identifier. A backslash is an escape inside ClickHouse's
// quotes, so it is doubled along with the quote itself.
func Ident(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

// Placeholder marks where a bound parameter goes inside a fragment. The
// runtime appends the ordinal, so `?` becomes `?3`; see
// runtime.ClickHousePlaceholder.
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

// ExistsSuffix caps an existence probe.
func ExistsSuffix() string { return " LIMIT 1" }

// ExistsPrefix projects nothing: an existence probe answers a boolean.
func ExistsPrefix(table string) string { return "SELECT 1 FROM " + Ident(table) }

// DefaultOrderBy is the ordering used when the caller names none: the primary
// key, which is also the table's sorting key here, so it costs no sort.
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

// frags is the SQL for each operator, split where its placeholder goes: A,
// then the ordinal the runtime appends, then B. An operator absent from this
// table is one ClickHouse cannot express as storm means it, and asking for it
// is a generation error rather than a silently dropped predicate.
var frags = map[string]struct{ a, b string }{
	"Eq":    {" = " + Placeholder, ""},
	"NotEq": {" <> " + Placeholder, ""},
	"Gt":    {" > " + Placeholder, ""},
	"Gte":   {" >= " + Placeholder, ""},
	"Lt":    {" < " + Placeholder, ""},
	"Lte":   {" <= " + Placeholder, ""},
	// LIKE is case-sensitive and a backslash escapes, as PostgreSQL's
	// default is.
	"Like":  {" LIKE " + Placeholder, ""},
	"ILike": {" ILIKE " + Placeholder, ""},
	// lowerUTF8, not lower: ClickHouse's lower folds ASCII only.
	"EqLower": {") = lowerUTF8(" + Placeholder, ")"},
	// jsonb key tests over the bound Array of keys. A document that is not an
	// object has no keys.
	"HasAnyKey": {"(JSONType(coalesce(" + keyHolder + ", '')) = 'Object' AND arrayExists(" +
		"\"_storm_k\" -> JSONHas(coalesce(" + keyHolder + ", ''), \"_storm_k\"), " + Placeholder, "))"},
	"HasAllKeys": {"(JSONType(coalesce(" + keyHolder + ", '')) = 'Object' AND arrayAll(" +
		"\"_storm_k\" -> JSONHas(coalesce(" + keyHolder + ", ''), \"_storm_k\"), " + Placeholder, "))"},
	// The document's text against every pattern in one bound Array.
	"JSONTextLikeAny": {"arrayExists(\"_storm_p\" -> coalesce(" + keyHolder + ", '') LIKE \"_storm_p\", " +
		Placeholder, ")"},
	"JSONIsEmpty": {", '') IN ('', 'null', '[]', '{}')", ""},
	"NullOrEmpty": {", '') = ''", ""},
	"IsNull":      {" IS NULL", ""},
	"IsNotNull":   {" IS NOT NULL", ""},
	// Literal prefix, suffix and substring tests: ClickHouse has them as
	// functions, so nothing in the bound value needs escaping.
	"TextHasPrefix": {"startsWith(" + keyHolder + ", " + Placeholder, ")"},
	"TextHasSuffix": {"endsWith(" + keyHolder + ", " + Placeholder, ")"},
	"TextContains":  {"(position(" + keyHolder + ", " + Placeholder, ") > 0)"},
	// A list is one bound Array.
	"In":    {" IN " + Placeholder, ""},
	"NotIn": {" NOT IN " + Placeholder, ""},
}

// keyHolder stands for the column where a fragment needs it somewhere other
// than at its start. Frag substitutes it.
const keyHolder = "\x00col\x00"

// prefixes wrap the IDENTIFIER for operators whose left side is an expression
// rather than the bare column.
var prefixes = map[string]string{
	"EqLower":     "lowerUTF8(",
	"JSONIsEmpty": "coalesce(",
	"NullOrEmpty": "coalesce(",
}

// Frag lowers one operator applied to one already-quoted identifier. ok is
// false when this back end has no lowering for the operator.
func Frag(op, ident string) (a, b string, ok bool) {
	f, ok := frags[op]
	if !ok {
		switch op {
		case "JSONContains", "JSONContainedBy":
			a, b = containsFrags(ident, op == "JSONContainedBy")
			return a, b, true
		}
		return "", "", false
	}
	if strings.Contains(f.a, keyHolder) || strings.Contains(f.b, keyHolder) {
		return strings.ReplaceAll(f.a, keyHolder, ident), strings.ReplaceAll(f.b, keyHolder, ident), true
	}
	return prefixes[op] + ident + f.a, f.b, true
}

// jsonb containment, @> and <@, which ClickHouse has no operator for.
//
// Rebuilt from its definition over the document's JSON text, as SQLite's is:
// an object contains another when every key of the other is present and its
// value is contained; an array contains another when every element of the
// other is contained in some element of it; a scalar contains only an equal
// scalar, and at the top level an array contains a scalar it has as an
// element. Scalars compare as values — a string's characters, a number's
// value, whatever its spelling — not as text.
//
// The bound document is wrapped in a one-element Array and named by a lambda,
// so the statement binds it once however often the test reads it. Nesting is
// followed to containmentDepth levels; below that, values compare whole.

// containmentDepth is how deep containment is followed.
const containmentDepth = 3

func containsFrags(col string, by bool) (a, b string) {
	const p = `"_storm_j"`
	x, y := col, p
	if by {
		x, y = p, col
	}
	n := 0
	return "arrayExists(" + p + " -> " + contains("coalesce("+x+", '')", "coalesce("+y+", '')", 0, &n) +
		", [" + Placeholder, "])"
}

func contains(a, b string, depth int, n *int) string {
	if depth == containmentDepth {
		return jsonEq(a, b)
	}
	*n++
	k := `"_storm_k` + strconv.Itoa(*n) + `"`
	e := `"_storm_e` + strconv.Itoa(*n) + `"`
	f := `"_storm_f` + strconv.Itoa(*n) + `"`
	object := "(JSONType(" + a + ") = 'Object' AND arrayAll(" + k + " -> JSONHas(" + a + ", " + k + ") AND " +
		contains("JSONExtractRaw("+a+", "+k+")", "JSONExtractRaw("+b+", "+k+")", depth+1, n) +
		", JSONExtractKeys(" + b + ")))"
	array := "(JSONType(" + a + ") = 'Array' AND arrayAll(" + e + " -> arrayExists(" + f + " -> " +
		contains(f, e, depth+1, n) + ", JSONExtractArrayRaw(" + a + ")), JSONExtractArrayRaw(" + b + ")))"
	scalar := jsonEq(a, b)
	if depth == 0 {
		scalar = "(" + scalar + " OR (JSONType(" + a + ") = 'Array' AND arrayExists(" + f + " -> " +
			jsonEq(f, b) + ", JSONExtractArrayRaw(" + a + "))))"
	}
	return "multiIf(JSONType(" + b + ") = 'Object', " + object + ", JSONType(" + b + ") = 'Array', " + array +
		", " + scalar + ")"
}

// jsonEq compares two JSON values as values: numbers by value, strings by
// their characters, and anything else by its canonical text.
func jsonEq(a, b string) string {
	num := "JSONType(" + a + ") IN ('Int64', 'UInt64', 'Double')"
	numB := "JSONType(" + b + ") IN ('Int64', 'UInt64', 'Double')"
	return "multiIf(" + num + " AND " + numB + ", JSONExtractFloat(" + a + ") = JSONExtractFloat(" + b + "), " +
		"JSONType(" + a + ") = 'String' AND JSONType(" + b + ") = 'String', JSONExtractString(" + a +
		") = JSONExtractString(" + b + "), " +
		"JSONType(" + a + ") = JSONType(" + b + ") AND JSONType(" + a + ") IN ('Bool', 'Null'), " +
		"JSONExtractRaw(" + a + ") = JSONExtractRaw(" + b + "), " +
		"JSONType(" + a + ") = JSONType(" + b + ") AND JSONType(" + a + ") IN ('Object', 'Array'), " +
		"JSONExtractRaw(" + a + ") = JSONExtractRaw(" + b + "), false)"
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

// OrderTerm lowers one ordering term.
//
// ClickHouse puts NULLs LAST for both directions by default, where PostgreSQL
// puts them last ascending and FIRST descending. So a descending term spells
// NULLS FIRST, and the result orders as it would on PostgreSQL.
func OrderTerm(dir int, ident string) string {
	switch dir {
	case dirDesc:
		return ident + " DESC NULLS FIRST"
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

// Row comparison: ClickHouse compares tuples lexicographically.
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

// existsAlias is the inner table's alias in a correlated probe, always set so
// a self-referential relation does not capture the outer table.
const existsAlias = "_storm_e"

// ExistsFrag lowers "a related row exists". ClickHouse 26.8 plans a
// correlated EXISTS.
func ExistsFrag(childTable, childFK, parentTable, parentPK string, childLive Live) string {
	return "EXISTS (SELECT 1 FROM " + Ident(childTable) + " AS " + Ident(existsAlias) +
		" WHERE " + Ident(existsAlias) + "." + Ident(childFK) +
		" = " + Ident(parentTable) + "." + Ident(parentPK) +
		aliasLive(childLive) + ")"
}

func aliasLive(l Live) string {
	if l.Empty() {
		return ""
	}
	return " AND " + string(LiveFor(existsAlias, liveCol(l)))
}

// NotExistsFrag lowers "no related row exists".
func NotExistsFrag(childTable, childFK, parentTable, parentPK string, childLive Live) string {
	return "NOT " + ExistsFrag(childTable, childFK, parentTable, parentPK, childLive)
}

// ExistsOpen is ExistsFrag without its closing paren.
func ExistsOpen(childTable, childFK, parentTable, parentPK string, childLive Live) string {
	f := ExistsFrag(childTable, childFK, parentTable, parentPK, childLive)
	return f[:len(f)-1]
}

// ExistsOnOpen is ExistsOpen correlated on several column pairs.
func ExistsOnOpen(childTable string, childCols []string, parentTable string, parentCols []string, childLive Live) string {
	s := "EXISTS (SELECT 1 FROM " + Ident(childTable) + " AS " + Ident(existsAlias) + " WHERE "
	for i, c := range childCols {
		if i > 0 {
			s += " AND "
		}
		s += Ident(existsAlias) + "." + Ident(c) + " = " + Ident(parentTable) + "." + Ident(parentCols[i])
	}
	return s + aliasLive(childLive)
}

// NotExistsOnOpen is ExistsOnOpen negated.
func NotExistsOnOpen(childTable string, childCols []string, parentTable string, parentCols []string, childLive Live) string {
	return "NOT " + ExistsOnOpen(childTable, childCols, parentTable, parentCols, childLive)
}

// NotExistsOpen is ExistsOpen negated.
func NotExistsOpen(childTable, childFK, parentTable, parentPK string, childLive Live) string {
	return "NOT " + ExistsOpen(childTable, childFK, parentTable, parentPK, childLive)
}
