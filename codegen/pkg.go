// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package codegen

import (
	"fmt"
	"go/format"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gsoultan/storm/v2/schema"
)

// PackageOptions configures a whole-context generation.
type PackageOptions struct {
	// Dir is the output root. One directory per table is created under it.
	Dir string

	// Import is the module path of storm, e.g. "github.com/gsoultan/storm/v2".
	Import string

	// Only restricts generation to these table names. Empty means every table
	// in the schema.
	Only []string

	// DefaultOrder overrides the default ordering per table. A table absent
	// from the map orders by its primary key.
	DefaultOrder map[string][]OrderTerm

	// Budgets scales the fixed per-query buffers for every package in this
	// tree. The zero value is the measured default.
	//
	// Uniform across the tree by construction: a composed statement splices a
	// child package's fragments into a parent's, and two halves sized
	// differently would disagree about how much scratch the splice needs.
	Budgets Budgets

	// Dialect selects the back end for every package in this tree. The zero
	// value is PostgreSQL, so an existing caller keeps its target.
	Dialect Dialect

	// Shapes are the model types this schema was built from. When set, and
	// when Package is set, a compile-time staleness check is emitted: the
	// generated tree stops compiling if a model's fields change without a
	// regenerate, instead of silently missing the column.
	Shapes []ModelShape

	// PackageImport is the import path of the generated tree, e.g.
	// "example.com/app/internal/store". Required when Package is set.
	//
	// It is given rather than derived from Dir: an import path cannot be
	// recovered from a filesystem path without knowing where the module root
	// is, and guessing produces a package that does not compile — which is
	// exactly what the first cut of this did.
	PackageImport string

	// TopStrategy selects the greatest-n-per-group lowering for every table.
	TopStrategy TopStrategy

	// RawScanners are the resolved raw-query scanners to emit into the
	// context package. The generate command resolves them (it owns the
	// database connection); Package only prints.
	RawScanners []RawScanner

	// RawStatements is every storm.SQL and storm.SQLExec statement that
	// PREPAREd cleanly, in sorted order. Emitted as RegisterStatement calls:
	// a statement that is not one of these does not run, which is what keeps
	// a run-time-assembled string from riding on a scanner keyed by row type.
	RawStatements []string

	// RawArgs is the argument count the server reported for each statement
	// in RawStatements, for a back end whose placeholders carry no ordinal
	// (MySQL's `?`). A statement listed here is emitted as
	// RegisterStatementArgs, so a call is checked against the server's count
	// rather than a scan of the text. Nil for every other back end.
	RawArgs map[string]int

	// PlainRawStatements is the subset of RawStatements declared with
	// storm.SQL or storm.SQLExec rather than their Sharded forms — the ones
	// whose call takes a runtime.Executor and so carries no shard.
	//
	// A separate list rather than a flag on RawStatements because that field
	// feeds RegisterStatement, which is a security boundary keyed on TEXT and
	// has no business knowing about shards. This one feeds a refusal.
	PlainRawStatements []string

	// Package is the parent package that holds the context file: the flush
	// order and the Unit constructor. Empty skips it, which is what a
	// single-table generation wants.
	//
	// It is the parent because ordering spans tables, and a table package that
	// imported a sibling would reintroduce the import cycle one-package-per-
	// table exists to avoid. Named plans land here for the same reason.
	Package string
}

