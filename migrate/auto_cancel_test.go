// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package migrate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/migrate"
)

// A context that ends inside the migration's transaction, after a step and
// before the COMMIT, stops the COMMIT client-side. caduceus counts the
// transaction settled before it sends the COMMIT, so the deferred rollback
// (sent, besides, on the same dead context) did nothing, and the caller's
// connection came back still inside the migration's transaction: everything
// the caller ran on it afterwards ran in a transaction nobody would commit.
func TestAuto_CancelBeforeCommitLeavesNoTransactionOpen(t *testing.T) {
	const ns = "storm_auto_cancel_commit"
	base, c := conn(t, ns)
	ctx, cancel := context.WithCancel(base)
	defer cancel()

	_, err := migrate.Auto(ctx, c, users(), migrate.AutoOptions{
		Schema: ns,
		Logf: func(format string, args ...any) {
			// A step has just run inside the transaction: end the context
			// before anything else is sent.
			if strings.HasPrefix(format, "storm: %s") {
				cancel()
			}
		},
	})
	if err == nil {
		t.Fatal("Auto succeeded on a context cancelled mid-transaction")
	}
	if got := c.TxStatus(); got != 'I' {
		t.Fatalf("after a cancelled Auto the connection's transaction status is %q, want 'I'", got)
	}
	if tableExists(t, base, c, ns, "users") {
		t.Fatal("a step of the cancelled migration is visible")
	}
}
