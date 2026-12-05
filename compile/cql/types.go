// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cql

import "github.com/gsoultan/storm/v2/schema"

// ColumnType is the CQL type a column is stored as. A value storm binds as
// text — a time, a date, a document, an enum label — is
// stored as that text: fixed-width where order matters, so the server's order
// and the client's agree.
func ColumnType(c *schema.Column) string {
	if c.Type.Enum || c.Type.Array {
		return "text"
	}
	switch c.Type.Name {
	case schema.TypeUUID:
		return "uuid"
	case schema.TypeBool:
		return "boolean"
	case schema.TypeInt2:
		return "smallint"
	case schema.TypeInt4:
		return "int"
	case schema.TypeInt8:
		return "bigint"
	case schema.TypeFloat4, schema.TypeFloat8, schema.TypeNumeric:
		// A numeric is held to fifteen significant digits, as SQLite holds it,
		// and compile/cqlddl refuses one declared wider.
		return "double"
	case schema.TypeBytea:
		return "blob"
	}
	return "text"
}
