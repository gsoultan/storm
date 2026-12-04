// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package codegen_test

// The whole stack, RUN against ClickHouse: model → generator (dialect
// clickhouse) → generated package → runtime/chdrv → database/sql → caduceus's
// ClickHouse driver → a real server.
//
// The relation fixture MySQL, MariaDB and CockroachDB run, pointed at
// ClickHouse with its setup replaced — the driver, the DDL back end and
// TestMain — and the one test of a construct ClickHouse does not have (row
// locks) replaced by the test that it is absent. Its placeholders are MySQL's
// bare `?`, which ClickHouse binds as they are.
//
// Skipped unless STORM_CH_DSN names a server, e.g.
// clickhouse://default@localhost:9000/default. scripts/check/clickhouse.sh
// runs it in CI.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/schema"
)

const chDSNVar = "STORM_CH_DSN"

// chGenerate generates s for ClickHouse under internal/<base>.
func chGenerate(t *testing.T, s *schema.Schema, base string, context bool) (string, map[string][]byte) {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "internal", base)
	if os.Getenv("STORM_CH_KEEP") == "" {
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	o := codegen.PackageOptions{Dir: dir, Import: "github.com/gsoultan/storm/v2", Dialect: codegen.DialectClickHouse}
	if context {
		o.Package = filepath.Base(dir)
		o.PackageImport = "github.com/gsoultan/storm/v2/internal/" + base
	}
	files, err := codegen.Package(s, o)
	if err != nil {
		t.Fatalf("generating for clickhouse: %v", err)
	}
	for rel, src := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, src, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, files
}

// chRun runs one generated package's tests and requires every named one to
// pass.
func chRun(t *testing.T, rel string, mustPass []string) {
	t.Helper()
	root, _ := filepath.Abs("..")
	cmd := exec.Command("go", "test", "-count=1", "-v", "-timeout", "300s", "./"+rel+"/")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "STORM_DSN="+os.Getenv(chDSNVar))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the generated package does not run against ClickHouse:\n%s", out)
	}
	for _, name := range mustPass {
		if !strings.Contains(string(out), "--- PASS: "+name) {
			t.Errorf("%s did not run:\n%s", name, out)
		}
	}
}

// chMain is the relation fixture's setup on ClickHouse: a scratch database,
// compile/chddl's DDL one statement at a time, and a pool opened in it.
const chMain = `func TestMain(m *testing.M) {
	dsn := os.Getenv("STORM_DSN")
	if dsn == "" {
		os.Stderr.WriteString("STORM_DSN did not reach the generated package\n")
		os.Exit(1)
	}
	ctx := context.Background()
	s, err := storm.Build(&mdAuthor{}, &mdPost{}, &mdNode{}, &mdTag{}, &mdAttachment{}, &mdWide{}, &mdFollow{}, &mdEvent{})
	must(err)
	stmts, err := chddl.Statements(s)
	must(err)
	setup, err := sql.Open("caduceus-clickhouse", chdrv.DSN(dsn))
	must(err)
	const db = "storm_ch_rel"
	_, err = setup.ExecContext(ctx, "DROP DATABASE IF EXISTS "+db)
	must(err)
	_, err = setup.ExecContext(ctx, "CREATE DATABASE "+db)
	must(err)
	setup.Close()
	u, err := url.Parse(dsn)
	must(err)
	u.Path = "/" + db
	sdb, err := sql.Open("caduceus-clickhouse", chdrv.DSN(u.String()))
	must(err)
	defer sdb.Close()
	p := chdrv.NewPool(sdb)
	ex = p
	for _, stmt := range stmts {
		if _, err := p.Exec(ctx, stmt, nil); err != nil {
			panic(stmt + ": " + err.Error())
		}
	}
	os.Exit(m.Run())
}

`