// Package renders one Go package per table and returns path → contents, with
// paths relative to Dir. Nothing is written; the caller decides that, so a
// generation that fails partway cannot leave a half-written tree behind.
//
// One package per table, not one package holding every table. That is what
// docs/API.md describes — `user.Row`, `user.Query()`, `user.ID` — and it is
// what keeps generated code readable: inside its own package a table's type is
// just Row, so nothing needs a UserRow / OrgRow prefix. Relations and named
// plans live in the parent package, which imports the table packages; since a
// table package never imports a sibling, a has-many in both directions cannot
// produce an import cycle.
func Package(s *schema.Schema, o PackageOptions) (map[string][]byte, error) {
	if o.Import == "" {
		return nil, fmt.Errorf("codegen: PackageOptions.Import is required")
	}
	if o.Dialect == DialectMongo {
		return nil, fmt.Errorf("codegen: MongoDB is generated by codegen/mongo, not here — " +
			"this package lowers to SQL text, and a document back end shares the plan, not the text")
	}
	// Before anything is emitted: a raw statement that cannot carry a shard
	// must not reach a sharded table. Generating first and refusing later
	// would leave a package on disk that compiles and is wrong.
	if err := refuseUnshardedRawSQL(s, o.PlainRawStatements); err != nil {
		return nil, err
	}

	names := o.Only
	if len(names) == 0 {
		for _, t := range s.Tables {
			names = append(names, t.Name)
		}
	}
	sort.Strings(names) // determinism does not depend on model declaration order

	out := make(map[string][]byte, len(names))
	seen := make(map[string]string, len(names))
	for _, name := range names {
		t := s.Table(name)
		if t == nil {
			return nil, fmt.Errorf("codegen: no table %q in the model", name)
		}
		pkg, err := PackageName(t.GoName, t.Name)
		if err != nil {
			return nil, err
		}
		if prev, dup := seen[pkg]; dup {
			// Two tables landing in one directory would silently overwrite
			// each other; better to name the collision.
			return nil, fmt.Errorf(
				"codegen: tables %q and %q both generate package %q — rename one with t.Name(...)",
				prev, name, pkg)
		}
		seen[pkg] = name

		src, err := File(s, Options{
			Package:         pkg,
			Import:          o.Import,
			Table:           name,
			Dialect:         o.Dialect,
			DefaultOrder:    o.DefaultOrder[name],
			BatchTopColumns: batchTopColumns(s, name, names),
			TopStrategy:     o.TopStrategy,
			Budgets:         o.Budgets,
		})
		if err != nil {
			return nil, err
		}
		out[filepath.Join(pkg, pkg+".gen.go")] = src
	}

	if o.Package != "" {
		if o.PackageImport == "" {
			return nil, fmt.Errorf(
				"codegen: PackageOptions.Package is %q but PackageImport is empty — "+
					"the context file imports the table packages and an import path "+
					"cannot be derived from a directory", o.Package)
		}
		if len(o.Shapes) > 0 {
			shape, err := shapeFile(o.Shapes, o.Package)
			if err != nil {
				return nil, err
			}
			out["shape.gen.go"] = shape
		}

		src, err := contextFile(s, o, names)
		if err != nil {
			return nil, err
		}
		out[o.Package+".gen.go"] = src
	}
	return out, nil
}

