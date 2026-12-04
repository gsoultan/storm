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

// crdbFiles generates models for CockroachDB as a context package and joins
// every file, for the assertions below that only care whether a construct is
// there.
func crdbFiles(t *testing.T, models ...any) (string, error) {
	t.Helper()
	s, err := storm.Build(models...)
	if err != nil {
		t.Fatal(err)
	}
	files, err := codegen.Package(s, codegen.PackageOptions{
		Dir: t.TempDir(), Import: "github.com/gsoultan/storm/v2", Dialect: codegen.DialectCockroach,
		Package: "store", PackageImport: "example.com/store",
	})
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, src := range files {
		b.Write(src)
	}
	return b.String(), nil
}

// What CockroachDB cannot do faithfully is not generated, so calling it is a
// compile error at the call site rather than a statement that answers a
// different question at run time.
func TestCockroachOmitsWhatItCannotHonour(t *testing.T) {
	src, err := crdbFiles(t, &tkJob{})
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{
		// SKIP LOCKED is applied after the read's limit here, so a capped
		// skip-locked read returns nothing instead of the next free row.
		"func (q Query) ForUpdateSkipLocked()",
		"func (q Query) ForShareSkipLocked()",
		// Take is that queue claim.
		"func (q Query) Take(",
		// No ctid.
		"ctid",
		// No LOCK TABLE.
		"func LockTables(",
	} {
		if strings.Contains(src, absent) {
			t.Errorf("the CockroachDB package has %q", absent)
		}
	}
	for _, present := range []string{
		"func (q Query) ForUpdate()",
		"func (q Query) ForUpdateNoWait()",
		"func (q Query) ForShare()",
		// The bounded purge, by key.
		"func (q Query) HardDeleteBatch(",
		"` WHERE \"id\" IN (SELECT \"id\" FROM \"tk_jobs\"`",
		// lock_timeout is a setting CockroachDB has.
		"func LockTimeout(",
	} {
		if !strings.Contains(src, present) {
			t.Errorf("the CockroachDB package lacks %q", present)
		}
	}
}

// PostgreSQL keeps all of it: the omissions are CockroachDB's alone.
func TestPostgresKeepsWhatCockroachOmits(t *testing.T) {
	s, err := storm.Build(&tkJob{})
	if err != nil {
		t.Fatal(err)
	}
	files, err := codegen.Package(s, codegen.PackageOptions{
		Dir: t.TempDir(), Import: "github.com/gsoultan/storm/v2",
		Package: "store", PackageImport: "example.com/store",
	})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, src := range files {
		b.Write(src)
	}
	for _, want := range []string{"func (q Query) ForUpdateSkipLocked()", "func (q Query) Take(", "ctid"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the PostgreSQL package lost %q", want)
		}
	}
}

// A grouping set has no CockroachDB form, and an aggregation declaring one is
// refused at generate time naming why.
func TestCockroachRefusesGroupingSets(t *testing.T) {
	_, err := crdbFiles(t, &xCustomer{}, &xOrder{})
	if err == nil {
		t.Fatal("a ROLLUP was generated for CockroachDB")
	}
	if !strings.Contains(err.Error(), "GROUPING SETS") {
		t.Errorf("the refusal does not name the construct: %v", err)
	}
}

func TestCockroachDialectName(t *testing.T) {
	if got := codegen.DialectCockroach.String(); got != "cockroach" {
		t.Errorf("String() = %q", got)
	}
}
