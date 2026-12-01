// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mydrv_test

import (
	"context"
	"testing"

	"github.com/gsoultan/storm/v2/runtime/mydrv"
)

// Describe is what storm generate validates a storm.SQL declaration with, so
// what it must get right is the server's opinion of the statement: the real
// parameter count, each column's label and type, and no handle left behind.
func TestDescribeReportsTheServersShapeAndLeavesNothingPrepared(t *testing.T) {
	t.Run("mysql", func(t *testing.T) { describeShape(t, config(t), true) })
	// MariaDB leaves NOT_NULL off every column at prepare time and reports it
	// only with a result set, so nullability is not asserted there. storm does
	// not read it either way: a raw row's nullability is its field's type.
	t.Run("mariadb", func(t *testing.T) { describeShape(t, mariaConfig(t), false) })
}

func describeShape(t *testing.T, cfg mydrv.Config, reportsNotNull bool) {
	ctx := context.Background()
	c, err := mydrv.Open(ctx, cfg)
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer c.Close()
	mustExec(t, c, "DROP TABLE IF EXISTS describe_probe")
	mustExec(t, c, "CREATE TABLE describe_probe (id BIGINT NOT NULL PRIMARY KEY, "+
		"name VARCHAR(40) NOT NULL, note LONGTEXT NULL, raw BINARY(16) NOT NULL, ok TINYINT(1) NOT NULL)")
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP TABLE IF EXISTS describe_probe", nil) })

	prepared := func() int {
		return atoi(one(t, c, "SHOW SESSION STATUS LIKE 'Com_stmt_prepare'")) -
			atoi(one(t, c, "SHOW SESSION STATUS LIKE 'Com_stmt_close'"))
	}
	before := prepared()

	d, err := c.Describe(ctx,
		"SELECT id, name AS label, note, raw, ok, COUNT(*) OVER () AS n "+
			"FROM describe_probe WHERE id = ? AND name <> '?'")
	if err != nil {
		t.Fatal(err)
	}
	if d.Params != 1 {
		t.Errorf("params = %d, want 1: the '?' inside a literal is text", d.Params)
	}
	want := []struct {
		name    string
		typ     byte
		notNull bool
	}{
		{"id", 0x08, true}, {"label", 0xfd, true}, {"note", 0xfc, false},
		{"raw", 0xfe, true}, {"ok", 0x01, true}, {"n", 0x08, false},
	}
	if len(d.Columns) != len(want) {
		t.Fatalf("%d columns, want %d: %+v", len(d.Columns), len(want), d.Columns)
	}
	for i, w := range want {
		got := d.Columns[i]
		if got.Name != w.name || got.Type != w.typ {
			t.Errorf("column %d = %q type 0x%02x, want %q type 0x%02x", i, got.Name, got.Type, w.name, w.typ)
		}
		if reportsNotNull && w.notNull && !got.NotNull() {
			t.Errorf("column %q is NOT NULL and the server did not say so", w.name)
		}
	}
	if raw := d.Columns[3]; raw.Charset != mydrv.CharsetBinary || raw.Length != 16 {
		t.Errorf("raw: charset %d length %d, want binary(63) and 16", raw.Charset, raw.Length)
	}

	d, err = c.Describe(ctx, "DELETE FROM describe_probe WHERE id = ?")
	if err != nil {
		t.Fatal(err)
	}
	if d.Params != 1 || len(d.Columns) != 0 {
		t.Errorf("DELETE: %d params and %d columns, want 1 and 0", d.Params, len(d.Columns))
	}

	if _, err := c.Describe(ctx, "SELECT nope FROM describe_probe"); err == nil {
		t.Error("an unknown column described without error")
	}
	// The connection survives a refused describe: a server error is not a
	// broken socket.
	if got := one(t, c, "SELECT CAST(1 AS CHAR)"); got != "1" {
		t.Errorf("after a refused describe: %q", got)
	}

	// Three cached statements ran in between (the two SHOWs and the SELECT
	// above); the describes must add nothing.
	if after := prepared(); after-before > 3 {
		t.Errorf("open prepared statements went %d -> %d: Describe left handles behind", before, after)
	}
}
