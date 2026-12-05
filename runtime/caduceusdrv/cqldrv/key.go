// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

// key is a unique key or a foreign key of a table, as compile/cqlddl recorded
// it.
type key struct {
	name  string
	table *table
	cols  []int // the key's columns, in table
	// A unique key: live is the soft-delete column the key holds among live
	// rows only, or -1; nnd says NULLs are not distinct.
	live int
	nnd  bool
	// A foreign key: the table and columns it references, and its ON DELETE
	// action.
	ref     *table
	refCols []int
	del     string
}

// values are row's values in the key's columns, and whether the key takes
// part: a key with a NULL in it constrains nothing, unless NULLs are not
// distinct.
func (k *key) values(row []any) ([]any, bool) {
	vs := make([]any, len(k.cols))
	for i, c := range k.cols {
		vs[i] = row[c]
		if vs[i] == nil && !k.nnd {
			return nil, false
		}
	}
	if k.live >= 0 && row[k.live] != nil {
		return nil, false
	}
	return vs, true
}