// contextFile emits the bounded context's own package: the foreign-key flush
// order, a Unit built over it, and one plan type per relation.
func contextFile(s *schema.Schema, o PackageOptions, names []string) ([]byte, error) {
	rank, err := FlushOrder(s)
	if err != nil {
		return nil, err
	}
	plans, err := relPlansFor(s, names)
	if err != nil {
		return nil, err
	}

	// Emit the body first, then the imports it turned out to need. Emitting a
	// fixed import list instead means importing a table package with no
	// relations, and Go rejects an unused import — which is what the first cut
	// of this did on a nine-table fixture.
	named, err := namedPlansFor(s, names)
	if err != nil {
		return nil, err
	}

	if err := checkPlanNameCollisions(plans, named); err != nil {
		return nil, err
	}

	var body gen
	body.setDialect(o.Dialect, o.Import, s)
	body.emitRelPlans(plans)
	body.emitNamedPlans(named)

	having, err := havingSpecs(loweringFor(o.Dialect), s, names)
	if err != nil {
		return nil, err
	}
	lw := loweringFor(o.Dialect)
	if err := insertSelects(lw, s, names, func(t *schema.Table, rel *schema.Relation) error {
		return body.emitInsertSelect(lw, s, t, rel)
	}); err != nil {
		return nil, err
	}
	for _, h := range having {
		body.emitHaving(h)
		body.emitProbeDeleteBatch(h, lw, s)
		body.emitProbeTake(h, lw, s)
		body.emitProbeUpdateAll(h, s)
		body.emitProbeAggregates(h, s)
		if err := insertSelects(lw, s, names, func(t *schema.Table, rel *schema.Relation) error {
			if rel.Target != h.ParentTable {
				return nil
			}
			return body.emitProbeInsertSelect(h, lw, s, t, rel)
		}); err != nil {
			return nil, err
		}
	}

	joined := narrowedJoins(s, names)
	joinPkgs := map[string]bool{}
	for _, nj := range joined {
		pkgs, err := body.emitNarrowedJoin(lw, s, nj)
		if err != nil {
			return nil, err
		}
		for _, p := range pkgs {
			joinPkgs[p] = true
		}
	}

	// Arc loaders need every variant's package, which only a whole-context
	// generation knows.
	variantPkg := map[string]string{}
	for _, n := range names {
		t := s.Table(n)
		if t == nil {
			continue
		}
		pkg, err := PackageName(t.GoName, t.Name)
		if err != nil {
			return nil, err
		}
		variantPkg[t.Name] = pkg
	}
	// Every package an arc loader names has to be imported. Collected as the
	// loaders are emitted, for the same reason the plan packages are: a fixed
	// list imports something with no arc and Go rejects an unused import.
	arcPkgs := map[string]bool{}
	arcOwners := 0
	for _, n := range names {
		t := s.Table(n)
		if t == nil || len(t.Arcs) == 0 {
			continue
		}
		owner, err := PackageName(t.GoName, t.Name)
		if err != nil {
			return nil, err
		}
		for _, arc := range t.Arcs {
			missing := ""
			for _, v := range arc.Variants {
				if variantPkg[v.Table] == "" {
					missing = v.Table
				}
			}
			if missing != "" {
				return nil, fmt.Errorf(
					"codegen: table %s arc %s has variant table %s outside this context — "+
						"an arc loader must be able to name every variant",
					t.Name, arc.Field, missing)
			}
			body.arcLoader(owner, t, arc, variantPkg)
			arcPkgs[owner] = true
			for _, v := range arc.Variants {
				arcPkgs[variantPkg[v.Table]] = true
			}
			arcOwners++
		}
	}
	rawScanners, err := dedupeRawScanners(o.RawScanners)
	if err != nil {
		return nil, err
	}
	// Unions before the raw scanners, for no reason but reading order: they
	// are the last DECLARED read, and storm.SQL is the escape hatch below.
	for _, u := range s.Unions {
		body.emitUnion(u)
	}
	body.emitRawScanners(rawScanners, sortedUnique(o.RawStatements), o.RawArgs)
	locks, lockable := body.emitTableLocks(lw, s, names)
	for _, h := range having {
		arcPkgs[h.ParentPkg] = true
		arcPkgs[h.ChildPkg] = true
	}
	for p := range joinPkgs {
		arcPkgs[p] = true
	}
	if body.err != nil {
		return nil, body.err
	}

	var g gen
	g.setDialect(o.Dialect, o.Import, s)
	g.p("// Code generated by storm %s. DO NOT EDIT.", Version())
	g.p("// source: bounded context %s", o.Package)
	g.p("")
	g.p("package %s", o.Package)
	g.p("")
	g.p("import (")
	if len(plans) > 0 || len(named) > 0 || arcOwners > 0 || len(having) > 0 || len(s.Unions) > 0 || locks || len(joined) > 0 {
		g.p("\t%q", "context")
		if lockable || len(joined) > 0 {
			g.p("\t%q", "errors")
		}
		if anyToOne(plans) || anyNamedToOne(named) {
			g.p("\t%q", "fmt")
		}
		if locks {
			g.p("\t%q", "strconv")
		}
		g.p("")
	}
	// A union's row is scalars, so the context package can need "time" for a
	// timestamp column even when nothing else there does.
	if unionsNeedTime(s.Unions) || locks {
		g.p("\t%q", "time")
		g.p("")
	}
	g.p("\t%q", o.Import+"/runtime")
	if anySharded(s) {
		g.p("\t%q", o.Import+"/runtime/shard")
	}
	// The decoder family, when it is not `runtime` itself AND the body calls
	// it. This file holds the HAVING counters, which decode an int8 — and the
	// table packages' header emitted this import while this one did not, so a
	// family whose Int8 is not runtime's produced a package that could not
	// compile. Importing it unconditionally fixed that and broke the reverse:
	// a context whose only cross-package read is an arc loader calls each
	// variant's Scan and no decoder at all, and Go rejects the unused import
	// on every family but PostgreSQL's. The body is already emitted, so the
	// question is asked of what it turned out to need.
	if imp := g.dec.family(); imp != "" && strings.Contains(body.buf.String(), g.dec.pkg+".") {
		g.p("\t%q", imp)
	}
	for _, pkg := range planPackages(plans, named, arcPkgs) {
		g.p("\t%q", o.PackageImport+"/"+pkg)
	}
	if len(o.RawScanners) > 0 {
		g.p("")
		g.p("\t%q", o.Import)
		seenTI := map[string]bool{}
		for _, rs := range o.RawScanners {
			if !seenTI[rs.TypeImport] {
				seenTI[rs.TypeImport] = true
				// Alias when the declared package name differs from the
				// directory, or the plain import would bind a different
				// identifier than the scanner bodies use.
				if base := rs.TypeImport[strings.LastIndex(rs.TypeImport, "/")+1:]; base != rs.TypePkg {
					g.p("\t%s %q", rs.TypePkg, rs.TypeImport)
				} else {
					g.p("\t%q", rs.TypeImport)
				}
			}
		}
	}
	g.p(")")
	g.p("")
	if anySharded(s) {
		// In a sharded context NewUnit returns a *shard.Unit, so this file can
		// name `runtime` nowhere else — a context of one sharded table and no
		// plans or HAVING counters imported it and did not use it, which does
		// not compile. The same keepalive the table packages' header uses.
		g.p("var _ = runtime.BatchOp{}")
		g.p("")
	}
	g.p("// FlushOrder ranks tables so that every table's foreign-key targets rank")
	g.p("// strictly lower. It is computed at generate time from the model, so no")
	g.p("// runtime code inspects a schema and no constraint has to be deferred for")
	g.p("// a graph write to succeed.")
	g.p("var FlushOrder = map[string]int{")
	ordered := make([]string, 0, len(rank))
	for _, n := range names {
		if _, ok := rank[n]; ok {
			ordered = append(ordered, n)
		}
	}
	sort.Slice(ordered, func(i, j int) bool { return rank[ordered[i]] < rank[ordered[j]] })
	for _, n := range ordered {
		g.p("\t%q: %d,", n, rank[n])
	}
	g.p("}")
	g.p("")
	g.p("// NewUnit stages writes across this context and flushes them in foreign-key")
	g.p("// order as one round trip.")
	if anySharded(s) {
		// A context holding even ONE sharded table gets the shard-checking
		// unit, and its Add takes the Bound the write is for.
		//
		// Not "the sharded tables get one and the rest keep the plain one":
		// a unit spans the context, the ops it stages are plain BatchOps that
		// carry no shard, and a runtime.Unit handed a sharded table's op
		// would flush it to whichever executor Flush was called with. The
		// cost is that an all-unsharded write in a sharded context also names
		// a shard; the alternative is a unit that silently does not check.
		g.p("//")
		g.p("// This context contains a sharded table, so Add takes the shard.Bound the")
		g.p("// write belongs to and refuses a second one — a unit of work is one shard,")
		g.p("// because a transaction is.")
		g.p("func NewUnit() *shard.Unit { return shard.NewUnit(FlushOrder) }")
	} else {
		g.p("func NewUnit() *runtime.Unit { return runtime.NewUnit(FlushOrder) }")
	}
	g.p("")
	if len(plans) > 0 || len(named) > 0 {
		g.p("// defaultChildLimit caps a relation load. Any constant is arbitrary — too")
		g.p("// low truncates a legitimate load, too high is the unbounded read the dba")
		g.p("// profile vetoes — so what is settled here is only the BEHAVIOUR on")
		g.p("// reaching it: an error, never a partial result. Override per plan with")
		g.p("// ChildLimit.")
		g.p("const defaultChildLimit = 1 << 20")
		g.p("")
	}
	g.buf.Write(body.buf.Bytes())

	src, err := format.Source(g.buf.Bytes())
	if err != nil {
		return g.buf.Bytes(), fmt.Errorf("codegen: context file does not parse: %w", err)
	}
	return src, nil
}

