// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mydrv

// Description is what the server reported about a prepared statement.
type Description struct {
	// Params is how many `?` the server counted, which is the count a call
	// must supply. A `?` inside a string literal is text to the server.
	Params int
	// Columns is the result set's shape; empty for a statement that returns
	// no rows.
	Columns []Column
}
