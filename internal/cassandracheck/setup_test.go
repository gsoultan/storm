// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package cassandracheck runs storm's Cassandra target against a real
// Cassandra (or ScyllaDB), named by STORM_CQL_DSN:
//
//	docker run -d -p 9042:9042 cassandra:5.0
//	STORM_CQL_DSN=cassandra://localhost:9042 go test ./...
//
// Without it every test skips, and scripts/check/cassandra.sh counts passes
// rather than trusting the word ok.
package cassandracheck

import (
	"os"
	"testing"

	// What the generated packages import, so the module requires it.
	_ "github.com/gsoultan/caduceus/cassandra"
	_ "github.com/gsoultan/storm/v2"
	_ "github.com/gsoultan/storm/v2/codegen"
	_ "github.com/gsoultan/storm/v2/compile/cqlddl"
	_ "github.com/gsoultan/storm/v2/runtime/caduceusdrv/cqldrv"
	_ "modernc.org/sqlite"
)

// needCassandra skips a test with no server to run against.
func needCassandra(t *testing.T) {
	t.Helper()
	if os.Getenv("STORM_CQL_DSN") == "" {
		t.Skip("STORM_CQL_DSN unset")
	}
}
