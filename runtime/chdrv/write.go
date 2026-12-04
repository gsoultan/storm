// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chdrv

import "strings"

// write is a lightweight UPDATE or DELETE taken apart: the statement to run,
// and the count of the rows it will change.
type write struct {
	stmt, count string
	// table is the statement's table as written, quoted; where is its own
	// " WHERE …", or "" for every row; del says it is a DELETE.
	table, where string
	del          bool
	// skip is how many bare `?` precede the WHERE. A statement written with
	// numbered parameters names each by its number, so the count binds the
	// same arguments; one written with bare `?` binds in order, so the
	// count, which has no SET, binds the arguments after these.
	skip int
}

// splitWrite recognises the two statements whose count ClickHouse does not
// report, as compile/clickhouse spells them, and derives the count of the
// rows each selects: the same table, the same WHERE. A write with no WHERE —
// every row — is given `WHERE 1`, which ClickHouse requires of both.
//
// Only the statement's own WHERE is read: one inside parentheses or quotes
// belongs to a subquery or a literal.
func splitWrite(q string) (write, bool) {
	var (
		table, rest string
		del         bool
	)
	switch {
	case strings.HasPrefix(q, "UPDATE "):
		set := topLevel(q, " SET ", len("UPDATE "))
		if set < 0 {
			return write{}, false
		}
		table = q[len("UPDATE "):set]
		rest = q[set:]
	case strings.HasPrefix(q, "DELETE FROM "):
		del = true
		rest = q[len("DELETE FROM "):]
		end := topLevel(rest, " WHERE ", 0)
		if end < 0 {
			end = len(rest)
		}
		table, rest = rest[:end], rest[end:]
	default:
		return write{}, false
	}
	where := topLevel(rest, " WHERE ", 0)
	if where < 0 {
		return write{stmt: q + " WHERE 1", count: "SELECT count() FROM " + table, skip: bare(q),
			table: table, del: del}, true
	}
	return write{stmt: q, count: "SELECT count() FROM " + table + rest[where:],
		skip: bare(q[:len(q)-len(rest)+where]), table: table, where: rest[where:], del: del}, true
}

// bare counts the bare `?` in s outside quotes; a numbered one is not
// counted.
func bare(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'', '"', '`':
			i = closeQuote(s, i) - 1
		case '?':
			if i+1 >= len(s) || s[i+1] < '0' || s[i+1] > '9' {
				n++
			}
		}
	}
	return n
}

// topLevel is the index of sep in s at or after from, outside parentheses and
// quotes, or -1.
func topLevel(s, sep string, from int) int {
	depth := 0
	for i := from; i < len(s); i++ {
		switch s[i] {
		case '\'', '"', '`':
			i = closeQuote(s, i) - 1
		case '(':
			depth++
		case ')':
			depth--
		default:
			if depth == 0 && strings.HasPrefix(s[i:], sep) {
				return i
			}
		}
	}
	return -1
}
