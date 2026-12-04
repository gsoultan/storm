// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package msdrv

import (
	"context"
	"net"
	"testing"
)

// The usual way a transaction ends badly is its context running out: runtime.InTx
// then rolls back on that same context, the ROLLBACK fails before it is sent,
// and the transaction stays open on the server. The connection used to go back
// into the pool regardless, so the next caller ran inside it.
func TestTxEndOnDeadContextDiscardsTheConnection(t *testing.T) {
	for _, verb := range []string{"commit", "rollback"} {
		client, server := net.Pipe()
		defer server.Close()
		c := &Conn{x: &conn{c: client}}
		p := &Pool{max: 1, live: 1, free: make(chan struct{}, 1)}
		tx := &Tx{p: p, c: c}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var err error
		if verb == "commit" {
			err = tx.Commit(ctx)
		} else {
			err = tx.Rollback(ctx)
		}
		if err == nil {
			t.Fatalf("%s on a cancelled context succeeded", verb)
		}
		if len(p.idle) != 0 {
			t.Fatalf("%s failed and the connection went back to the pool with its transaction open", verb)
		}
		if p.live != 0 {
			t.Fatalf("%s: live = %d, want the discarded connection uncounted", verb, p.live)
		}
	}
}