// checkPlanNameCollisions catches a DECLARED plan whose generated type name is
// already taken by the automatic per-relation tier.
//
// Both tiers land in one package and both derive a name from the parent: the
// relation tier emits Order + "With" + Lines, and a plan declared as
// p.Named("WithLines") emits Order + "WithLines". They are the same identifier,
// so the generated context package does not compile — and the error surfaces
// in a file the developer did not write, naming a type they never typed.
//
// The declaration is also redundant when it collides: the relation tier already
// provides exactly that plan, for free, with a per-child Order and Top the
// declared one does not have. So the fix is to delete it, and the message says
// so.
func checkPlanNameCollisions(plans []relPlan, named []namedPlan) error {
	byName := make(map[string]*relPlan, len(plans))
	for i := range plans {
		byName[plans[i].Name] = &plans[i]
	}
	for _, np := range named {
		rp, clash := byName[np.Name]
		if !clash {
			continue
		}
		return fmt.Errorf(
			"codegen: table %s declares a plan named %q, but %s is already generated "+
				"for the %s relation\n"+
				"       every relation gets a plan of its own automatically — delete the "+
				"declaration and call %s(), or name the declared plan something else",
			np.parent.Name, strings.TrimPrefix(np.Name, exportName(np.parent.GoName)),
			np.Name, rp.rel.Field, np.Name)
	}
	return nil
}

