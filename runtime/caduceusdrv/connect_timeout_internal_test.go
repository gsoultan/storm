// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package caduceusdrv

import (
	"context"
	"net"
	"testing"
	"time"
)

// A pool's connection had no timeout unless the DSN named one, so a server
// that accepted the TCP connection and then said nothing held the caller for
// as long as its context allowed — for ever, with context.Background().
func TestPoolConnectGivesUpOnASilentServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close() // accept, then never answer the startup message
		}
	}()

	dsn := "postgres://u:p@" + ln.Addr().String() + "/db?sslmode=disable"
	done := make(chan error, 1)
	go func() {
		_, err := NewPoolConfig(context.Background(), PoolConfig{DSN: dsn, ConnectTimeout: 200 * time.Millisecond})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("connected to a server that never answered")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("NewPoolConfig is still waiting on a server that never answers")
	}
}

func TestPoolConnectTimeoutDefaults(t *testing.T) {
	for _, tc := range []struct {
		dsn  string
		pool time.Duration
		want time.Duration
	}{
		{"postgres://u@h/db", 0, DefaultConnectTimeout},
		{"postgres://u@h/db", 3 * time.Second, 3 * time.Second},
		{"postgres://u@h/db", -1, 0},
		{"postgres://u@h/db?connect_timeout=7", 0, 7 * time.Second}, // the DSN's own wins
	} {
		c, err := PoolConfig{DSN: tc.dsn, ConnectTimeout: tc.pool}.resolve()
		if err != nil {
			t.Fatal(err)
		}
		if got := c.Conn.ConnectTimeout; got != tc.want {
			t.Errorf("%s with ConnectTimeout %v: %v, want %v", tc.dsn, tc.pool, got, tc.want)
		}
	}
}
