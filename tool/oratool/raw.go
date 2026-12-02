// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package oratool

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/compile/oraddl"
	"github.com/gsoultan/storm/v2/schema"
	"github.com/gsoultan/storm/v2/tool/rawprobe"
)

// Validating storm.SQL against Oracle.
//
// The escape hatch's safety is that a server of the target's own kind types
// every declared statement before it reaches the allow-list. Oracle is
// reached through database/sql and the driver the program links, which hands
// out no descriptor, so each statement is run by rawprobe: inside a
// transaction that is rolled back, with every bind NULL, its result columns
// read off the rows.
//
// Oracle's DDL commits as it runs, so the scratch schema cannot be a
// transaction. It is a scratch USER, created for the run and dropped with
// CASCADE after it, and the session's CURRENT_SCHEMA points at it so the
// model's unqualified names land there. That needs CREATE USER, DROP USER and
// CREATE ANY TABLE; an account without them validates with -raw-schema live,
// against its own schema as it is.

// PrepareRaw validates every declaration against Oracle and returns a scanner
// per row type, every statement that ran, and the bind count of each.
func PrepareRaw(ctx context.Context, dsn string, model *schema.Schema, decls []storm.RawDecl,
	againstModel bool) ([]codegen.RawScanner, []string, map[string]int, error) {

	if dsn == "" {
		return nil, nil, nil, errors.New(
			"raw storm.SQL declarations are registered and validating them needs a server: " +
				"pass -dsn oracle://user:pass@host:1521/FREEPDB1 (or set $STORM_DSN)")
	}
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, nil, nil, missingDriver(driverName, err)
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, nil, nil, missingDriver(driverName, err)
	}
	defer c.Close()

	scope := "live"
	if againstModel {
		scope = "model"
		user := fmt.Sprintf("STORM_SQLCHECK_%d", os.Getpid())
		// The password is never used: nothing logs in as this user. It only
		// has to satisfy the server's rules for one.
		if _, err := c.ExecContext(ctx, "CREATE USER "+user+
			` IDENTIFIED BY "Sc1_`+user+`" DEFAULT TABLESPACE USERS QUOTA UNLIMITED ON USERS`); err != nil {
			return nil, nil, nil, fmt.Errorf(
				"creating a scratch user to check storm.SQL against the MODEL: %w\n"+
					"       the account needs CREATE USER, DROP USER and CREATE ANY TABLE, or "+
					"check against its own schema instead: -raw-schema live", err)
		}
		defer func() { _, _ = c.ExecContext(context.Background(), "DROP USER "+user+" CASCADE") }()
		if _, err := c.ExecContext(ctx, "ALTER SESSION SET CURRENT_SCHEMA = "+user); err != nil {
			return nil, nil, nil, err
		}
		stmts, err := oraddl.Statements(model)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, st := range stmts {
			if _, err := c.ExecContext(ctx, st); err != nil {
				return nil, nil, nil, fmt.Errorf("apply model DDL to the scratch user: %w\n  %s",
					err, firstLine(st))
			}
		}
	}

	var scanners []codegen.RawScanner
	var stmts []string
	args := map[string]int{}
	for _, d := range decls {
		rt, text := storm.DeclOf(d)
		name := "storm.SQLExec"
		if rt != nil {
			name = "storm.SQL[" + rt.Name() + "]"
		}
		fields, n, err := rawprobe.Describe(ctx, c, text)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s does not prepare against the %s schema:\n  %w",
				name, scope, err)
		}
		stmts = append(stmts, text)
		args[text] = n
		if rt == nil {
			if len(fields) > 0 {
				return nil, nil, nil, fmt.Errorf(
					"%s returns %d column(s) — use storm.SQL[T] to read them, or make the "+
						"statement return nothing", name, len(fields))
			}
			continue
		}
		rs, err := codegen.ResolveRawScannerFor(rt, rt.PkgPath(), fields, codegen.DialectOracle)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		scanners = append(scanners, rs)
	}
	return scanners, stmts, args, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " ..."
	}
	return s
}
