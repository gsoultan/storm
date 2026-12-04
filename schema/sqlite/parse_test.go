// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package schemasqlite

import (
	"slices"
	"testing"
)

// parseIndex found " ON " in strings.ToUpper(sql) and sliced sql at that
// offset. ToUpper does not keep byte offsets — invalid UTF-8 becomes a 3-byte
// U+FFFD, and some letters change width — so a name like these in
// sqlite_master panicked the migration that read it.
func TestParseIndexKeepsOffsetsWithNonASCIINames(t *testing.T) {
	for _, sql := range []string{
		"00000000000\xdb\xdb\xdb00 ON 0", // found by fuzzing
		`CREATE INDEX "ix_\xff\xfe" ON "t" ("a", "b") WHERE a > 0`,
		`CREATE INDEX "ɐɐɐɐ" ON "t" ("a", "b") WHERE a > 0`, // ɐ upper-cases to 3 bytes
	} {
		keys, where := parseIndex(sql) // must not panic
		if sql[0] == 'C' && (!slices.Equal(keys, []string{`"a"`, `"b"`}) || where != "a > 0") {
			t.Errorf("parseIndex(%q) = %q, %q", sql, keys, where)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(`CREATE TABLE "t" ("id" INTEGER PRIMARY KEY AUTOINCREMENT, "n" TEXT NOT NULL DEFAULT ('x') ` +
		`CHECK (n <> ''), CONSTRAINT "fk" FOREIGN KEY ("n") REFERENCES "u" ("id") DEFERRABLE INITIALLY DEFERRED, UNIQUE ("n"))`)
	f.Add(`CREATE INDEX "i" ON "t" ("a" COLLATE NOCASE DESC, (lower(b)) ASC) WHERE a > 0`)
	f.Add("00000000000\xdb\xdb\xdb00 ON 0")
	f.Fuzz(func(t *testing.T, s string) {
		parseTable(s)
		parseIndex(s)
		keyExpr(s)
		typeOf(s)
		defaultOf(s)
	})
}