// planPackages is every table package the plan layer names, sorted.
func planPackages(plans []relPlan, named []namedPlan, extra map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(pkgs ...string) {
		for _, pkg := range pkgs {
			if pkg != "" && !seen[pkg] {
				seen[pkg] = true
				out = append(out, pkg)
			}
		}
	}
	// LinkPkg is empty for every shape but a many-to-many, and add skips "".
	// A plan that loads through a join table names three packages, not two.
	for _, p := range plans {
		add(p.ParentPkg, p.ChildPkg, p.LinkPkg)
	}
	for _, np := range named {
		add(np.ParentPkg)
		for _, m := range np.members {
			add(m.ChildPkg, m.LinkPkg)
			for _, sub := range m.Nested {
				add(sub.ChildPkg, sub.LinkPkg)
			}
		}
	}
	for pkg := range extra {
		add(pkg)
	}
	sort.Strings(out)
	return out
}

func anyNamedToOne(named []namedPlan) bool {
	for _, np := range named {
		for _, m := range np.members {
			if !m.rel.ToMany {
				return true
			}
		}
	}
	return false
}

func anyToOne(plans []relPlan) bool {
	for _, p := range plans {
		if !p.rel.ToMany {
			return true
		}
	}
	return false
}

// PackageName is the Go package a table generates into: the model type in
// lower case, so table "users" (from type User) becomes package "user".
//
// It uses the Go name rather than de-pluralising the table name, because
// pluralisation is not invertible — "users" → "user" is easy, "addresses" →
// "addres" is wrong, and English has no rule to appeal to. A table from
// introspection has no Go name, so it falls back to the table name and says so
// if that is not a usable identifier.
func PackageName(goName, table string) (string, error) {
	src := goName
	if src == "" {
		src = table
	}
	pkg := strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		default:
			return -1 // _ and - are legal in a path but not idiomatic in a package name
		}
	}, src)
	if pkg == "" || (pkg[0] >= '0' && pkg[0] <= '9') {
		return "", fmt.Errorf(
			"codegen: table %q has no usable package name (from %q) — set one with t.Name(...)",
			table, src)
	}
	if isGoKeyword(pkg) {
		return "", fmt.Errorf(
			"codegen: table %q generates package %q, which is a Go keyword — rename the model or the table",
			table, pkg)
	}
	return pkg, nil
}

func isGoKeyword(s string) bool {
	switch s {
	case "break", "case", "chan", "const", "continue", "default", "defer", "else",
		"fallthrough", "for", "func", "go", "goto", "if", "import", "interface",
		"map", "package", "range", "return", "select", "struct", "switch", "type", "var":
		return true
	}
	return false
}

// batchTopColumns is every column of table that a has-many relation loads it
// by — the partition columns of a per-parent limited fetch.
//
// Computed here rather than in File because a table cannot see the relations
// pointing AT it: the relation is declared on the parent, and only a
// whole-context generation has both ends.
func batchTopColumns(s *schema.Schema, table string, in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, name := range in {
		t := s.Table(name)
		if t == nil {
			continue
		}
		for _, rel := range t.Relations {
			if !rel.ToMany || rel.Target != table {
				continue
			}
			// A many-to-many is not batched by a column on the far side —
			// there is none. Its parent key lives on the join table, and the
			// loader reads that first. Left in, rel.Column is "" and the
			// generator asks for a column named nothing.
			if rel.Link != "" {
				continue
			}
			if !seen[rel.Column] {
				seen[rel.Column] = true
				out = append(out, rel.Column)
			}
		}
	}
	sort.Strings(out)
	return out
}

