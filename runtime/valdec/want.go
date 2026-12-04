// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package valdec

import (
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"

	"github.com/gsoultan/storm/v2/runtime"
)

// The Want checks run before a generated scanner reads a column whose decoder
// cannot fail: Int8, Float8, Bool, UUID and text. Those decoders turn
// anything they cannot read into a zero — a NULL where the model says NOT
// NULL, "abc" in an integer column (SQLite stores what it is given), a
// fractional number where the model says integer — and a zero is a plausible
// value that nothing downstream can tell from a real one. The byte families
// refuse the same drift with runtime.ErrShape; these are that refusal for the
// value family, and their errors wrap it.
//
// notNull is the column's declaration: a nil is refused only where the model
// says it cannot occur.

// WantInt reports a value Int8, Int4 or Int2 would not read as the integer
// it holds: not an integer, or past what bits (64, 32 or 16) can carry, which
// the narrower decoders would silently truncate.
func WantInt(v any, bits int, notNull bool, column, typ string) error {
	var n int64
	switch x := v.(type) {
	case nil:
		return wantNull(notNull, column, typ)
	case int64:
		n = x
	case float64:
		if x != math.Trunc(x) || math.IsInf(x, 0) || math.Abs(x) >= 1<<63 {
			return shapeErr(column, typ, v)
		}
		n = int64(x)
	case string, []byte:
		var s string
		if b, ok := x.([]byte); ok {
			s = string(b)
		} else {
			s = x.(string)
		}
		p, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return shapeErr(column, typ, v)
		}
		n = p
	default:
		return shapeErr(column, typ, v)
	}
	if bits < 64 && (n < -1<<(bits-1) || n >= 1<<(bits-1)) {
		return shapeErr(column, typ, v)
	}
	return nil
}

// WantFloat reports a value Float8 would not read as a number.
func WantFloat(v any, notNull bool, column, typ string) error {
	switch x := v.(type) {
	case nil:
		return wantNull(notNull, column, typ)
	case float64, float32, int64:
		return nil
	case string:
		if _, err := strconv.ParseFloat(x, 64); err == nil {
			return nil
		}
	case []byte:
		if _, err := strconv.ParseFloat(string(x), 64); err == nil {
			return nil
		}
	}
	return shapeErr(column, typ, v)
}

// WantBool reports a value Bool would not read as the truth value it holds:
// Bool answers false for anything it does not recognise as true.
func WantBool(v any, notNull bool, column, typ string) error {
	switch x := v.(type) {
	case nil:
		return wantNull(notNull, column, typ)
	case bool, int64:
		return nil
	case string:
		if boolText(x) {
			return nil
		}
	case []byte:
		if boolText(string(x)) {
			return nil
		}
	}
	return shapeErr(column, typ, v)
}

func boolText(s string) bool {
	switch s {
	case "1", "t", "T", "true", "TRUE", "Y", "y",
		"0", "f", "F", "false", "FALSE", "N", "n":
		return true
	}
	return false
}

// WantUUID reports a value UUID would not read as a 16-byte key: it copies
// what it is given into the array, so a short value became a key padded with
// zeros.
func WantUUID(v any, notNull bool, column, typ string) error {
	switch x := v.(type) {
	case nil:
		return wantNull(notNull, column, typ)
	case []byte:
		if len(x) == 16 {
			return nil
		}
	case string:
		if len(x) == 16 {
			return nil
		}
	}
	return shapeErr(column, typ, v)
}

// WantText reports a NULL in a NOT NULL text column, which Str reads as "".
// Any other value has a text form.
func WantText(v any, notNull bool, column, typ string) error {
	if v == nil {
		return wantNull(notNull, column, typ)
	}
	return nil
}

func wantNull(notNull bool, column, typ string) error {
	if notNull {
		return shapeErr(column, typ, nil)
	}
	return nil
}

func shapeErr(column, typ string, v any) error {
	return fmt.Errorf("%w: column %s arrived as %s where the model declares %s — "+
		"the database has drifted from the model; run 'storm verify'",
		runtime.ErrShape, column, describe(v), typ)
}

// describe names a value for an error message, briefly: text is cut short
// rather than copied whole into a log line.
func describe(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case int64:
		return "the integer " + strconv.FormatInt(x, 10)
	case float64:
		return "the number " + strconv.FormatFloat(x, 'g', -1, 64)
	case float32:
		return "the number " + strconv.FormatFloat(float64(x), 'g', -1, 32)
	case bool:
		return "the boolean " + strconv.FormatBool(x)
	case string:
		return "the text " + strconv.Quote(clip(x))
	case []byte:
		return strconv.Itoa(len(x)) + " byte(s)"
	}
	return "a value of an unexpected type"
}

// clip shortens s to at most 40 bytes without splitting a character.
func clip(s string) string {
	if len(s) <= 40 {
		return s
	}
	i := 40
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + "…"
}
