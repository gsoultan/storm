// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package clickhouse

import "strings"

// Traversal of a self-referential relation: WITH RECURSIVE, as PostgreSQL's.
//
//   - The ROOTS arrive as one bound Array, `?1`.
//   - The cycle guard is an Array of the keys already visited, as PostgreSQL's
//     is: a row whose key is already on its path is not walked again. It has
//     no width, so no depth is beyond it.
//   - The depth cap is `?2`, as everywhere.

// Directions of a traversal.
const (
	Descend = iota // children of the given roots
	Ascend         // ancestors of the given rows
)

// Recursive is the traversal's statement.
func Recursive(table string, cols []string, key, parent string, dir int, live Live) string {
	var b strings.Builder
	t := Ident(recursiveAlias)
	c := Ident(recursiveChild)

	b.WriteString("WITH RECURSIVE ")
	b.WriteString(t)
	b.WriteString(" AS (SELECT ")
	writeIdents(&b, cols)
	b.WriteString(", toInt64(1) AS ")
	b.WriteString(Ident(depthAlias))
	b.WriteString(", [")
	b.WriteString(Ident(key))
	b.WriteString("] AS ")
	b.WriteString(Ident(pathAlias))
	b.WriteString(" FROM ")
	b.WriteString(Ident(table))
	b.WriteString(" WHERE ")
	b.WriteString(Ident(key))
	b.WriteString(" IN ")
	b.WriteString(Placeholder)
	b.WriteString("1")
	live.AndInto(&b, true)
	b.WriteString(" UNION ALL SELECT ")
	for i, col := range cols {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(c + "." + Ident(col))
	}
	b.WriteString(", " + t + "." + Ident(depthAlias) + " + 1, arrayPushBack(" +
		t + "." + Ident(pathAlias) + ", " + c + "." + Ident(key) + ") FROM ")
	b.WriteString(Ident(table))
	b.WriteString(" AS ")
	b.WriteString(c)
	b.WriteString(" JOIN ")
	b.WriteString(t)
	b.WriteString(" ON ")
	if dir == Ascend {
		b.WriteString(t + "." + Ident(parent) + " = " + c + "." + Ident(key))
	} else {
		b.WriteString(c + "." + Ident(parent) + " = " + t + "." + Ident(key))
	}
	b.WriteString(" WHERE " + t + "." + Ident(depthAlias) + " < " + Placeholder + "2")
	if !live.Empty() {
		b.WriteString(" AND ")
		b.WriteString(string(LiveFor(recursiveChild, liveCol(live))))
	}
	b.WriteString(" AND NOT has(" + t + "." + Ident(pathAlias) + ", " + c + "." + Ident(key) + ")) SELECT ")
	writeIdents(&b, cols)
	b.WriteString(" FROM ")
	b.WriteString(t)
	return b.String()
}

const (
	recursiveAlias = "_storm_r"
	recursiveChild = "_storm_rc"
	depthAlias     = "_storm_d"
	pathAlias      = "_storm_path"
)

// liveCol recovers the soft-delete column a Live predicate tests.
func liveCol(l Live) string {
	s := string(l)
	i := strings.Index(s, " IS NULL")
	if i < 0 {
		return ""
	}
	s = s[:i]
	if j := strings.LastIndex(s, "."); j >= 0 {
		s = s[j+1:]
	}
	return strings.Trim(s, `"`)
}
