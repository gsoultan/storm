// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package clickhouse

import (
	"strconv"

	"github.com/gsoultan/storm/v2/schema"
)

// ColumnType is the ClickHouse type a column is stored as, without
// Nullable: compile/chddl wraps it where the column can hold NULL.
//
//   - A timestamp is DateTime64(6, 'UTC'): microseconds, as PostgreSQL keeps,
//     in one zone, so a stored instant reads back the instant written.
//   - A numeric is a Decimal of its declared precision and scale; an
//     unconstrained one is Decimal(38, 10).
//   - text, json, jsonb, an enum and bytea are String: ClickHouse's String is
//     bytes, so a bytea round-trips, and a document is kept as the text it
//     was written as.
//   - A time of day is fixed-width text, 15:04:05.000000, so it orders as it
//     compares.
func ColumnType(c *schema.Column) string {
	t := c.Type
	if t.Enum {
		return "String"
	}
	switch t.Name {
	case schema.TypeBool:
		return "Bool"
	case schema.TypeInt2:
		return "Int16"
	case schema.TypeInt4:
		return "Int32"
	case schema.TypeInt8:
		return "Int64"
	case schema.TypeFloat4:
		return "Float32"
	case schema.TypeFloat8:
		return "Float64"
	case schema.TypeNumeric:
		if t.Precision == 0 {
			return "Decimal(38, 10)"
		}
		return "Decimal(" + strconv.Itoa(t.Precision) + ", " + strconv.Itoa(t.Scale) + ")"
	case schema.TypeUUID:
		return "UUID"
	case schema.TypeTimestamptz, schema.TypeTimestamp:
		return "DateTime64(6, 'UTC')"
	case schema.TypeDate:
		return "Date32"
	}
	return "String"
}
