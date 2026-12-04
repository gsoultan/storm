// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package clickhouse

import "strings"

// TopNWindow is the per-parent capped batch load: every child of the bound
// Array of parents, numbered within its parent in the caller's order, and cut
// at the bound cap. There is no LATERAL, so this is the only form.
func TopNWindow(table string, cols []string, key string, live Live) string {
	var b strings.Builder
	b.WriteString("SELECT ")
	writeIdents(&b, cols)
	b.WriteString(" FROM (SELECT ")
	writeIdents(&b, cols)
	b.WriteString(", row_number() OVER (PARTITION BY ")
	b.WriteString(Ident(key))
	b.WriteString(orderMarker)
	b.WriteString(") AS ")
	b.WriteString(Ident(rowNumberAlias))
	b.WriteString(" FROM ")
	b.WriteString(Ident(table))
	b.WriteString(" WHERE ")
	b.WriteString(Ident(key))
	b.WriteString(" IN ")
	b.WriteString(Placeholder)
	b.WriteString("1")
	live.AndInto(&b, true)
	b.WriteString(") AS ")
	b.WriteString(Ident(subqueryAlias))
	b.WriteString(" WHERE ")
	b.WriteString(Ident(rowNumberAlias))
	b.WriteString(" <= ")
	b.WriteString(Placeholder)
	b.WriteString("2")
	return b.String()
}

// orderMarker is where the caller's ORDER BY is spliced into the window.
const orderMarker = "\x00order\x00"

const (
	rowNumberAlias = "_storm_rn"
	subqueryAlias  = "_storm_t"
)

func writeIdents(b *strings.Builder, cols []string) {
	for i, c := range cols {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(Ident(c))
	}
}
