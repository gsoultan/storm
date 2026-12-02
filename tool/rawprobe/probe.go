// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package rawprobe validates a storm.SQL declaration through database/sql,
// for the targets storm reaches through a driver the program links rather
// than one storm wrote: SQLite and Oracle. Neither driver hands out a
// statement descriptor, so the statement is RUN — inside a transaction that
// is rolled back, against a scratch schema, with every parameter NULL — and
// its result columns are read off the rows.
package rawprobe

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
)

// Check runs every declaration on c, the connection a target's tool has
// pointed at its scratch or live schema, and returns a scanner per row type,
// every statement that ran, and the parameter count of each. scope names that
// schema in an error.
func Check(ctx context.Context, c *sql.Conn, decls []storm.RawDecl, d codegen.Dialect,
	scope string) ([]codegen.RawScanner, []string, map[string]int, error) {

	var scanners []codegen.RawScanner
	var stmts []string
	args := map[string]int{}
	for _, decl := range decls {
		rt, text := storm.DeclOf(decl)
		name := "storm.SQLExec"
		if rt != nil {
			name = "storm.SQL[" + rt.Name() + "]"
		}
		fields, n, err := Describe(ctx, c, text)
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
		rs, err := codegen.ResolveRawScannerFor(rt, rt.PkgPath(), fields, d)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		scanners = append(scanners, rs)
	}
	return scanners, stmts, args, nil
}

// paramCount prepares the statement through the driver's own interface, which
// is the only place database/sql lets the bind count out. -1 means the driver
// prepared it and would not say; describe then finds the count itself.
func paramCount(c *sql.Conn, text string) (int, error) {
	n := 0
	err := c.Raw(func(dc any) error {
		pc, ok := dc.(driver.Conn)
		if !ok {
			return fmt.Errorf("the SQLite driver's connection is not a driver.Conn")
		}
		st, err := pc.Prepare(text)
		if err != nil {
			return err
		}
		defer st.Close()
		n = st.NumInput()
		return nil
	})
	return n, err
}

// Describe runs the statement inside a rolled-back transaction, with every
// parameter NULL, and reports its result columns with their declared types
// and the number of parameters it took.
//
// n < 0 is a driver that does not report the bind count — modernc.org/sqlite
// is one — and then the count is found by asking: each run with too few
// arguments is refused naming the first one missing, and the first run that
// is not is the count. A refusal of any other kind ends the search, so a
// statement that is simply wrong is reported as itself.
func Describe(ctx context.Context, c *sql.Conn, text string) ([]codegen.RawField, int, error) {
	n, err := paramCount(c, text)
	if err != nil {
		return nil, 0, err
	}
	if n >= 0 {
		fields, err := runOnce(ctx, c, text, n)
		return fields, n, err
	}
	for k := 0; k <= maxParams; k++ {
		fields, err := runOnce(ctx, c, text, k)
		if err == nil {
			return fields, k, nil
		}
		if !tooFewArgs(err) {
			return nil, 0, err
		}
	}
	return nil, 0, fmt.Errorf("the statement takes more than %d parameters", maxParams)
}

// maxParams is SQLITE_MAX_VARIABLE_NUMBER's default before 3.32, a bound the
// search will never reach for a statement anyone declares.
const maxParams = 999

// tooFewArgs reports whether a driver refused a run for missing arguments:
// modernc.org/sqlite's wording, Oracle's ORA-01008, and database/sql's own
// for a driver that does report its count.
func tooFewArgs(err error) bool {
	m := err.Error()
	return strings.Contains(m, "missing argument") || strings.Contains(m, "sql: expected ") ||
		strings.Contains(m, "ORA-01008")
}

// runOnce runs the statement with n NULL arguments, and once more with n
// zeros if that fails: a NULL is refused where SQLite wants an integer — a
// LIMIT, an OFFSET — and a zero where a constraint wants something else, so
// between them a correct statement runs. A statement that fails both ways is
// reported with the first failure.
func runOnce(ctx context.Context, c *sql.Conn, text string, n int) ([]codegen.RawField, error) {
	fields, err := runWith(ctx, c, text, make([]any, n))
	if err == nil || tooFewArgs(err) || n == 0 {
		return fields, err
	}
	zeros := make([]any, n)
	for i := range zeros {
		zeros[i] = int64(0)
	}
	if fields, zerr := runWith(ctx, c, text, zeros); zerr == nil {
		return fields, nil
	}
	return nil, err
}

func runWith(ctx context.Context, c *sql.Conn, text string, args []any) ([]codegen.RawField, error) {
	fields, err := queryWith(ctx, c, text, args)
	if err == nil || tooFewArgs(err) {
		return fields, err
	}
	// go-ora refuses a DML statement run as a query once it has binds
	// ("incorrect array type") and runs it as an exec, so a statement the query
	// path refused gets the exec path before it is reported. A statement that is
	// simply wrong fails both, and is reported with the query's error; one that
	// runs as an exec returns no columns, which is what storm.SQLExec wants.
	if _, xerr := execWith(ctx, c, text, args); xerr == nil {
		return nil, nil
	} else if tooFewArgs(xerr) {
		return nil, xerr
	}
	return nil, err
}

func execWith(ctx context.Context, c *sql.Conn, text string, args []any) (int64, error) {
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, text, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func queryWith(ctx context.Context, c *sql.Conn, text string, args []any) ([]codegen.RawField, error) {
	tx, err := c.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cts, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	out := make([]codegen.RawField, len(cts))
	for i, ct := range cts {
		out[i] = codegen.RawField{Name: ct.Name(), SQLType: typeName(ct)}
	}
	for rows.Next() {
	}
	return out, rows.Err()
}

// typeName is the column's type as the driver names it, with its precision
// and scale when the driver reports them and the name does not already carry
// them: Oracle's NUMBER(10) and NUMBER(12,2) read as different kinds.
func typeName(ct *sql.ColumnType) string {
	name := ct.DatabaseTypeName()
	if strings.Contains(name, "(") {
		return name
	}
	if p, s, ok := ct.DecimalSize(); ok && p > 0 {
		return fmt.Sprintf("%s(%d,%d)", name, p, s)
	}
	return name
}
