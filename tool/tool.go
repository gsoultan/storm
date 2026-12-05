// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package tool is the developer-facing command set — render DDL, diff a
// migration, generate packages, and verify that model, generated code,
// migrations and the live database all still agree — as a LIBRARY.
//
// It is a library because the commands need your models, and a binary
// installed from this repository cannot see them: storm resolves field
// pointers by offset, so the tool has to LINK against your models rather than
// read them.
//
// That requirement is unchanged, but it is no longer yours to satisfy. The
// storm binary discovers your models by parsing (tool/discover), synthesizes
// the main below itself, runs it, and removes it (tool/bootstrap) — so
// `storm generate`, `storm verify -pending` and `storm lint` work against YOUR
// schema with nothing to write. See ADR-0006.
//
// Calling Main yourself is still supported, and is the answer when discovery's
// rules would not find your models:
//
//	package main
//
//	import (
//		"github.com/gsoultan/storm/v2/tool"
//		"example.com/app/model"
//	)
//
//	func main() { tool.Main(model.All(), model.Queries()) }
//
// Both paths generate byte-identical code.
//
// storm never applies DDL. Every command either prints SQL or exits non-zero.
package tool

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gsoultan/caduceus"
	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/codegen/mongo"
	"github.com/gsoultan/storm/v2/compile/chddl"
	"github.com/gsoultan/storm/v2/compile/cqlddl"
	"github.com/gsoultan/storm/v2/compile/crdbddl"
	"github.com/gsoultan/storm/v2/compile/liteddl"
	"github.com/gsoultan/storm/v2/compile/mgddl"
	"github.com/gsoultan/storm/v2/compile/msddl"
	"github.com/gsoultan/storm/v2/compile/myddl"
	"github.com/gsoultan/storm/v2/compile/oraddl"
	"github.com/gsoultan/storm/v2/compile/pgddl"
	"github.com/gsoultan/storm/v2/migrate"
	"github.com/gsoultan/storm/v2/migrate/sum"
	"github.com/gsoultan/storm/v2/runtime/caduceusdrv"
	"github.com/gsoultan/storm/v2/schema"
	"github.com/gsoultan/storm/v2/schema/pg"
	"github.com/gsoultan/storm/v2/tool/litetool"
	"github.com/gsoultan/storm/v2/tool/mstool"
	"github.com/gsoultan/storm/v2/tool/mytool"
	"github.com/gsoultan/storm/v2/tool/oratool"
)

// modulePath is storm's own import path, which generated code imports for the
// runtime. It is a constant because a generated package that pointed at a fork
// or a stale vendor copy would compile and be subtly wrong.
const modulePath = "github.com/gsoultan/storm/v2"

// hostModule reads the module path of the module being generated INTO — the
// caller's, not storm's.
//
// Generated packages import each other (the context package imports one
// package per table), so those imports have to spell the host module's path.
// This used to be storm's own constant, which meant `generate` emitted
// `github.com/gsoultan/storm/v2/internal/store/user` into somebody else's
// module and produced code that could not compile. It went unnoticed because
// every generation that ever ran was inside this repository, where the wrong
// answer is the right one — which is exactly the bug a first outside user
// finds in their first five minutes.
func hostModule(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "module") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "module"))
		if rest == "" || rest == "(" {
			continue // `module (` blocks do not exist, but do not guess
		}
		if i := strings.Index(rest, "//"); i >= 0 {
			rest = strings.TrimSpace(rest[:i])
		}
		return strings.Trim(rest, "\"`"), nil
	}
	return "", fmt.Errorf("no module directive in %s/go.mod — generated packages import each other and need the module path", root)
}

// Models is the model set the commands operate on. Main sets it; it stays a
// package variable rather than a parameter threaded through twenty functions
// because every command needs it and none of them may choose a different one.
var Models []any

// RawQueries is every storm.SQL[T] and storm.SQLExec declaration that wants a
// generated scanner and build-time validation.
var RawQueries []storm.RawDecl

const usage = `storm — a compile-time ORM for PostgreSQL

usage:
  storm ddl                       print CREATE statements for the model
  storm diff   <name>             write a migration from the live schema to the model
  storm verify                    fail if the database has drifted from the model
  storm verify -stale [dir]       fail if generated code is stale
                                  (needs no database unless you declare storm.SQL)
  storm verify -pending           fail if the model has changes no migration carries
  storm verify -sum               fail if a migration was edited, added or removed behind
                                  storm.sum's back, or two share a version (no database)
  storm sum                       record the migrations directory in storm.sum as it stands
  storm import                    print the model implied by an existing database
  storm generate [dir]            emit one Go package per table (default internal/store)
                                  -raw-schema live validates raw SQL against the
                                  connected database rather than a scratch apply
                                  of the model, for schemas whose truth is
                                  migrations (functions, views the model omits)
  storm watch <dir>               regenerate on save; leave it running while you edit
  storm models                    what discovery found, and which rule matched
  storm portable <dialect>        fail if the model does not port (mysql, mariadb, mssql, oracle, sqlite, cockroach, clickhouse, cassandra, mongo)
  storm lint                      cost every named plan in round trips; fail over the budget
  storm explain                   plan every statement; flag large seq scans (PostgreSQL 16+)

flags:
  -dialect    the engine to generate for: postgres (default), mysql, mariadb, mssql, oracle, sqlite, cockroach, clickhouse, cassandra, mongo.
              ddl and generate honour it; diff, verify, explain and import
              read a live PostgreSQL catalogue and have no other form
  -dsn        PostgreSQL connection string (or $STORM_DSN)
  -schema     namespace to read/write (default "public")
  -out        migrations directory (default "db/migrations")
  -allow-destructive
              permit steps that can lose data; without it, diff refuses
  -concurrently
              diff: build and drop indexes on existing tables CONCURRENTLY,
              each in a migration file of its own, outside a transaction; add
              foreign keys and checks to existing tables NOT VALID, then VALIDATE
              them in a file of their own, so no step blocks the table's writers
  -replay     diff: build on what the migrations directory produces, replayed into a
              scratch namespace, instead of on the live schema at -dsn
  -down       diff: write a .down.sql beside every .up.sql, undoing it
  -dry-run    diff: print the files instead of writing them
`

// Main is the whole tool: register your models and hand it the command line.
// It exits the process, because a developer tool that returned an error for
// its caller to print would have two error formats.
func Main(models []any, queries []storm.RawDecl) {
	Models, RawQueries = models, queries
	if err := Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "storm: "+err.Error())
		os.Exit(1)
	}
}

// Run executes one command against the registered models. Exported for tests
// and for a caller that wants to embed the tool in a larger command.
func Run(args []string) error { return run(args) }

