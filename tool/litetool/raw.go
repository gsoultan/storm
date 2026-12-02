// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package litetool

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/compile/liteddl"
	"github.com/gsoultan/storm/v2/runtime/sqlitedrv"
	"github.com/gsoultan/storm/v2/schema"
	"github.com/gsoultan/storm/v2/tool/rawprobe"
)

// Validating storm.SQL against SQLite.
//
// The escape hatch's safety is that a real engine of the target's kind types
// every declared statement before it reaches the allow-list. SQLite is a
// library, so the "server" is the driver the program already links, and the
// database is a scratch one: in memory, built from the model; or, for
// -raw-schema live, a COPY of the named file, so nothing a statement does can
// reach the real one.
//
// Two things differ from a server with a descriptor.
//
// The parameter count comes from the prepared statement, sqlite3_bind_parameter_count,
// which database/sql exposes only through the driver's own Stmt. A `?` has no
// ordinal, so that count is recorded for the generator, as MySQL's is.
//
// The column types come from running the statement, because SQLite reports a
// column's declared type only from a statement that has been stepped. Each
// runs inside a transaction that is rolled back, against tables the scratch
// database holds no rows in, with every parameter NULL. An expression has no
// declared type in SQLite at all; codegen lets its field decide.

// PrepareRaw validates every declaration against SQLite and returns a scanner
// per row type, every statement that prepared, and the parameter count of each.
//
// againstModel builds an in-memory database from the model; false validates
// against a copy of the database file dsn names.
func PrepareRaw(ctx context.Context, dsn string, model *schema.Schema, decls []storm.RawDecl,
	againstModel bool) ([]codegen.RawScanner, []string, map[string]int, error) {

	scope := "live"
	target := sqlitedrv.DSN(":memory:")
	if againstModel {
		scope = "model"
	} else {
		if dsn == "" {
			return nil, nil, nil, fmt.Errorf(
				"-raw-schema live validates against a database: pass -dsn path/to/app.db")
		}
		copyPath, cleanup, err := copyDatabase(dsn)
		if err != nil {
			return nil, nil, nil, err
		}
		defer cleanup()
		target = sqlitedrv.DSN(copyPath)
	}
	db, err := sql.Open(sqlitedrv.DriverName, target)
	if err != nil {
		return nil, nil, nil, missingDriver(err)
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		return nil, nil, nil, missingDriver(err)
	}
	defer c.Close()

	if againstModel {
		ddl, err := liteddl.Create(model)
		if err != nil {
			return nil, nil, nil, err
		}
		if _, err := c.ExecContext(ctx, ddl); err != nil {
			return nil, nil, nil, fmt.Errorf("apply model DDL to the scratch database: %w", err)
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
		rs, err := codegen.ResolveRawScannerFor(rt, rt.PkgPath(), fields, codegen.DialectSQLite)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		scanners = append(scanners, rs)
	}
	return scanners, stmts, args, nil
}

// copyDatabase copies the database file, and its WAL when there is one, to a
// temporary directory, so a validated statement cannot change the original.
func copyDatabase(dsn string) (string, func(), error) {
	path := strings.TrimPrefix(dsn, "file:")
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	if _, err := os.Stat(path); err != nil {
		return "", nil, fmt.Errorf("no database at %s: %w", path, err)
	}
	dir, err := os.MkdirTemp("", "storm-sqlcheck-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	dst := filepath.Join(dir, filepath.Base(path))
	for _, suffix := range []string{"", "-wal"} {
		if err := copyFile(path+suffix, dst+suffix); err != nil {
			if suffix != "" && os.IsNotExist(err) {
				continue
			}
			cleanup()
			return "", nil, err
		}
	}
	return dst, cleanup, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
