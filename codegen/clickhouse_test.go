// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package codegen_test

import (
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
)

func chFiles(t *testing.T, models ...any) string {
	t.Helper()
	s, err := storm.Build(models...)
	if err != nil {
		t.Fatal(err)
	}
	files, err := codegen.Package(s, codegen.PackageOptions{
		Dir: t.TempDir(), Import: "github.com/gsoultan/storm/v2", Dialect: codegen.DialectClickHouse,
		Package: "store", PackageImport: "example.com/store",
	})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, src := range files {
		b.Write(src)
	}
	return b.String()
}

func TestClickHouseDialectName(t *testing.T) {
	if codegen.DialectClickHouse.String() != "clickhouse" {
		t.Error(codegen.DialectClickHouse.String())
	}
}

// ClickHouse has no row locks, no transactions to hold one in, no RETURNING
// and no ON CONFLICT, so none of what rests on them is generated: calling it
// is a compile error, not a statement that answers a different question.
func TestClickHouseOmitsWhatItCannotHonour(t *testing.T) {
	src := chFiles(t, &tkJob{})
	for _, absent := range []string{
		"func (q Query) ForUpdate()",
		"func (q Query) ForShare()",
		"func (q Query) ForUpdateSkipLocked()",
		"func (q Query) Take(",
		"func LockTables(",
		"` RETURNING",
		"ON CONFLICT",
		"FOR UPDATE",
	} {
		if strings.Contains(src, absent) {
			t.Errorf("the ClickHouse package has %q", absent)
		}
	}
	for _, present := range []string{
		"runtime.ClickHousePlaceholder",
		"func (q Query) HardDeleteBatch(",
	} {
		if !strings.Contains(src, present) {
			t.Errorf("the ClickHouse package lacks %q", present)
		}
	}
}