func run(args []string) error {
	// The command comes first and the flags follow it, which is what everyone
	// expects and what `flag` does not do on its own: Parse stops at the first
	// non-flag argument, so parsing the whole slice leaves every flag after the
	// subcommand unread. `storm verify -stale` silently became `storm verify`
	// and asked for a database.
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("no command given")
	}
	cmd, args := args[0], args[1:]

	fs := flag.NewFlagSet("storm "+cmd, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	dsn := fs.String("dsn", os.Getenv("STORM_DSN"), "PostgreSQL connection string")
	ns := fs.String("schema", "public", "namespace")
	out := fs.String("out", "db/migrations", "migrations directory")
	allowDestructive := fs.Bool("allow-destructive", false, "permit data-losing steps")
	concurrently := fs.Bool("concurrently", false,
		"diff: build and drop indexes on existing tables CONCURRENTLY, each in a migration file of its own")
	stale := fs.Bool("stale", false, "verify generated code against the model instead of the database")
	rawSchema := fs.String("raw-schema", string(RawAgainstModel),
		"validate raw SQL declarations against \"model\" (a scratch apply) or \"live\" (the connected database)")
	maxTrips := fs.Int("max-round-trips", 4, "lint: the most round trips a named plan may cost")
	maxSeqRows := fs.Int("max-seq-rows", 10000, "explain: flag a seq scan the planner sizes at or above this")
	pending := fs.Bool("pending", false, "verify the model against the migrations directory instead of the database")
	sumOnly := fs.Bool("sum", false, "verify: check the migrations directory against its storm.sum; needs no database")
	replay := fs.Bool("replay", false,
		"diff: compute the migration from what the migrations directory builds, replayed into a scratch namespace, not from the live schema")
	down := fs.Bool("down", false, "diff: write a .down.sql beside each .up.sql that undoes it")
	dryRun := fs.Bool("dry-run", false, "diff: print the files it would write, and write nothing")
	dialectName := fs.String("dialect", "postgres",
		"the engine to generate for: postgres, mysql, mariadb, mssql, oracle, sqlite, cockroach, clickhouse, cassandra or mongo")
	// Flags may appear ANYWHERE, including after a positional argument.
	//
	// Go's flag package stops at the first non-flag, so `storm diff init
	// -schema mine` parses no flags at all and -schema silently keeps its
	// default of "public". For -allow-destructive that fails safe; for -schema
	// it means diffing the wrong namespace and proposing to drop objects that
	// belong to it. That is a data-availability incident caused by argument
	// order, which is not a trade worth making to save this loop.
	var positional []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return err
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}
	arg := func(i int) string {
		if i < len(positional) {
			return positional[i]
		}
		return ""
	}
	nargs := len(positional)
	// `import` prints the model implied by an existing database, so it is the
	// one command that has to run BEFORE a model exists. Building here refused
	// it for lacking the very thing it produces — and refused it with "no
	// models registered — this binary is a template", which sends an adopter
	// off to write by hand the file they just asked storm to write for them.
	tgt, err := parseDialect(*dialectName)
	if err != nil {
		return err
	}
	// The integrity file is about files, not about any engine or any model:
	// these two run before either is looked at, so they work in a CI step
	// that has neither a database nor a registered model.
	switch {
	case cmd == "sum":
		// The deliberate edit's way through: rehash the directory as it now
		// stands. Nothing else rewrites storm.sum except a diff that adds a
		// migration, and that refuses a directory that disagrees with it.
		s, err := migratesum.Write(*out)
		if err != nil {
			return err
		}
		fmt.Printf("→ %s (%d file(s))\n", filepath.Join(*out, migratesum.File), len(s.Entries))
		return nil

	case cmd == "verify" && *sumOnly:
		err := migratesum.Check(*out)
		if errors.Is(err, migratesum.ErrNoSum) {
			return fmt.Errorf("%w: run `storm sum` to record the directory as it stands", err)
		}
		if err != nil {
			return err
		}
		fmt.Printf("✓ %s matches every migration in %s\n", migratesum.File, *out)
		return nil
	}
	// Migrations, drift, EXPLAIN and import all read a live PostgreSQL
	// catalogue through caduceus. Refusing here is better than connecting: a MySQL
	// DSN handed to `storm diff` would fail somewhere deep with a message about
	// pg_namespace, and the fix — that the command has no MySQL form — would
	// not be in it.
	if tgt.dialect == codegen.DialectMSSQL && cmd == "import" {
		// The one of these SQL Server has: schema/mssql reads sys.tables and
		// friends, which is what `import` needs and what the others need MORE
		// than — a diff also needs a migration runner, and automigrate needs
		// transactional DDL AND a plan engine that speaks this catalogue.
		src, err := mstool.ImportModel(*dsn, *ns, modulePath)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(src)
		return err
	}
	// Oracle is SQL-ONLY so far, and the boundary is drawn here rather than
	// discovered in a generated package that will not link. `storm ddl` and
	// `storm portable` work — compile/oraddl and compile/oracle are complete
	// and gated against a live server — and everything that needs a RUNTIME
	// does not.
	if tgt.dialect == codegen.DialectOracle {
		switch cmd {
		case "import":
			// The on-ramp: read the catalogue, print the Go model it implies.
			// The DRIVER is the adopter's — see tool/bootstrap, which
			// blank-imports it into the bootstrap rather than linking every
			// driver into a prebuilt storm binary.
			src, err := oratool.ImportModel(context.Background(), *dsn, *ns, modulePath)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(src)
			return err
		case "explain", "watch":
			// explain needs a PLAN reader — Oracle's is EXPLAIN PLAN FOR plus
			// DBMS_XPLAN, which is a different shape from EXPLAIN (FORMAT
			// JSON) and not a translation. watch is generate in a loop and
			// will follow it for free.
			return fmt.Errorf(
				"storm %s has no Oracle form yet; `storm diff`, `storm verify`, "+
					"`storm import`, `storm generate` and `storm ddl` all work for "+
					"-dialect oracle", cmd)
		}
	}
	// SQLite has every one of them but explain and watch: schema/sqlite reads
	// the database file back, and migrate rebuilds tables for what SQLite has
	// no ALTER for. -dsn is the file's path.
	if tgt.dialect == codegen.DialectSQLite {
		switch cmd {
		case "import":
			src, err := litetool.ImportModel(context.Background(), *dsn, modulePath)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(src)
			return err
		case "explain", "watch":
			return fmt.Errorf(
				"storm %s has no SQLite form yet; `storm diff`, `storm verify`, "+
					"`storm import`, `storm generate` and `storm ddl` all work for "+
					"-dialect sqlite", cmd)
		}
	}
	if tgt.dialect != codegen.DialectPostgres {
		refuse := func() error {
			return fmt.Errorf("storm %s reads a live PostgreSQL catalogue and has no %s form; "+
				"apply the DDL from `storm ddl -dialect %s` with your own migration tool",
				cmd, *dialectName, *dialectName)
		}
		switch cmd {
		case "explain", "import", "watch":
			return refuse()
		case "diff", "verify":
			// These have a SQL Server form and an Oracle one — migrate's DDL
			// seam plus each target's introspector — and nothing else does.
			if tgt.dialect != codegen.DialectMSSQL && tgt.dialect != codegen.DialectOracle &&
				tgt.dialect != codegen.DialectSQLite {
				return refuse()
			}
		}
	}

	var model *schema.Schema
	if cmd != "import" {
		var err error
		if model, err = buildModel(); err != nil {
			return err
		}
		// Where each model was declared, so a refusal can name a line. Best
		// effort and never fatal — see tool/positions.go.
		annotate(model)
		// What the model says for one engine's sake — a prefix length, an
		// invisible index, a partial unique — is refused before anything emits
		// SQL that quietly means something else on the target actually chosen.
		if cmd != "portable" {
			if err := tgt.check(model); err != nil {
				return err
			}
		}
	}

	switch cmd {
	case "ddl":
		out, err := tgt.ddl(model)
		if err != nil {
			return err
		}
		fmt.Print(out)
		return nil

	case "diff":
		if nargs < 1 {
			return errors.New("diff needs a name: storm diff add_user_status")
		}
		return diff(tgt.dialect, *dsn, *ns, *out, arg(0), model, diffOptions{
			allowDestructive: *allowDestructive, concurrently: *concurrently,
			replay: *replay, down: *down, dryRun: *dryRun,
		})

	case "explain":
		return explain(*dsn, *ns, model, *maxSeqRows)

	case "lint":
		return lint(model, *maxTrips)

	case "generate":
		dir := "internal/store"
		if nargs > 0 {
			dir = arg(0)
		}
		against, err := parseRawSchema(*rawSchema)
		if err != nil {
			return err
		}
		if len(RawQueries) > 0 && !rawCheckable(tgt.dialect) {
			// storm.SQL's safety has one source: a REAL SERVER of the target's
			// own kind types every declared statement before it reaches the
			// allow-list. PostgreSQL does that through PREPARE, SQL Server
			// through sp_describe_first_result_set, and MySQL and MariaDB
			// through COM_STMT_PREPARE, and SQLite and Oracle through the
			// linked driver against a scratch schema (tool/rawprobe). MongoDB
			// has no SQL to check.
			//
			// Validating one dialect's SQL against another would accept text
			// that fails on the target, which is worse than refusing.
			return fmt.Errorf("%d raw storm.SQL declaration(s) are registered, and they are "+
				"validated by a server of the TARGET's kind; storm has no such check for %s "+
				"yet, and generating would ship them unchecked",
				len(RawQueries), *dialectName)
		}
		return generate(dir, model, *dsn, against, tgt.dialect)

	case "portable":
		if nargs == 0 {
			return errors.New("portable needs a dialect: storm portable mysql")
		}
		return portable(arg(0), model)

	case "verify":
		if *pending {
			return verifyPending(tgt.dialect, *dsn, *out, model)
		}
		if *stale {
			dir := "internal/store"
			if nargs > 0 {
				dir = arg(0)
			}
			against, err := parseRawSchema(*rawSchema)
			if err != nil {
				return err
			}
			return verifyStale(*dsn, dir, model, against, tgt.dialect)
		}
		return verify(tgt.dialect, *dsn, *ns, model)

	case "import":
		return importSchema(*dsn, *ns)

	default:
		fs.Usage()
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func buildModel() (*schema.Schema, error) {
	// No models AND no raw declarations means the binary was never pointed at
	// a module — the template case the message describes.
	//
	// No models but SOME raw declarations is a real shape, and refusing it was
	// wrong: a context can consist entirely of statements that belong to no
	// table. Advisory locks are the example that found this — pg_advisory_lock
	// is not a read of anything, and a context that only takes locks still
	// needs its scanners generated and its statements registered.
	if len(Models) == 0 && len(RawQueries) == 0 {
		return nil, errors.New(
			"no models registered — this binary is a template; generate one for your module\n" +
				"       (see docs/EXAMPLE.md §2)")
	}
	return storm.Build(Models...)
}

func connect(dsn string) (*caduceus.Conn, context.Context, func(), error) {
	if dsn == "" {
		return nil, nil, nil, errors.New("no -dsn and no $STORM_DSN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	c, err := caduceusdrv.Connect(ctx, dsn)
	if err != nil {
		cancel()
		return nil, nil, nil, err
	}
	return c, ctx, func() { c.Close(ctx); cancel() }, nil
}

// moduleRoot walks up from the working directory to the go.mod.
// resolveOutDir pins an output directory to the module: the absolute path to
// write to, and the module-relative path the IMPORT is built from. One
// function because generate and verify -stale must agree byte-for-byte — the
// first split between them reported freshly-generated code as stale.
func resolveOutDir(dir string) (absDir, rel, hostMod string, err error) {
	root, err := moduleRoot()
	if err != nil {
		return "", "", "", err
	}
	hostMod, err = hostModule(root)
	if err != nil {
		return "", "", "", err
	}
	abs := dir
	if !filepath.IsAbs(abs) {
		if abs, err = filepath.Abs(dir); err != nil {
			return "", "", "", err
		}
	}
	// Resolve symlinks on both sides before comparing. On macOS /tmp is a
	// symlink to /private/tmp, so an output directory under it looks "outside
	// the module" to a plain string comparison — a confusing refusal for a
	// path that is plainly inside.
	abs, root = resolveSymlinks(abs), resolveSymlinks(root)
	rel, err = filepath.Rel(root, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", "", "", fmt.Errorf(
			"the output directory %s is outside this module — generated code's import "+
				"path cannot point outside it; use a directory under %s", dir, root)
	}
	return filepath.Join(root, rel), rel, hostMod, nil
}

// resolveSymlinks resolves the deepest EXISTING ancestor of a path and
// re-appends the rest.
//
// Plain EvalSymlinks fails on a path that does not exist, which an output
// directory usually does not yet — and resolving only one side of the
// comparison is worse than resolving neither, because then the two sides
// disagree about /tmp vs /private/tmp.
func resolveSymlinks(path string) string {
	var trailing []string
	cur := path
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(trailing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, trailing[i])
			}
			return resolved
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return path // nothing along the way exists; leave it alone
		}
		trailing = append(trailing, filepath.Base(cur))
		cur = parent
	}
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no go.mod above the working directory — run storm inside the module")
		}
		dir = parent
	}
}