// emitTableLocks emits LockTimeout, on a back end whose lock timeout is a
// statement inside the transaction, and LockTables over the tables the model
// declares Lockable, and reports whether it emitted each.
//
// A sweep that must not race the writers of two tables locks both, in one
// statement and in the order named, so it waits for every transaction already
// writing them and holds new ones off until it commits. A queue that would
// rather fail than wait bounds the wait instead.
func (g *gen) emitTableLocks(lw lowering, s *schema.Schema, names []string) (timeout, tables bool) {
	if lw.LockTimeout == nil {
		return false, false
	}
	g.p("const lockTimeoutSQL = %q", lw.LockTimeout())
	g.p("")
	g.p("// LockTimeout bounds how long each later statement of this transaction")
	g.p("// waits for a lock: past it the statement fails rather than waits. Zero")
	g.p("// or less waits for ever. It ends with the transaction, and outside one")
	g.p("// with the statement, so it cannot leak onto a pooled connection.")
	g.p("func LockTimeout(ctx context.Context, ex %s, d time.Duration) error {", g.execType())
	g.p("\tms := d.Milliseconds()")
	g.p("\tif d > 0 && ms == 0 {")
	g.p("\t\tms = 1 // a positive wait shorter than the unit is not \"for ever\"")
	g.p("\t}")
	g.p("\tif ms < 0 {")
	g.p("\t\tms = 0")
	g.p("\t}")
	g.p("\t_, err := ex.Exec(ctx, lockTimeoutSQL, []any{strconv.FormatInt(ms, 10)})")
	g.p("\treturn err")
	g.p("}")
	g.p("")
	var lockable []*schema.Table
	for _, n := range names {
		if t := s.Table(n); t != nil && t.Lockable {
			lockable = append(lockable, t)
		}
	}
	if len(lockable) == 0 || lw.LockTables == nil {
		// A back end with a lock timeout and no LOCK TABLE — CockroachDB —
		// has LockTimeout and no LockTables.
		return true, false
	}
	open, sep, modes := lw.LockTables()
	g.p("// Table names a table this context's model declares Lockable.")
	g.p("type Table uint8")
	g.p("")
	g.p("const (")
	for i, t := range lockable {
		if i == 0 {
			g.p("\tTable%s Table = iota + 1", exportName(t.GoName))
			continue
		}
		g.p("\tTable%s", exportName(t.GoName))
	}
	g.p(")")
	g.p("")
	g.p("var tableIdents = [...]string{")
	g.p("\t\"\",")
	for _, t := range lockable {
		g.p("\t%q,", lw.Ident(t.Name))
	}
	g.p("}")
	g.p("")
	g.p("// TableLock is the mode LockTables takes, weakest first.")
	g.p("type TableLock uint8")
	g.p("")
	g.p("const (")
	for i, m := range []string{"AccessShare", "RowShare", "RowExclusive", "ShareUpdateExclusive",
		"Share", "ShareRowExclusive", "Exclusive", "AccessExclusive"}[:len(modes)] {
		if i == 0 {
			g.p("\tLock%s TableLock = iota + 1", m)
			continue
		}
		g.p("\tLock%s", m)
	}
	g.p(")")
	g.p("")
	g.p("const (")
	g.p("\tlockTablesOpen = %q", open)
	g.p("\tlockTablesSep  = %q", sep)
	g.p(")")
	g.p("")
	g.p("var tableLockModes = [...]string{")
	for _, m := range modes {
		g.p("\t%q,", m)
	}
	g.p("}")
	g.p("")
	g.p("var errLockTables = errors.New(%q)", "storm: LockTables wants a mode and at least one table of this context")
	g.p("")
	g.p("// LockTables locks each table in mode, in the order named, until the")
	g.p("// transaction ends: it waits for every transaction holding a lock that")
	g.p("// conflicts, and holds off every one that asks for one after it. Run it")
	g.p("// inside a transaction; outside one the lock ends with the statement.")
	g.p("func LockTables(ctx context.Context, ex %s, mode TableLock, tables ...Table) error {", g.execType())
	g.p("\tif mode == 0 || int(mode) > len(tableLockModes) || len(tables) == 0 {")
	g.p("\t\treturn errLockTables")
	g.p("\t}")
	g.p("\tsql := lockTablesOpen")
	g.p("\tfor i, t := range tables {")
	g.p("\t\tif t == 0 || int(t) >= len(tableIdents) {")
	g.p("\t\t\treturn errLockTables")
	g.p("\t\t}")
	g.p("\t\tif i > 0 {")
	g.p("\t\t\tsql += lockTablesSep")
	g.p("\t\t}")
	g.p("\t\tsql += tableIdents[t]")
	g.p("\t}")
	g.p("\t_, err := ex.Exec(ctx, sql+tableLockModes[mode-1], nil)")
	g.p("\treturn err")
	g.p("}")
	g.p("")
	return true, true
}
