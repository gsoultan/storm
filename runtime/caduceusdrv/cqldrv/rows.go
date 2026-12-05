// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

import "github.com/gsoultan/storm/v2/runtime"

// rows is a result held whole: it was filtered, ordered and cut here.
type rows struct {
	vals [][]any
	i    int
}

var _ runtime.ValueRows = (*rows)(nil)

func (r *rows) Next() bool {
	if r.i >= len(r.vals) {
		return false
	}
	r.i++
	return true
}

// RawValues is nil: the row is decoded, as on SQLite.
func (*rows) RawValues() [][]byte { return nil }

// Values is the current row.
func (r *rows) Values() []any { return r.vals[r.i-1] }

func (*rows) Close() {}

func (*rows) Err() error { return nil }