// prepareRawQueries PREPAREs every registered storm.SQL declaration against
// the MODEL and resolves its scanner.
//
// Against the model, not the live schema: the model DDL is applied to a
// scratch namespace first, so a drifted dev database cannot vouch for a query
// the model would reject — and no pre-existing schema is needed at all, only a
// PostgreSQL server, which is what makes this workable in CI.
// RawSchema selects what a raw declaration is PREPAREd against.
type RawSchema string

const (
	// RawAgainstModel applies the model to a scratch schema and validates
	// there, so the MODEL vouches for every statement and a drifted
	// development database cannot make a broken query look fine. The default,
	// and the right answer whenever the model describes everything a query
	// touches.
	RawAgainstModel RawSchema = "model"

	// RawAgainstLive validates against the connected database as it is.
	//
	// It exists because the first adopter needed it and could not use the
	// tool without it: anubis's queries call SQL functions (`authorize()`)
	// and read tables its storm model deliberately does not describe — the
	// model there is a PROJECTION of a schema whose source of truth is
	// migrations. Under RawAgainstModel every one of those statements fails
	// to prepare, which is correct and useless.
	//
	// The cost is stated rather than hidden: the model no longer vouches for
	// these statements, so a development database that has drifted from
	// migrations will happily validate a query production cannot run. Point
	// it at a database built by applying migrations from scratch — which is
	// what CI has anyway.
	RawAgainstLive RawSchema = "live"
)

