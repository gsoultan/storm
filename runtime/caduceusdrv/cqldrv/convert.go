// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

import (
	"fmt"
	"math"
	"strconv"

	"github.com/gsoultan/caduceus/cassandra"
)

// The two directions a value crosses in, by the kind compile/cqlddl stored
// its column as. The mirror holds what SQLite holds — an integer, a float,
// text, a blob — and Cassandra holds the column's own type where it has one.

// toMirror is a value read from Cassandra as SQLite holds it.
func toMirror(kind string, v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case cassandra.UUID:
		return x[:], nil
	case bool:
		if x {
			return int64(1), nil
		}
		return int64(0), nil
	case int8:
		return int64(x), nil
	case int16:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case int64, float64, string, []byte:
		return x, nil
	case float32:
		return float64(x), nil
	}
	return nil, fmt.Errorf("cqldrv: a %s column read back a %T", kind, v)
}

// toStore is a value read from the mirror as its Cassandra column takes it.
func toStore(kind string, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	bad := func() (any, error) { return nil, fmt.Errorf("cqldrv: %T %v cannot be stored as %s", v, v, kind) }
	switch kind {
	case "uuid":
		b, ok := v.([]byte)
		if !ok || len(b) != 16 {
			return bad()
		}
		return cassandra.UUID(b), nil
	case "bool":
		switch x := v.(type) {
		case int64:
			return x != 0, nil
		case bool:
			return x, nil
		case float64:
			return x != 0, nil
		}
	case "smallint", "int", "bigint":
		switch x := v.(type) {
		case int64:
			return x, nil
		case float64:
			if x == math.Trunc(x) && math.Abs(x) < 1<<63 {
				return int64(x), nil
			}
		case bool:
			if x {
				return int64(1), nil
			}
			return int64(0), nil
		}
	case "double":
		switch x := v.(type) {
		case float64:
			return x, nil
		case int64:
			return float64(x), nil
		}
	case "blob":
		switch x := v.(type) {
		case []byte:
			return x, nil
		case string:
			return []byte(x), nil
		}
	case "text":
		switch x := v.(type) {
		case string:
			return x, nil
		case []byte:
			return string(x), nil
		case int64:
			return strconv.FormatInt(x, 10), nil
		case float64:
			return strconv.FormatFloat(x, 'g', -1, 64), nil
		}
	}
	return bad()
}

// same reports whether two stored values are one value: what was loaded,
// against what the mirror now holds converted back.
func same(a, b any) bool {
	switch x := a.(type) {
	case []byte:
		y, ok := b.([]byte)
		return ok && string(x) == string(y)
	case cassandra.UUID:
		y, ok := b.(cassandra.UUID)
		return ok && x == y
	case int16:
		return same(int64(x), b)
	case int32:
		return same(int64(x), b)
	case int8:
		return same(int64(x), b)
	case float32:
		return same(float64(x), b)
	}
	switch y := b.(type) {
	case int16:
		return same(a, int64(y))
	case int32:
		return same(a, int64(y))
	case []byte, cassandra.UUID:
		return false
	}
	return a == b
}