// TestGeneratedRelationsRunAgainstClickHouse is the relation fixture: a plan,
// a join, an aggregate, a union, recursion, many-to-many, an arc, every scalar
// type and the JSON predicates.
func TestGeneratedRelationsRunAgainstClickHouse(t *testing.T) {
	if os.Getenv(chDSNVar) == "" {
		t.Skip(chDSNVar + " unset")
	}
	sweepGenerated(t, "chrel")
	s, err := storm.Build(&mdAuthor{}, &mdPost{}, &mdNode{}, &mdTag{}, &mdAttachment{}, &mdWide{}, &mdFollow{}, &mdEvent{}, mdNames)
	if err != nil {
		t.Fatal(err)
	}
	base := "chrel" + strconv.Itoa(os.Getpid())
	dir, _ := chGenerate(t, s, base, true)

	src := strings.ReplaceAll(relationsLiveSrc, "PKG", filepath.Base(dir))
	src = strings.ReplaceAll(src, "IMPORTPATH", "github.com/gsoultan/storm/v2/internal/"+base)
	src = crdbOnce(t, src, `"github.com/gsoultan/storm/v2/compile/myddl"`,
		`"database/sql"
	"net/url"

	_ "github.com/gsoultan/caduceus/clickhouse/stdlib"
	"github.com/gsoultan/storm/v2/compile/chddl"`)
	src = crdbOnce(t, src, `"github.com/gsoultan/storm/v2/runtime/mydrv"`, `"github.com/gsoultan/storm/v2/runtime/chdrv"`)
	src = crdbOnce(t, src, "var ex *mydrv.Pool", "var ex chdrv.Pool")
	src = crdbBetween(t, src, "func TestMain(m *testing.M) {", "func must(err error) {", chMain)
	// No row locks: the methods are not generated, and that is what is
	// tested in their place.
	src = crdbBetween(t, src, "func TestRowLockingInsideATransaction(t *testing.T) {",
		"func TestRecursiveDescendsAndAscends(t *testing.T) {", `func TestRowLockingInsideATransaction(t *testing.T) {
	t.Log("ClickHouse has no row locks; their absence is asserted by TestClickHouseOmitsWhatItCannotHonour")
}

`)
	// A time of day is a clock reading here, as on PostgreSQL.
	src = crdbOnce(t, src,
		"storm.TimeOfDay(-((30*time.Hour + 20*time.Minute + 10*time.Second + 500*time.Millisecond) / time.Microsecond))",
		"storm.TimeOfDay((23*time.Hour + 20*time.Minute + 10*time.Second + 500*time.Millisecond) / time.Microsecond)")
	// The visited path is an Array with no width.
	src = crdbBetween(t, src, "	// ...and so is one deeper than the cycle guard can hold.",
		"\n}\n\n// The cycle guard", `	// The visited path is an Array with no width, so a depth that MySQL
	// refuses is one this back end runs.
	if deep, err := mdnode.Descend(ctx, ex, [][16]byte{id(0x70, 1)}, 100000); err != nil {
		t.Errorf("a deep traversal: %v", err)
	} else if len(deep) != 4 {
		t.Errorf("a deep traversal returned %d rows, want 4", len(deep))
	}`)
	src += "\nvar _ = errors.Is\n"
	if err := os.WriteFile(filepath.Join(dir, "live_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	chRun(t, "internal/"+base, []string{
		"TestPlanLoadsEveryChildInTwoRoundTrips",
		"TestChildTopUsesTheBatchLoader",
		"TestChildQueryFiltersByItsParent",
		"TestKeysetPagingOverTheParents",
		"TestDeclaredJoinReturnsBothSidesRows",
		"TestDeclaredAggregateGroupsAndFilters",
		"TestSemiJoinDoesNotMultiplyTheParent",
		"TestUnionMergesBothTablesInOneOrder",
		"TestRecursiveDescendsAndAscends",
		"TestRecursiveTerminatesOnACycle",
		"TestProjectionReadsItsSubset",
		"TestUnitFlushesInForeignKeyOrder",
		"TestSoftDeleteReachesEveryCrossTableRead",
		"TestManyToManyLoadsBothDirections",
		"TestArcLoadsEveryVariantAndEnforcesExactlyOne",
		"TestAKeyIsGeneratedWhenTheCallerDoesNotSetOne",
		"TestUpdateWritesOnlyWhatWasSet",
		"TestUpdateSkipsASoftDeletedRow",
		"TestInsertAllLoadsEveryRow",
		"TestAnyOfBracketsItsConjunctions",
		"TestOffsetAndUnordered",
		"TestEveryColumnTypeRoundTripsThroughGeneratedCode",
		"TestJSONPredicates",
		"TestManyToManyThroughAPayloadModel",
		"TestSelfReferentialManyToMany",
		"TestAnyRefRoundTripsAndIsIndexable",
	})
}