// prepareRawFor validates every declared storm.SQL against the target it will
// run on.
//
// AGAINST THE TARGET, which is the whole point: the safety of the escape hatch
// is that a real server typed the statement, and a server of the wrong kind
// accepts text the real one refuses. That is why this is a switch and not a
// parameter to one function.
// plainRawStatements is every raw declaration that carries NO shard: the ones
// declared with storm.SQL or storm.SQLExec rather than their Sharded forms.
//
// Read off the declarations rather than off prepareRawFor's output, because
// the refusal it feeds must not depend on whether a database was reachable.
// A statement that would read a sharded table through a pool is wrong whether
// or not it PREPAREd.
func plainRawStatements() []string {
	var out []string
	for _, q := range RawQueries {
		if storm.ShardedOf(q) {
			continue
		}
		_, sql := storm.DeclOf(q)
		out = append(out, sql)
	}
	return out
}

// The map is the argument count each statement's server reported, for a back
// end whose placeholders carry no ordinal; nil where the text's count stands.
func prepareRawFor(d codegen.Dialect, dsn string, model *schema.Schema,
	against RawSchema) ([]codegen.RawScanner, []string, map[string]int, error) {
	if len(RawQueries) == 0 {
		return nil, nil, nil, nil
	}
	switch d {
	case codegen.DialectMSSQL:
		sc, st, err := mstool.PrepareRaw(dsn, model, RawQueries, against == RawAgainstModel)
		return sc, st, nil, err
	case codegen.DialectMySQL, codegen.DialectMariaDB:
		r, err := mytool.PrepareRaw(dsn, d, model, RawQueries, against == RawAgainstModel)
		return r.Scanners, r.Statements, r.Args, err
	case codegen.DialectSQLite:
		return litetool.PrepareRaw(context.Background(), dsn, model, RawQueries, against == RawAgainstModel)
	case codegen.DialectOracle:
		return oratool.PrepareRaw(context.Background(), dsn, model, RawQueries, against == RawAgainstModel)
	}
	sc, st, err := prepareRawQueries(dsn, model, against)
	return sc, st, nil, err
}

func prepareRawQueries(dsn string, model *schema.Schema, against RawSchema) ([]codegen.RawScanner, []string, error) {
	if len(RawQueries) == 0 {
		return nil, nil, nil
	}
	if dsn == "" {
		return nil, nil, errors.New(
			"raw queries are registered, and validating them needs -dsn (or $STORM_DSN): " +
				"each statement is PREPAREd against a real server — a server is " +
				"required, an existing schema is not (unless -raw-schema live)")
	}
	c, ctx, done, err := connect(dsn)
	if err != nil {
		return nil, nil, err
	}
	defer done()

	if against == RawAgainstModel {
		scratch := fmt.Sprintf("storm_sqlcheck_%d", os.Getpid())
		if _, err := c.Exec(ctx, "DROP SCHEMA IF EXISTS "+scratch+" CASCADE; CREATE SCHEMA "+scratch); err != nil {
			return nil, nil, err
		}
		defer func() { _, _ = c.Exec(ctx, "DROP SCHEMA IF EXISTS "+scratch+" CASCADE") }()
		if _, err := c.Exec(ctx, "SET search_path TO "+scratch); err != nil {
			return nil, nil, err
		}
		if _, err := c.Exec(ctx, pgddl.Create(model)); err != nil {
			return nil, nil, fmt.Errorf("apply model DDL to scratch schema: %w", err)
		}
	}

	var out []codegen.RawScanner
	// Every statement that PREPAREs is registered, scanner or not: SQLExec has
	// no row type and still must be pinned, or the exec half of the escape
	// hatch is the hole the query half no longer has.
	var stmts []string
	for i, d := range RawQueries {
		rt, sql := storm.DeclOf(d)
		name := "storm.SQLExec"
		if rt != nil {
			name = "storm.SQL[" + rt.Name() + "]"
		}
		sd, err := c.Prepare(ctx, fmt.Sprintf("storm_sqlcheck_%d", i), sql)
		if err != nil {
			return nil, nil, fmt.Errorf("%s does not prepare against the %s schema:\n  %w", name, against, err)
		}
		// The placeholder count a caller must satisfy is scanned off the
		// statement text; the server just reported the real one. A $1 inside a
		// string literal or a dollar-quoted body is text to PostgreSQL and a
		// placeholder to the scanner, and that disagreement is a build error
		// here rather than a confusing "wants 2 arguments, got 1" at the first
		// call — the count for every shape is meant to be known at build time.
		if want, got := len(sd.ParamOIDs), storm.ArgsOf(d); want != got {
			return nil, nil, fmt.Errorf(
				"%s takes %d parameter(s), but its text scans as %d — a $n inside a "+
					"string literal or a $tag$ body reads as a placeholder\n"+
					"  %s",
				name, want, got, firstLineOf(sql))
		}
		stmts = append(stmts, sql)
		if rt == nil {
			// SQLExec: validated like any declaration, but it must not
			// return rows — an exec that reads as "fire and forget" while
			// the server sends a result set is a bug, not a convenience.
			if len(sd.Fields) > 0 {
				return nil, nil, fmt.Errorf(
					"%s returns %d column(s) — use storm.SQL[T] to read them, or make the statement return nothing",
					name, len(sd.Fields))
			}
			continue
		}
		fields := make([]codegen.RawField, len(sd.Fields))
		for j, f := range sd.Fields {
			fields[j] = codegen.RawField{Name: string(f.Name), OID: f.DataTypeOID}
		}
		rs, err := codegen.ResolveRawScanner(rt, rt.PkgPath(), fields)
		if err != nil {
			return nil, nil, fmt.Errorf("%s\n  %w", name, err)
		}
		out = append(out, rs)
	}
	return out, stmts, nil
}

