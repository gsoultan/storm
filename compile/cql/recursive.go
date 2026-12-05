// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cql

import "strings"

// Ascend is the direction of a traversal up a self-reference, to the
// ancestors (compile/pgsql's Ascend); any other is down, to the descendants.
const Ascend = 1

// Recursive is a self-reference's traversal, which cqldrv answers one level
// per read: `SELECT <cols> FROM "t" WHERE "key" IN ?1 [AND live]
// DESCEND|ASCEND "parent" DEPTH ?2`. The roots are depth 1; a row already on
// the path that reached it is not followed again, as PostgreSQL's path array
// guards a cycle.
func Recursive(table string, cols []string, key, parent, _ string, dir int, live string) string {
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
		b.WriteString(" AND " + live)
	}
	if dir == Ascend {
		b.WriteString(" ASCEND ")
	} else {
		b.WriteString(" DESCEND ")
	}
	b.WriteString(Ident(parent) + " DEPTH " + Placeholder + "2")
	return b.String()
}
