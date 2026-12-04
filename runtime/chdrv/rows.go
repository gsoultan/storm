// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chdrv

import (
	"database/sql"
	"encoding/hex"
	"strings"
	"time"

	"github.com/gsoultan/storm/v2/runtime"
)

// rows hands each row over as runtime.ValueRows, every value in a shape
// runtime/valdec reads: int64, float64, bool, []byte, string, time.Time or
// nil. A uuid arrives from the driver as its text and is turned back into
// its 16 bytes; the column's declared type, read once per statement, says
// which columns those are.
type rows struct {
	r    *sql.Rows
	uuid []bool
	vals []any
	ptrs []any
	err  error
}

func newRows(r *sql.Rows) (*rows, error) {
	types, err := r.ColumnTypes()
	if err != nil {
		r.Close()
		return nil, err
	}
	x := &rows{r: r, uuid: make([]bool, len(types)), vals: make([]any, len(types)), ptrs: make([]any, len(types))}
	for i, t := range types {
		x.uuid[i] = isUUID(t.DatabaseTypeName())
		x.ptrs[i] = &x.vals[i]
	}
	return x, nil
}

func isUUID(typ string) bool {
	return typ == "UUID" || typ == "Nullable(UUID)"
}

func (x *rows) Next() bool {
	if x.err != nil || !x.r.Next() {
		return false
	}
	if err := x.r.Scan(x.ptrs...); err != nil {
		x.err = err
		return false
	}
	for i, v := range x.vals {
		x.vals[i] = normal(v, x.uuid[i])
	}
	return true
}

// normal is one value in valdec's shapes.
func normal(v any, uuid bool) any {
	switch x := v.(type) {
	case nil, int64, float64, bool, []byte:
		return v
	case time.Time:
		if x.Equal(ZeroInstant) {
			return time.Time{}
		}
		return x
	case string:
		if uuid {
			if b, ok := parseUUID(x); ok {
				return b
			}
		}
		return x
	case [16]byte:
		return append([]byte(nil), x[:]...)
	case int8:
		return int64(x)
	case int16:
		return int64(x)
	case int32:
		return int64(x)
	case int:
		return int64(x)
	case uint8:
		return int64(x)
	case uint16:
		return int64(x)
	case uint32:
		return int64(x)
	case uint64:
		return int64(x)
	case float32:
		return float64(x)
	}
	return v
}

func parseUUID(s string) ([]byte, bool) {
	h := strings.ReplaceAll(s, "-", "")
	if len(h) != 32 {
		return nil, false
	}
	b, err := hex.DecodeString(h)
	return b, err == nil
}

func (*rows) RawValues() [][]byte { return nil }

func (x *rows) Values() []any { return x.vals }

var _ runtime.ValueRows = (*rows)(nil)

func (x *rows) Close() { _ = x.r.Close() }

func (x *rows) Err() error {
	if x.err != nil {
		return x.err
	}
	return x.r.Err()
}