// firstLineOf trims a statement to what an error can carry. The declaration is
// named already; this is so the reader can tell WHICH of their queries it is
// without opening the file.
func firstLineOf(sql string) string {
	s := strings.TrimSpace(sql)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " ..."
	}
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}

// lint costs every named plan and fails when one exceeds the budget.
//
// The cost is knowable at generate time — one round trip for the parents, one
// per relation, one per nested relation — which is the point of plans being a
// declared, reviewable artifact rather than call sites: the one file listing
// every load pattern in the system can be BUDGETED, and a plan that quietly
// grew past the budget fails CI naming itself, instead of failing a latency
// SLO in production naming nothing.
func lint(model *schema.Schema, maxTrips int) error {
	var names []string
	for _, t := range model.Tables {
		names = append(names, t.Name)
	}
	costs, err := codegen.PlanCosts(model, names)
	if err != nil {
		return err
	}
	if len(costs) == 0 {
		fmt.Println("no named plans declared — nothing to lint")
		return nil
	}

	over := 0
	for _, c := range costs {
		mark := "✓"
		if c.RoundTrips > maxTrips {
			mark = "✗"
			over++
		}
		fmt.Printf("  %s %-16s %d round trip(s)   %s\n", mark, c.Name, c.RoundTrips, c.Chain)
	}
	if over > 0 {
		return fmt.Errorf("%d plan(s) exceed the budget of %d round trips — split the plan, "+
			"or raise -max-round-trips if the cost is intended", over, maxTrips)
	}
	fmt.Printf("✓ no plan exceeds %d round trips\n", maxTrips)
	return nil
}

// generate emits one package per table under dir.
//
// Every file is rendered before any is written. A generation that fails on the
// ninth table must not leave eight new packages and a broken build behind —
// `storm verify` would then be comparing against a tree nobody intended.
// parseRawSchema keeps a typo from silently selecting the wrong validation.
func parseRawSchema(v string) (RawSchema, error) {
	switch RawSchema(v) {
	case RawAgainstModel:
		return RawAgainstModel, nil
	case RawAgainstLive:
		return RawAgainstLive, nil
	}
	return "", fmt.Errorf("-raw-schema %q: want %q or %q", v, RawAgainstModel, RawAgainstLive)
}

func generate(dir string, model *schema.Schema, dsn string, against RawSchema, d codegen.Dialect) error {
	// The import path is derived from the directory, which only means anything
	// module-relative: gluing an ABSOLUTE path onto the module path produces
	// an import that cannot compile — found the moment a test finally BUILT
	// the output instead of reading it. An absolute dir is made relative to
	// the working directory (the module root, where storm runs), and one that
	// escapes the module is an error naming why, not a tree that fails later.
	dir, rel, hostMod, err := resolveOutDir(dir)
	if err != nil {
		return err
	}
	scanners, statements, rawArgs, err := prepareRawFor(d, dsn, model, against)
	if err != nil {
		return err
	}
	files, err := packageFor(model, codegen.PackageOptions{
		Dir:                dir,
		Import:             modulePath,
		Package:            filepath.Base(dir),
		PackageImport:      hostMod + "/" + filepath.ToSlash(rel),
		RawScanners:        scanners,
		RawStatements:      statements,
		RawArgs:            rawArgs,
		PlainRawStatements: plainRawStatements(),
		Dialect:            d,
		// The models as Go types, not as schema: the staleness check asserts
		// the STRUCT, which the schema no longer describes once relations have
		// become foreign keys and mixins have been flattened.
		Shapes: codegen.ShapesOf(Models),
	})
	if err != nil {
		return err
	}

	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths) // stable output order, so a diff of two runs is empty

	unchanged := 0
	for _, rel := range paths {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		changed, err := writeGenerated(full, files[rel])
		if err != nil {
			return err
		}
		if !changed {
			unchanged++
			continue
		}
		fmt.Printf("→ %s (%d bytes)\n", full, len(files[rel]))
	}
	fmt.Printf("%d package(s) from %d table(s)", len(files), len(model.Tables))
	if unchanged > 0 {
		fmt.Printf(", %d unchanged", unchanged)
	}
	fmt.Println()
	return nil
}

func diff(dialect codegen.Dialect, dsn, ns, out, name string, model *schema.Schema, o diffOptions) error {
	// A directory that no longer matches its storm.sum is refused before
	// anything is computed: writing the next migration would rewrite the sum
	// and bless whatever edit made it disagree.
	if err := checkSum(out); err != nil {
		return err
	}
	opts := migrate.Options{Concurrently: o.concurrently}
	var plan migrate.Plan
	var err error
	if o.replay {
		// The base is what the migrations directory BUILDS, replayed into a
		// scratch namespace, rather than whatever the dev database happens to
		// hold. A teammate's merged migration you have not applied, or a
		// table you created by hand while experimenting, no longer leaks into
		// the next file. Atlas's dev database and Prisma's shadow database
		// answer the same problem the same way.
		files, ferr := pendingFiles(out)
		if ferr != nil {
			return ferr
		}
		plan, err = replayAndDiff(dialect, dsn, files, model, opts)
	} else {
		plan, err = livePlan(dialect, dsn, ns, model, opts)
	}
	if err != nil {
		return err
	}
	if plan.Empty() {
		if o.replay {
			fmt.Println("no changes — the migrations already carry the model")
		} else {
			fmt.Println("no changes — the database already matches the model")
		}
		return nil
	}
	if plan.Destructive() && !o.allowDestructive {
		fmt.Fprint(os.Stderr, plan.SQL())
		return errors.New("plan contains steps that can lose data; re-run with -allow-destructive " +
			"once you have read them")
	}
	var down *migrate.Plan
	if o.down {
		back, err := plan.Reverse()
		if err != nil {
			return err
		}
		down = &back
	}
	seq, err := nextSeq(out)
	if err != nil {
		return err
	}
	files, err := migrationFiles(plan, down, name, seq)
	if err != nil {
		return err
	}
	return writeMigrations(out, files, o.dryRun)
}

