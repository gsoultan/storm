// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mytool

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/compile/myddl"
	"github.com/gsoultan/storm/v2/runtime/mydrv"
	"github.com/gsoultan/storm/v2/schema"
)

// Validating storm.SQL against MySQL and MariaDB.
//
// The escape hatch's safety has one source: a REAL SERVER of the target's own
// kind types every declared statement before it reaches the allow-list. Here
// that is COM_STMT_PREPARE, which reports the parameter count and every
// result column's type in one round trip and runs nothing.
//
// One thing differs from PostgreSQL and SQL Server. A MySQL placeholder is a
// bare `?` with no ordinal, so the number a call must pass cannot be scanned
// off the text the way `$n` and `@pn` can. The server's count is therefore
// the count, and it is handed back for the generator to record with
// storm.RegisterStatementArgs.

// Raw is what PrepareRaw found: a scanner per row type, every statement that
// described cleanly, and the argument count the server reported for each.
type Raw struct {
	Scanners   []codegen.RawScanner
	Statements []string
	Args       map[string]int
}

// PrepareRaw validates every declaration against a MySQL or MariaDB server.
//
// d is codegen.DialectMySQL or codegen.DialectMariaDB; it selects the DDL
// spelling the scratch database is built with and the dialect the scanner is
// resolved for. againstModel builds a scratch database from the model and
// validates there; false validates against the database the DSN names, as it
// is.
func PrepareRaw(dsn string, d codegen.Dialect, model *schema.Schema, decls []storm.RawDecl,
	againstModel bool) (Raw, error) {

	scope := "live"
	if againstModel {
		scope = "model"
	}
	if dsn == "" {
		return Raw{}, fmt.Errorf(
			"raw storm.SQL declarations are registered and validating them needs a server: " +
				"pass -dsn mysql://user:pass@host:3306/database (or set $STORM_DSN)")
	}
	cfg, err := ParseDSN(dsn)
	if err != nil {
		return Raw{}, err
	}
	target := myddl.MySQL
	if d == codegen.DialectMariaDB {
		target = myddl.MariaDB
	}
	ctx := context.Background()
	c, err := mydrv.Open(ctx, cfg)
	if err != nil {
		return Raw{}, err
	}
	defer c.Close()

	if againstModel {
		// A scratch DATABASE: MySQL's database is PostgreSQL's schema, and
		// the unit that can be created and dropped without leaving anything
		// changed behind.
		name := fmt.Sprintf("storm_sqlcheck_%d", os.Getpid())
		if _, err := c.Exec(ctx, "CREATE DATABASE `"+name+"`", nil); err != nil {
			return Raw{}, fmt.Errorf(
				"creating a scratch database to check storm.SQL against the MODEL: %w\n"+
					"       the account needs CREATE and DROP on it, or check against the live "+
					"schema instead: -raw-schema live", err)
		}
		defer func() { _, _ = c.Exec(context.Background(), "DROP DATABASE `"+name+"`", nil) }()
		if _, err := c.Exec(ctx, "USE `"+name+"`", nil); err != nil {
			return Raw{}, err
		}
		ddl, err := myddl.CreateFor(model, target)
		if err != nil {
			return Raw{}, err
		}
		for _, stmt := range strings.Split(ddl, ";") {
			if s := strings.TrimSpace(stmt); s != "" {
				if _, err := c.Exec(ctx, s, nil); err != nil {
					return Raw{}, fmt.Errorf("apply model DDL to the scratch database: %w", err)
				}
			}
		}
	}

	out := Raw{Args: map[string]int{}}
	for _, decl := range decls {
		rt, sql := storm.DeclOf(decl)
		name := "storm.SQLExec"
		if rt != nil {
			name = "storm.SQL[" + rt.Name() + "]"
		}
		desc, err := c.Describe(ctx, sql)
		if err != nil {
			return Raw{}, fmt.Errorf("%s does not prepare against the %s schema:\n  %w",
				name, scope, err)
		}
		// Every statement that describes is registered, scanner or not:
		// SQLExec has no row type and still must be pinned, or the exec half
		// of the escape hatch is the hole the query half no longer has.
		out.Statements = append(out.Statements, sql)
		out.Args[sql] = desc.Params
		if rt == nil {
			if len(desc.Columns) > 0 {
				return Raw{}, fmt.Errorf(
					"%s returns %d column(s) — use storm.SQL[T] to read them, or make the "+
						"statement return nothing", name, len(desc.Columns))
			}
			continue
		}
		fields := make([]codegen.RawField, len(desc.Columns))
		for i, col := range desc.Columns {
			fields[i] = codegen.RawField{Name: col.Name, SQLType: TypeName(col)}
		}
		rs, err := codegen.ResolveRawScannerFor(rt, rt.PkgPath(), fields, d)
		if err != nil {
			return Raw{}, fmt.Errorf("%s: %w", name, err)
		}
		out.Scanners = append(out.Scanners, rs)
	}
	return out, nil
}

// TypeName spells a column definition the way a reader writes the type in
// DDL, which is what the codegen mapping reads and what an error quotes.
func TypeName(col mydrv.Column) string {
	unsigned := ""
	if col.Unsigned() {
		unsigned = " unsigned"
	}
	binary := col.Charset == mydrv.CharsetBinary
	switch col.Type {
	case 0x01:
		// TINYINT(1) is MySQL's BOOLEAN. The display width survives in the
		// column length, which is the only place the protocol keeps it.
		if col.Length == 1 && !col.Unsigned() {
			return "tinyint(1)"
		}
		return "tinyint" + unsigned
	case 0x02:
		return "smallint" + unsigned
	case 0x09:
		return "mediumint" + unsigned
	case 0x03:
		return "int" + unsigned
	case 0x08:
		return "bigint" + unsigned
	case 0x04:
		return "float"
	case 0x05:
		return "double"
	case 0x00, 0xf6:
		return "decimal"
	case 0x0d:
		return "year"
	case 0x07, 0x11:
		return "timestamp"
	case 0x0c, 0x12:
		return "datetime"
	case 0x0a, 0x0e:
		return "date"
	case 0x0b, 0x13:
		return "time"
	case 0xf5:
		return "json"
	case 0x10:
		return "bit"
	case 0x06:
		return "null"
	case 0xff:
		return "geometry"
	case 0xf7:
		return "enum"
	case 0xf8:
		return "set"
	case 0x0f, 0xfd:
		if binary {
			return "varbinary"
		}
		return "varchar"
	case 0xfe:
		switch {
		case col.Flags&mydrv.FlagEnum != 0:
			return "enum"
		case col.Flags&mydrv.FlagSet != 0:
			return "set"
		case binary:
			return fmt.Sprintf("binary(%d)", col.Length)
		}
		return "char"
	case 0xf9, 0xfa, 0xfb, 0xfc:
		if binary {
			return "blob"
		}
		return "text"
	}
	return fmt.Sprintf("type 0x%02x", col.Type)
}
