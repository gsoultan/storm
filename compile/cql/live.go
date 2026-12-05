// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cql

// Live is the predicate that keeps soft-deleted rows out of a read, or "" for
// a table that deletes rows for real.
type Live string

// LiveFor builds the predicate for a table, optionally qualified by the alias
// it is read under. col is the soft-delete column, or "" for none.
func LiveFor(alias, col string) Live {
	if col == "" {
		return ""
	}
	if alias == "" {
		return Live(Ident(col) + " IS NULL")
	}
	return Live(Ident(alias) + "." + Ident(col) + " IS NULL")
}