// verifyStale reports whether the generated code on disk is what the model
// would produce now.
//
// This is the check that belongs in CI, and it is the one that needs no
// database: a model change without a regenerate leaves code that compiles, runs
// and queries the wrong columns. Drift against the database is a different
// question, answered by verify without -stale.
//
// It compares bytes rather than regenerating in place, so a CI run cannot
// "fix" the problem by rewriting the tree it was asked to check.
func verifyStale(dsn, dir string, model *schema.Schema, against RawSchema, d codegen.Dialect) error {
	dir, rel, hostMod, err := resolveOutDir(dir)
	if err != nil {
		return err
	}
	// The dsn the caller gave, not the environment. -dsn already defaults to
	// $STORM_DSN, so reading the variable here instead ignored the flag: the
	// refusal named -dsn as the fix for someone who had just passed it.
	scanners, statements, rawArgs, err := prepareRawFor(d, dsn, model, against)
	if err != nil {
		return err
	}
	want, err := packageFor(model, codegen.PackageOptions{
		Dir:                dir,
		Import:             modulePath,
		Package:            filepath.Base(dir),
		PackageImport:      hostMod + "/" + filepath.ToSlash(rel),
		RawScanners:        scanners,
		RawStatements:      statements,
		RawArgs:            rawArgs,
		PlainRawStatements: plainRawStatements(),
		Dialect:            d,
	})
	if err != nil {
		return err
	}

	paths := make([]string, 0, len(want))
	for p := range want {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var stale, missing []string
	for _, rel := range paths {
		full := filepath.Join(dir, rel)
		got, err := os.ReadFile(full)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, full)
			continue
		}
		if err != nil {
			return err
		}
		if !bytes.Equal(got, want[rel]) {
			stale = append(stale, full)
		}
	}

	if len(stale) == 0 && len(missing) == 0 {
		fmt.Printf("✓ generated code matches the model (%d file(s))\n", len(want))
		return nil
	}
	for _, f := range missing {
		fmt.Fprintf(os.Stderr, "missing: %s\n", f)
	}
	for _, f := range stale {
		fmt.Fprintf(os.Stderr, "stale:   %s\n", f)
	}
	return fmt.Errorf("generated code is out of date — run 'storm generate %s'", dir)
}

// verifyPending is ADR-0001's third mode: model against MIGRATIONS. "Changed
// the model, forgot to run diff" becomes a CI failure instead of a deploy that
// quietly runs against a schema the code no longer describes.
//
// Mechanism: replay every migration into a scratch namespace, then diff the
// result against the model. A non-empty diff is exactly the SQL the missing
// migration would contain, so the failure prints its own fix. It needs a
// database (the same dev database ADR-0001 already assumes) but never touches
// a real namespace — the scratch schema is dropped on every exit path.
func verifyPending(dialect codegen.Dialect, dsn, out string, model *schema.Schema) error {
	// Integrity first: a directory whose files were edited after they were
	// summed replays into a schema no environment that already applied them
	// has, so "every change is carried" would be an answer about the wrong
	// directory.
	if err := checkSum(out); err != nil {
		return err
	}
	files, err := pendingFiles(out)
	if err != nil {
		return err
	}
	plan, err := replayAndDiff(dialect, dsn, files, model, migrate.Options{})
	if err != nil {
		return err
	}
	if plan.Empty() {
		fmt.Printf("✓ %d migration(s) carry every model change\n", len(files))
		return nil
	}
	fmt.Fprintf(os.Stderr, "the model has %d change(s) no migration carries:\n\n%s\n",
		len(plan.Changes), plan.SQL())
	return fmt.Errorf("model changed without a migration — run 'storm diff <name>' and commit the result")
}

// pendingFiles is which files replay, in the order they replay. The same
// decision for every dialect, which is why it is here and not beside either
// replayer.
func pendingFiles(out string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(out, "*.up.sql"))
	if err != nil {
		return nil, err
	}
	// A directory holding .sql files that are not *.up.sql replays NOTHING,
	// and the diff that follows then reports the whole model as pending —
	// which reads as "you forgot a migration" and invites a `storm diff` that
	// recreates tables the database already has.
	//
	// Only when files were SKIPPED, though. An empty directory really does
	// mean everything is pending and `storm diff` really is the fix, which is
	// the first thing a new project sees.
	if len(files) == 0 {
		if other, _ := filepath.Glob(filepath.Join(out, "*.sql")); len(other) > 0 {
			return nil, fmt.Errorf(
				"no migrations replayed: storm reads %s, and %d file(s) in that directory "+
					"do not match — e.g. %s\n"+
					"       replaying nothing would report your whole model as pending; "+
					"point -out elsewhere, or rename them to *.up.sql",
				filepath.Join(out, "*.up.sql"), len(other), filepath.Base(other[0]))
		}
	}
	sort.Strings(files) // the numbered prefix is the replay order
	return files, nil
}

// replayAndDiff applies the migrations to a scratch namespace and reports what
// the model still wants.
//
// A scratch SCHEMA on PostgreSQL and a scratch DATABASE on SQL Server, for the
// reason normalisation splits the same way: there is no search_path there. See
// tool/mstool.ReplayAndDiff.
func replayAndDiff(dialect codegen.Dialect, dsn string, files []string,
	model *schema.Schema, o migrate.Options) (migrate.Plan, error) {

	if dialect == codegen.DialectMSSQL {
		if o.Concurrently {
			return migrate.Plan{}, errors.New("-concurrently has no SQL Server form: " +
				"the non-blocking index build there is WITH (ONLINE = ON), an Enterprise " +
				"edition feature, so storm does not emit it")
		}
		return mstool.ReplayAndDiff(context.Background(), dsn, files, model)
	}
	if dialect == codegen.DialectSQLite {
		return litetool.ReplayAndDiff(context.Background(), files, model, o)
	}
	if dialect == codegen.DialectOracle {
		return migrate.Plan{}, errors.New("replaying the migrations directory has no Oracle form yet; " +
			"diff against a database the migrations have been applied to instead")
	}
	c, ctx, done, err := connect(dsn)
	if err != nil {
		return migrate.Plan{}, err
	}
	defer done()

	scratch := fmt.Sprintf("storm_pending_%d", os.Getpid())
	if _, err := c.Exec(ctx, "DROP SCHEMA IF EXISTS "+scratch+" CASCADE; CREATE SCHEMA "+scratch); err != nil {
		return migrate.Plan{}, fmt.Errorf("create scratch schema: %w", err)
	}
	defer func() { _, _ = c.Exec(ctx, "DROP SCHEMA IF EXISTS "+scratch+" CASCADE") }()
	// The search path is set once, on the session, and NOT prepended to each
	// file: a multi-statement string runs as one implicit transaction, and a
	// file holding CREATE INDEX CONCURRENTLY would fail inside it — with an
	// error that reads as if the migration were wrong.
	if _, err := c.Exec(ctx, "SET search_path TO "+scratch); err != nil {
		return migrate.Plan{}, err
	}
	for _, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			return migrate.Plan{}, err
		}
		if _, err := c.Exec(ctx, string(sql)); err != nil {
			return migrate.Plan{}, fmt.Errorf("replaying %s: %w", filepath.Base(f), err)
		}
	}
	return migrate.ForWith(ctx, c, scratch, model, o)
}

