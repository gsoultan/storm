// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package storm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/gsoultan/storm/v2/runtime"
)

// The typed escape hatch (M5).
//
// Anything PostgreSQL can run is expressible here — CTEs, windows, lateral
// joins — years before the native IR grows each construct. What storm adds is
// the part hand-rolled SQL always loses: the RESULT is typed, the scanner is
// generated, and the statement was validated against the model at GENERATE
// time, so a query whose columns drifted from its row type fails the build
// naming the column, not the 3am page.
//
//	var TopEarners = storm.SQL[EarnerRow](`
//	    WITH ranked AS (...)
//	    SELECT ... WHERE tenant_id = $1 ... LIMIT $2`)
//
//	rows, err := TopEarners.Query(ctx, db, tid, 3)   // []EarnerRow
//
// # How the scanner arrives
//
// `storm generate` PREPAREs the statement, matches the result descriptor
// against T's fields, and emits a scanner that registers itself by type in an
// init(). The first Query looks it up once and caches it in the value; the
// warm path is an atomic load. Running a query nothing generated for is an
// error naming the fix, not a reflective fallback — one reflection path
// becomes THE path.
//
// # Only a declared statement runs
//
// The same generate step emits a RegisterStatement for every statement it
// PREPAREd, and a declaration whose text is not among them is refused before
// the executor is reached. That is what keeps the escape hatch from being one:
// a scanner is keyed by ROW TYPE and would otherwise answer for a statement
// assembled at run time. See the statement-pinning note further down this
// file.
type SQLQuery[T any] struct {
	sql    string
	digest string
	nArg   int

	// ok caches the declared check. The lookup is a mutex and a map, so it
	// happens once per declaration and never on the warm path.
	ok    atomic.Bool
	reg   atomic.Int32 // the generator's argument count plus one; 0 is none
	scan  atomic.Pointer[func([][]byte, *T, *runtime.Slab) error]
	vscan atomic.Pointer[func([]any, *T, *runtime.Slab) error]
}

// SQL declares a raw query returning rows of T.
func SQL[T any](sql string) *SQLQuery[T] {
	return &SQLQuery[T]{sql: sql, digest: digestOf(sql), nArg: maxPlaceholder(sql)}
}

