// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package codegen_test

import (
	"bytes"
	"testing"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
)

// A Cassandra package IS SQLite's: runtime/caduceusdrv/cqldrv runs it in a
// SQLite mirror, so any byte that differed would be a statement SQLite was
// never tested with.
func TestCassandraGeneratesSQLitesPackage(t *testing.T) {
	if codegen.DialectCassandra.String() != "cassandra" {
		t.Error(codegen.DialectCassandra.String())
	}
	s, err := storm.Build(&tkJob{})
	if err != nil {
		t.Fatal(err)
	}
	gen := func(d codegen.Dialect) map[string][]byte {
		files, err := codegen.Package(s, codegen.PackageOptions{
			Dir: t.TempDir(), Import: "github.com/gsoultan/storm/v2", Dialect: d,
			Package: "store", PackageImport: "example.com/store",
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	lite, cql := gen(codegen.DialectSQLite), gen(codegen.DialectCassandra)
	if len(lite) != len(cql) {
		t.Fatalf("%d files for SQLite, %d for Cassandra", len(lite), len(cql))
	}
	for name, src := range lite {
		if !bytes.Equal(src, cql[name]) {
			t.Errorf("%s differs", name)
		}
	}
}