func verify(dialect codegen.Dialect, dsn, ns string, model *schema.Schema) error {
	plan, err := livePlan(dialect, dsn, ns, model, migrate.Options{})
	if err != nil {
		return err
	}
	if plan.Empty() {
		fmt.Println("✓ database matches the model")
		return nil
	}
	fmt.Fprintf(os.Stderr, "database has drifted from the model — %d pending change(s):\n\n%s",
		len(plan.Changes), plan.SQL())
	return errors.New("drift detected")
}

func importSchema(dsn, ns string) error {
	c, ctx, done, err := connect(dsn)
	if err != nil {
		return err
	}
	defer done()
	s, err := schemapg.Introspect(ctx, c, ns)
	if err != nil {
		return err
	}
	// A Go MODEL, not the DDL. storm is model-first, so adopting an existing
	// database means having a model to start from — and hand-writing one for
	// forty tables is where adoption stops. The DDL is already in the database;
	// printing it back would help nobody.
	src, err := codegen.Model(s, codegen.ModelOptions{Package: "model", Import: modulePath})
	if err != nil {
		return err
	}
	os.Stdout.Write(src)
	return nil
}

// nextSeq finds the next migration number.
//
// Two people generating on different branches get the same number under
// different names, which git merges without a murmur. What makes them collide
// is storm.sum, whose first line both branches rewrite, and verify -sum, which
// refuses two up migrations sharing a version.
func nextSeq(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 1, nil
		}
		return 0, err
	}
	max := 0
	for _, e := range entries {
		n := 0
		if _, err := fmt.Sscanf(e.Name(), "%04d_", &n); err == nil && n > max {
			max = n
		}
	}
	return max + 1, nil
}

var _ = strings.TrimSpace

// target is the engine the command was asked for, and the two things that
// differ because of it: which checker refuses an unportable model, and which
// renderer emits its DDL.
//
// A struct rather than a switch at each site, for the reason codegen's lowering
// is one: three sites choosing independently is three chances for one of them
// to keep the default.
type target struct {
	dialect codegen.Dialect
	check   func(*schema.Schema) error
	ddl     func(*schema.Schema) (string, error)
}

func parseDialect(name string) (target, error) {
	switch name {
	case "postgres", "postgresql", "pg", "":
		return target{
			dialect: codegen.DialectPostgres,
			check:   pgddl.Check,
			ddl:     func(s *schema.Schema) (string, error) { return pgddl.Create(s), nil },
		}, nil
	case "mysql":
		return target{
			dialect: codegen.DialectMySQL,
			check:   myddl.Check,
			ddl:     func(s *schema.Schema) (string, error) { return myddl.CreateFor(s, myddl.MySQL) },
		}, nil
	case "mariadb":
		return target{
			dialect: codegen.DialectMariaDB,
			check:   myddl.Check,
			ddl:     func(s *schema.Schema) (string, error) { return myddl.CreateFor(s, myddl.MariaDB) },
		}, nil
	case "mssql", "sqlserver":
		return target{
			dialect: codegen.DialectMSSQL,
			check:   msddl.Check,
			ddl:     msddl.Create,
		}, nil
	case "oracle", "ora":
		return target{
			dialect: codegen.DialectOracle,
			check:   oraddl.Check,
			ddl:     oraddl.Create,
		}, nil
	case "sqlite", "sqlite3":
		return target{
			dialect: codegen.DialectSQLite,
			check:   liteddl.Check,
			ddl:     liteddl.Create,
		}, nil
	case "cockroach", "cockroachdb", "crdb":
		return target{
			dialect: codegen.DialectCockroach,
			check:   crdbddl.Check,
			ddl:     crdbddl.Create,
		}, nil
	case "clickhouse", "ch":
		return target{
			dialect: codegen.DialectClickHouse,
			check:   chddl.Check,
			ddl:     chddl.Create,
		}, nil
	case "cassandra", "scylla", "scylladb", "cql":
		// compile/cql's statements, run by cqldrv: the DDL is the CQL
		// tables plus the rules cqldrv holds every write to, recorded in
		// _storm_schema.
		return target{
			dialect: codegen.DialectCassandra,
			check:   cqlddl.Check,
			ddl:     cqlddl.Create,
		}, nil
	case "mongo", "mongodb":
		// A back end rather than a dialect (ADR-0004): the "DDL" is the
		// collections' validators and indexes, as commands.
		return target{
			dialect: codegen.DialectMongo,
			check:   mgddl.Check,
			ddl:     mgddl.Create,
		}, nil
	}
	return target{}, fmt.Errorf(
		"unknown dialect %q — storm knows postgres, mysql, mariadb, mssql, oracle, sqlite, cockroach, clickhouse, cassandra and mongo", name)
}

// rawCheckable reports whether storm.SQL declarations can be validated against
// this target. See the refusal above for what the answer rests on.
func rawCheckable(d codegen.Dialect) bool {
	switch d {
	case codegen.DialectPostgres, codegen.DialectMSSQL, codegen.DialectMySQL, codegen.DialectMariaDB,
		codegen.DialectSQLite, codegen.DialectOracle:
		return true
	}
	return false
}