// Query runs the statement and scans every row.
//
// Args are variadic and checked against the statement's placeholder count
// before anything reaches the server; the ROW is where the typing lives, which
// is the half hand-rolled SQL cannot have.
func (q *SQLQuery[T]) Query(ctx context.Context, ex runtime.Executor, args ...any) ([]T, error) {
	if !declared(q.digest, &q.ok, &q.reg) {
		return nil, undeclared(q.sql)
	}
	if n := argCount(q.nArg, &q.reg); len(args) != n {
		return nil, fmt.Errorf("storm: query wants %d argument(s), got %d", n, len(args))
	}
	scan, vscan := q.scanner()
	if scan == nil && vscan == nil {
		var zero T
		return nil, fmt.Errorf(
			"storm: no scanner generated for %T — run 'storm generate' with this query registered",
			zero)
	}
	if vscan != nil {
		return queryValues(ctx, ex, q.sql, args, vscan)
	}

	rows, err := ex.Query(ctx, q.sql, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sl runtime.Slab
	var out []T
	for rows.Next() {
		out = append(out, *new(T))
		if err := scan(rows.RawValues(), &out[len(out)-1], &sl); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}

// queryValues is Query for a package generated for a value-shaped target —
// SQLite and Oracle — whose driver has decoded every column before storm sees
// it. Which of the two shapes runs was decided by the generator, which
// registered one kind of scanner or the other; nothing here asks the dialect.
func queryValues[T any](ctx context.Context, ex runtime.Executor, sql string, args []any,
	scan func([]any, *T, *runtime.Slab) error) ([]T, error) {
	rows, err := runtime.AsValueRows(ex.Query(ctx, sql, args))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sl runtime.Slab
	var out []T
	for rows.Next() {
		out = append(out, *new(T))
		if err := scan(rows.Values(), &out[len(out)-1], &sl); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}

// One runs the statement and returns the first row, if any.
func (q *SQLQuery[T]) One(ctx context.Context, ex runtime.Executor, args ...any) (T, bool, error) {
	var zero T
	rows, err := q.Query(ctx, ex, args...)
	if err != nil || len(rows) == 0 {
		return zero, false, err
	}
	return rows[0], true, nil
}

// decl is what the generator reads off a registered query. The last result
// is whether the declaration is SHARDED — false here, true for
// ShardedSQLQuery — which is what lets generate refuse a plain statement
// whose text names a sharded table.
func (q *SQLQuery[T]) decl() (reflect.Type, string, int, bool) {
	var zero T
	return reflect.TypeOf(zero), q.sql, q.nArg, false
}

// SQLStmt is the no-rows half of the escape hatch: DELETEs, junction-table
// INSERTs, `SELECT maintenance_fn(...)` calls. It carries no row type — and
// the generator enforces that, failing generation if the statement's result
// descriptor has columns, so "I meant to read those rows" cannot compile
// into silently dropping them.
type SQLStmt struct {
	sql    string
	digest string
	nArg   int

	ok  atomic.Bool
	reg atomic.Int32 // the generator's argument count plus one; 0 is none
}

// SQLExec declares a raw statement executed for its effect.
func SQLExec(sql string) *SQLStmt {
	return &SQLStmt{sql: sql, digest: digestOf(sql), nArg: maxPlaceholder(sql)}
}

// Exec runs the statement and reports rows affected.
func (q *SQLStmt) Exec(ctx context.Context, ex runtime.Executor, args ...any) (int64, error) {
	if !declared(q.digest, &q.ok, &q.reg) {
		return 0, undeclared(q.sql)
	}
	if n := argCount(q.nArg, &q.reg); len(args) != n {
		return 0, fmt.Errorf("storm: statement wants %d argument(s), got %d", n, len(args))
	}
	return ex.Exec(ctx, q.sql, args)
}

// decl reports a nil row type: the generator PREPAREs and validates the
// statement like any other declaration, but resolves no scanner for it.
func (q *SQLStmt) decl() (reflect.Type, string, int, bool) { return nil, q.sql, q.nArg, false }

// RawDecl is implemented by every SQLQuery, so a bootstrap can register them
// as a plain []any the way it registers models.
type RawDecl interface {
	decl() (reflect.Type, string, int, bool)
}

// DeclOf reads a registered query's row type and SQL; the generate command
// uses it and nothing else should.
func DeclOf(d RawDecl) (reflect.Type, string) { rt, s, _, _ := d.decl(); return rt, s }

// ArgsOf reports how many arguments a declaration will demand at the call.
//
// The count comes from scanning the statement for the highest $n, which is a
// guess: `$1` inside a string literal or a dollar-quoted body is text to
// PostgreSQL and a placeholder to a scanner. The generator PREPAREs every
// declaration and the server reports the real number, so the two are compared
// at generate time and a disagreement fails the build — which is the whole
// reason this is reachable from outside the package.
func ArgsOf(d RawDecl) int { _, _, n, _ := d.decl(); return n }

func (q *SQLQuery[T]) scanner() (func([][]byte, *T, *runtime.Slab) error,
	func([]any, *T, *runtime.Slab) error) {
	if p := q.scan.Load(); p != nil {
		return *p, nil
	}
	if p := q.vscan.Load(); p != nil {
		return nil, *p
	}
	// First call: one registry lookup, then cached. The warm path above is an
	// atomic load and nothing else.
	var zero T
	scanMu.Lock()
	fn, ok := scanners[reflect.TypeOf(zero)]
	scanMu.Unlock()
	if !ok {
		return nil, nil
	}
	switch typed := fn.(type) {
	case func([][]byte, *T, *runtime.Slab) error:
		q.scan.Store(&typed)
		return typed, nil
	case func([]any, *T, *runtime.Slab) error:
		q.vscan.Store(&typed)
		return nil, typed
	}
	return nil, nil
}

var (
	scanMu   sync.Mutex
	scanners = map[reflect.Type]any{}
)

// RegisterScanner is called by generated code from an init(). One scanner per
// row type: two queries sharing a row type share its scanner, which is safe
// because the generator validated both against the same descriptor shape.
func RegisterScanner[T any](fn func([][]byte, *T, *runtime.Slab) error) {
	var zero T
	scanMu.Lock()
	scanners[reflect.TypeOf(zero)] = fn
	scanMu.Unlock()
}

// RegisterValueScanner is RegisterScanner for a package generated for a
// value-shaped target — SQLite and Oracle — whose rows are runtime.ValueRows:
// the driver has decoded each column, and the scanner reads []any.
func RegisterValueScanner[T any](fn func([]any, *T, *runtime.Slab) error) {
	var zero T
	scanMu.Lock()
	scanners[reflect.TypeOf(zero)] = fn
	scanMu.Unlock()
}

// Statement pinning: only a statement the generator saw will run.
//
// Everywhere else in storm a caller's value cannot reach SQL text — a
// predicate is a stream of compiler-generated ids and the values travel as
// bound arguments, so there is no string to escape and nothing to get wrong.
// The escape hatch is the exception, and one detail makes it sharper than it
// looks: RegisterScanner keys by ROW TYPE, so a scanner declared for one query
// answers for ANY query returning that type. Without this check
// `storm.SQL[Row](fmt.Sprintf(..., userInput))` would execute on the strength
// of a scanner it never declared.
//
// So `storm generate` emits every statement it PREPAREd, and a declaration
// that is not among them does not run. A statement assembled at run time now
// fails at the call, naming the fix, instead of reaching the server.
var (
	stmtMu sync.Mutex
	// declStmt maps a declared statement's digest to the argument count the
	// generator recorded for it, or -1 when it recorded none and the count
	// scanned off the text stands.
	declStmt = map[string]int{}
)

// RegisterStatement records a statement that `storm generate` PREPAREd and
// validated against the model. Generated code calls it from an init().
//
// It takes the statement TEXT rather than a digest so the generated init is
// reviewable: what a reader needs to check is which statements are allowed to
// run, and a list of hex is not that.
func RegisterStatement(sql string) { register(sql, -1) }

// RegisterStatementArgs is RegisterStatement for a back end whose
// placeholders carry no ordinal — MySQL's and MariaDB's `?` — so the argument
// count cannot be scanned off the text the way `$n` and `@pn` can. The
// generator records the count the server reported when it prepared the
// statement, and a call is checked against that.
//
// Scanning for `?` instead was rejected: on PostgreSQL `?` is a jsonb
// operator, and a declaration that counted it would demand arguments the
// statement does not take.
func RegisterStatementArgs(sql string, n int) { register(sql, n) }

func register(sql string, n int) {
	d := digestOf(sql)
	stmtMu.Lock()
	declStmt[d] = n
	stmtMu.Unlock()
}

// argCount is the number of arguments a call must pass: the generator's
// count when it registered one, else the highest placeholder in the text.
func argCount(scanned int, reg *atomic.Int32) int {
	if r := reg.Load(); r > 0 {
		return int(r - 1)
	}
	return scanned
}

// digestOf identifies a statement by content. SHA-256 rather than the text
// itself as the map key: a declaration is checked once and then cached, and
// the set stays a fixed size per statement however long the SQL is.
func digestOf(sql string) string {
	sum := sha256.Sum256([]byte(sql))
	return hex.EncodeToString(sum[:])
}

// declared reports whether digest was registered, caching a hit in ok so the
// mutex and the map are touched once per declaration and never per call.
//
// A miss is NOT cached: every registration happens in an init(), so a miss
// after that is permanent, and re-checking costs a mutex on a path that is
// about to return an error anyway.
//
// reg receives the registered argument count, plus one, before ok is set, so
// a caller that sees ok also sees the count.
func declared(digest string, ok *atomic.Bool, reg *atomic.Int32) bool {
	if ok.Load() {
		return true
	}
	stmtMu.Lock()
	n, hit := declStmt[digest]
	stmtMu.Unlock()
	if hit {
		if n >= 0 {
			reg.Store(int32(n) + 1)
		}
		ok.Store(true)
	}
	return hit
}

// undeclared explains the refusal. It quotes the statement back because the
// call site is usually a variable name, and the first question a reader has is
// which statement storm means.
func undeclared(sql string) error {
	return fmt.Errorf(
		"storm: this statement was not declared at generate time, so it will not run:\n"+
			"  %s\n"+
			"Either it was added since the last 'storm generate', or it was assembled at run "+
			"time — which is the one way a caller's string can reach SQL text, since every "+
			"other query storm issues carries none. Declare it as a package-level var and "+
			"pass values as $1 arguments:\n"+
			"  var Q = storm.SQL[Row](`SELECT ... WHERE tenant = $1`)\n"+
			"  rows, err := Q.Query(ctx, db, tenantID)\n"+
			"then run 'storm generate'.",
		firstLine(sql))
}

// firstLine trims a statement to something an error can carry.
func firstLine(sql string) string {
	s := strings.TrimSpace(sql)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " ..."
	}
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}

// maxPlaceholder finds the highest $n in the statement — the argument count a
// call must supply.
//
// It is a scan, not a parse, so a `$1` inside a string literal or a $tag$ body
// counts when PostgreSQL would read it as text. Teaching it to lex would be
// the wrong repair: the generator PREPAREs every declaration and the SERVER
// reports the real parameter count, so the two are compared at generate time
// and a disagreement fails the build naming both numbers. A guess checked
// against the authority beats a better guess.
func maxPlaceholder(sql string) int {
	max := 0
	for i := 0; i+1 < len(sql); i++ {
		// `$n` is PostgreSQL's and MySQL's spelling of a numbered parameter;
		// `@pn` is SQL Server's, because a parameter there is a NAME and a name
		// may not begin with a digit.
		//
		// Both are counted, and the larger wins. A statement uses one
		// convention or the other — it is one back end's text — so counting
		// both is unambiguous, and it is what lets ONE declaration be checked
		// for arity without knowing which back end it will be generated for.
		j := i + 1
		switch {
		case sql[i] == '$':
		case sql[i] == '@' && sql[j] == 'p':
			j++
		default:
			continue
		}
		n, start := 0, j
		for j < len(sql) && sql[j] >= '0' && sql[j] <= '9' {
			n = n*10 + int(sql[j]-'0')
			j++
		}
		if j > start && n > max {
			max = n
		}
	}
	return max
}
