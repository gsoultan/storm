// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package valdec

import (
	"errors"
	"testing"

	"github.com/gsoultan/storm/v2/runtime"
)

// Int8, Bool, UUID and Str read what they cannot decode as a zero: "abc" in
// an integer column was 0, NULL in a NOT NULL one was 0 or "", 3.5 was 3.
// The Want checks a generated scanner runs first turn each into ErrShape.
func TestWantRefusesWhatTheDecoderWouldZero(t *testing.T) {
	bad := []struct {
		name string
		err  error
	}{
		{"int NULL in NOT NULL", WantInt(nil, 64, true, "n", "bigint")},
		{"int text", WantInt("abc", 64, true, "n", "bigint")},
		{"int fraction", WantInt(3.5, 64, true, "n", "bigint")},
		{"int4 overflow", WantInt(int64(1)<<40, 32, true, "n", "integer")},
		{"int2 overflow as text", WantInt("40000", 16, false, "n", "smallint")},
		{"float text", WantFloat("x", false, "f", "double precision")},
		{"bool other text", WantBool("maybe", true, "b", "boolean")},
		{"bool NULL in NOT NULL", WantBool(nil, true, "b", "boolean")},
		{"uuid short", WantUUID([]byte{1, 2, 3}, true, "id", "uuid")},
		{"text NULL in NOT NULL", WantText(nil, true, "s", "text")},
	}
	for _, b := range bad {
		if !errors.Is(b.err, runtime.ErrShape) {
			t.Errorf("%s: %v, want ErrShape", b.name, b.err)
		}
	}
	good := []struct {
		name string
		err  error
	}{
		{"int", WantInt(int64(7), 64, true, "n", "bigint")},
		{"int as Oracle text", WantInt("-42", 32, true, "n", "integer")},
		{"int as whole float", WantInt(float64(9), 64, true, "n", "bigint")},
		{"int2 edge", WantInt(int64(-32768), 16, true, "n", "smallint")},
		{"nullable int NULL", WantInt(nil, 64, false, "n", "bigint")},
		{"float int", WantFloat(int64(2), true, "f", "real")},
		{"float text", WantFloat("1.5e3", true, "f", "real")},
		{"bool int", WantBool(int64(0), true, "b", "boolean")},
		{"bool Oracle text", WantBool("0", true, "b", "boolean")},
		{"uuid", WantUUID(make([]byte, 16), true, "id", "uuid")},
		{"nullable text NULL", WantText(nil, false, "s", "text")},
		{"text", WantText("", true, "s", "text")},
	}
	for _, g := range good {
		if g.err != nil {
			t.Errorf("%s: %v, want nil", g.name, g.err)
		}
	}
}