// portable reports whether the model can be generated for another dialect.
//
// The whole value of knowing the target at generate time is that a type with no
// equivalent becomes a sentence now instead of a CREATE TABLE that fails on a
// customer's server. This is that sentence, on demand, before anyone commits to
// supporting an engine.
func portable(dialect string, model *schema.Schema) error {
	switch dialect {
	case "postgres", "postgresql", "pg":
		// The native target. Nothing to check: the model IS the Postgres schema.
		fmt.Printf("✓ %d table(s) port to postgres — it is the native target\n", len(model.Tables))
		return nil
	case "mysql", "mariadb":
		// The same check for both: what does not port is a TYPE or an index
		// kind, and those are the same on either. Where the two differ is the
		// DDL's spelling, which myddl.CreateFor handles, and the SQL, which
		// compile/mysql and compile/mariadb handle.
		if err := myddl.Check(model); err != nil {
			return err
		}
		fmt.Printf("✓ %d table(s) port to %s\n", len(model.Tables), dialect)
		return nil
	case "mssql", "sqlserver":
		// A DIFFERENT list from MySQL's, and shorter in both directions: this
		// engine has a native uuid and filtered indexes, so a soft-delete
		// table's live-scoped unique ports here and not there — and it has no
		// FILTER clause on an aggregate, which MySQL also lacks and PostgreSQL
		// has. docs/DIALECTS.md carries the whole table.
		if err := msddl.Check(model); err != nil {
			return err
		}
		fmt.Printf("✓ %d table(s) port to %s\n", len(model.Tables), dialect)
		return nil
	case "oracle", "ora":
		// The one list with a SEMANTIC entry on it. Every other target's
		// refusals are about what can be expressed; Oracle's headline is that
		// an empty string is NULL, so a NULLABLE TEXT column cannot round-trip
		// — "" and nil become one stored value. Refusing that column is what
		// makes everything else consistent, including a comparison against ""
		// correctly matching nothing. See compile/oraddl's checkEmptyString.
		if err := oraddl.Check(model); err != nil {
			return err
		}
		fmt.Printf("✓ %d table(s) port to %s\n", len(model.Tables), dialect)
		return nil
	case "sqlite", "sqlite3":
		// Short, and mostly about STORAGE: SQLite keeps any value in any
		// column, so what does not port is a type that needs more than a
		// float64 or text can hold exactly — an unbounded or wide numeric,
		// an interval, a range — and the PostgreSQL-only index kinds.
		if err := liteddl.Check(model); err != nil {
			return err
		}
		fmt.Printf("✓ %d table(s) port to %s\n", len(model.Tables), dialect)
		return nil
	case "cockroach", "cockroachdb", "crdb":
		// PostgreSQL's grammar, so the list is the PostgreSQL types and index
		// kinds CockroachDB lacks and the constructs whose absence would
		// change an answer: an exclusion constraint, NULLS NOT DISTINCT, a
		// deferrable foreign key. What changes only cost is widened.
		if err := crdbddl.Check(model); err != nil {
			return err
		}
		fmt.Printf("✓ %d table(s) port to %s\n", len(model.Tables), dialect)
		return nil
	case "clickhouse", "ch":
		// An analytical engine: the list is what a MergeTree table cannot
		// hold faithfully (arrays, the PostgreSQL-only types, serial keys, a
		// table with no primary key) and the constraints it has no way to
		// state. Keys and uniques are checked by the generated code instead.
		if err := chddl.Check(model); err != nil {
			return err
		}
		fmt.Printf("✓ %d table(s) port to %s\n", len(model.Tables), dialect)
		return nil
	case "cassandra", "scylla", "scylladb", "cql":
		// What cqldrv runs today: keyed and scanned reads and writes, with
		// unique and foreign keys held client-side. Joins, aggregates,
		// unions and CHECK are refused by name until later stages.
		if err := cqlddl.Check(model); err != nil {
			return err
		}
		fmt.Printf("✓ %d table(s) port to %s\n", len(model.Tables), dialect)
		return nil
	case "mongo", "mongodb":
		// The longest list, and the most honest one: a document store differs
		// in SHAPE, so most refusals are constructs storm will not pretend to
		// translate — a reference that does not say how it is stored, a
		// cascade nothing would perform, SQL text nothing can evaluate.
		if err := mgddl.Check(model); err != nil {
			return err
		}
		fmt.Printf("✓ %d table(s) port to %s\n", len(model.Tables), dialect)
		return nil
	}
	return fmt.Errorf(
		"unknown dialect %q — storm knows postgres, mysql, mariadb, mssql, oracle, sqlite, cockroach, clickhouse, cassandra and mongo", dialect)
}

// packageFor generates the tree for o.Dialect. MongoDB has a generator of its
// own (ADR-0004), and this is the one place the choice is made.
func packageFor(model *schema.Schema, o codegen.PackageOptions) (map[string][]byte, error) {
	if o.Dialect == codegen.DialectMongo {
		return codegenmongo.Package(model, codegenmongo.Options{Import: o.Import,
			Package: o.Package, PackageImport: o.PackageImport})
	}
	return codegen.Package(model, o)
}

// livePlan is the one place a migration plan is produced from a live database.
//
// It is where the two halves of a dialect meet: the introspector that reads
// the catalogue and the normaliser that puts the model into the same form.
// Everything after it — the destructive gate, the split into files, the
// sequence number — is the same for every target, because by then a plan is
// just an ordered list of statements.
func livePlan(dialect codegen.Dialect, dsn, ns string, model *schema.Schema,
	o migrate.Options) (migrate.Plan, error) {

	if dialect == codegen.DialectSQLite {
		// -schema means nothing here: a SQLite database is one file, and the
		// attached ones are storm's own scratch.
		return litetool.Plan(context.Background(), dsn, model, o)
	}
	if dialect == codegen.DialectOracle {
		db, closeDB, err := oratool.Open(dsn)
		if err != nil {
			return migrate.Plan{}, err
		}
		defer closeDB()
		if o.Concurrently {
			return migrate.Plan{}, errors.New("-concurrently has no Oracle form: the " +
				"ONLINE index build there is an Enterprise Edition feature, so storm " +
				"does not emit it")
		}
		if ns == "public" {
			// -schema defaults to PostgreSQL's namespace. Oracle has no such
			// schema, and the empty string is not a fallback here — it means
			// the CONNECTED USER, which is what an application sees.
			ns = ""
		}
		return migrate.ForOracle(context.Background(), db, ns, model)
	}
	if dialect == codegen.DialectMSSQL {
		dial, err := mstool.Dialer(dsn)
		if err != nil {
			return migrate.Plan{}, err
		}
		if ns == "public" {
			ns = "dbo" // see importSchemaMSSQL: -schema's default is PostgreSQL's
		}
		// -concurrently is refused rather than ignored. SQL Server's nearest
		// thing to CREATE INDEX CONCURRENTLY is WITH (ONLINE = ON), which is
		// an Enterprise edition feature; a flag that quietly did nothing would
		// leave somebody believing their index build does not block writers.
		if o.Concurrently {
			return migrate.Plan{}, errors.New("-concurrently has no SQL Server form: " +
				"the non-blocking index build there is WITH (ONLINE = ON), an Enterprise " +
				"edition feature, so storm does not emit it")
		}
		return migrate.ForMSSQL(context.Background(), dial, ns, model)
	}

	c, ctx, done, err := connect(dsn)
	if err != nil {
		return migrate.Plan{}, err
	}
	defer done()
	return migrate.ForWith(ctx, c, ns, model, o)
}
