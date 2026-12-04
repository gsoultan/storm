// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package codegen_test

// The whole stack, RUN against CockroachDB: model → generator (dialect
// cockroach) → generated package → runtime/caduceusdrv → a real server.
//
// Not new fixtures. The relation fixture MySQL and MariaDB run, and the
// soft-delete and set-based-write fixtures PostgreSQL runs, are pointed at
// CockroachDB with only their setup replaced — the driver, the DDL back end
// and TestMain — so a construct added to any of them is run here without
// anyone remembering to. A replacement whose marker is gone fails saying
// which, rather than silently running less.
//
// Skipped unless STORM_CRDB_DSN names a server, e.g.
// postgres://root@localhost:26257/storm?sslmode=disable for an insecure
// single node. scripts/check/cockroach.sh runs it in CI.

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

const crdbDSNVar = "STORM_CRDB_DSN"

// crdbOnce swaps one marked piece of a fixture, and fails if it is gone.
func crdbOnce(t *testing.T, src, old, new string) string {
	t.Helper()
	if n := strings.Count(src, old); n != 1 {
		t.Fatalf("the fixture changed: expected exactly one %q, found %d", old, n)
	}
	return strings.Replace(src, old, new, 1)
}

// crdbBetween swaps everything from start up to (not including) end.
func crdbBetween(t *testing.T, src, start, end, new string) string {
	t.Helper()
	i := strings.Index(src, start)
	j := strings.Index(src[max(i, 0):], end)
	if i < 0 || j < 0 {
		t.Fatalf("the fixture changed: cannot find %q … %q", start, end)
	}
	return src[:i] + new + src[i+j:]
}

// crdbGenerate generates s for CockroachDB under internal/<base> and returns
// the directory and the map of what was written.
func crdbGenerate(t *testing.T, s *schema.Schema, base string, context bool) (string, map[string][]byte) {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "internal", base)
	if os.Getenv("STORM_CRDB_KEEP") == "" {
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	o := codegen.PackageOptions{Dir: dir, Import: "github.com/gsoultan/storm/v2", Dialect: codegen.DialectCockroach}
	if context {
		o.Package = filepath.Base(dir)
		o.PackageImport = "github.com/gsoultan/storm/v2/internal/" + base
	}
	files, err := codegen.Package(s, o)
	if err != nil {
		t.Fatalf("generating for cockroach: %v", err)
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

// crdbRun runs one generated package's tests and requires every named one to
// pass: a subprocess that SKIPPED is a green test that proved nothing.
func crdbRun(t *testing.T, rel string, mustPass []string) {
	t.Helper()
	root, _ := filepath.Abs("..")
	cmd := exec.Command("go", "test", "-count=1", "-v", "-timeout", "300s", "./"+rel+"/")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "STORM_DSN="+os.Getenv(crdbDSNVar))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the generated package does not run against CockroachDB:\n%s", out)
	}
	for _, name := range mustPass {
		if !strings.Contains(string(out), "--- PASS: "+name) {
			t.Errorf("%s did not run:\n%s", name, out)
		}
	}
}

// crdbMain is the relation fixture's setup on CockroachDB: a scratch
// database, compile/crdbddl's DDL one statement at a time, and a pool whose
// connections start in it.
const crdbMain = `func TestMain(m *testing.M) {
	dsn := os.Getenv("STORM_DSN")
	if dsn == "" {
		os.Stderr.WriteString("STORM_DSN did not reach the generated package\n")
		os.Exit(1)
	}
	ctx := context.Background()
	s, err := storm.Build(&mdAuthor{}, &mdPost{}, &mdNode{}, &mdTag{}, &mdAttachment{}, &mdWide{}, &mdFollow{}, &mdEvent{})
	must(err)
	ddl, err := crdbddl.Create(s)
	must(err)
	setup, err := caduceusdrv.NewPool(ctx, dsn)
	must(err)
	const db = "storm_crdb_rel"
	_, err = setup.Exec(ctx, "DROP DATABASE IF EXISTS "+db+" CASCADE", nil)
	must(err)
	_, err = setup.Exec(ctx, "CREATE DATABASE "+db, nil)
	must(err)
	setup.Close()
	p, err := caduceusdrv.NewPoolConfig(ctx, caduceusdrv.PoolConfig{DSN: dsn, Database: db})
	must(err)
	defer p.Close()
	ex = p
	for _, stmt := range splitDDL(ddl) {
		if _, err := p.Exec(ctx, stmt, nil); err != nil {
			panic(stmt + ": " + err.Error())
		}
	}
	os.Exit(m.Run())
}

`

// TestGeneratedRelationsRunAgainstCockroach is the relation fixture: a plan,
// a join, an aggregate, a union, recursion, many-to-many, an arc, every scalar
// type and the JSON predicates.
func TestGeneratedRelationsRunAgainstCockroach(t *testing.T) {
	if os.Getenv(crdbDSNVar) == "" {
		t.Skip(crdbDSNVar + " unset")
	}
	sweepGenerated(t, "crrel")
	s, err := storm.Build(&mdAuthor{}, &mdPost{}, &mdNode{}, &mdTag{}, &mdAttachment{}, &mdWide{}, &mdFollow{}, &mdEvent{}, mdNames)
	if err != nil {
		t.Fatal(err)
	}
	base := "crrel" + strconv.Itoa(os.Getpid())
	dir, _ := crdbGenerate(t, s, base, true)

	src := strings.ReplaceAll(relationsLiveSrc, "PKG", filepath.Base(dir))
	src = strings.ReplaceAll(src, "IMPORTPATH", "github.com/gsoultan/storm/v2/internal/"+base)
	src = crdbOnce(t, src, `"github.com/gsoultan/storm/v2/compile/myddl"`, `"github.com/gsoultan/storm/v2/compile/crdbddl"`)
	src = crdbOnce(t, src, `"github.com/gsoultan/storm/v2/runtime/mydrv"`, `"github.com/gsoultan/storm/v2/runtime/caduceusdrv"`)
	src = crdbOnce(t, src, "var ex *mydrv.Pool", "var ex *caduceusdrv.Pool")
	src = crdbBetween(t, src, "func TestMain(m *testing.M) {", "func must(err error) {", crdbMain)
	src = crdbOnce(t, src, "tx, err := ex.Begin(ctx)", "tx, err := ex.StartTx(ctx)")
	// The skip-locked modes are not generated for this target (see
	// compile/cockroach), so the fixture's use of one is the plain lock — and
	// that the method is absent is asserted on its own below.
	src = crdbOnce(t, src, "ForUpdateSkipLocked().All(ctx, tx, nil)", "ForUpdateNoWait().All(ctx, tx, nil)")
	// The fixture's own cleanup statements are written with MySQL's
	// placeholder.
	src = crdbOnce(t, src, "SET parent_id = ? WHERE id = ?", "SET parent_id = $1 WHERE id = $2")
	src = crdbOnce(t, src, "(md_post_id, md_tag_id) VALUES (?, ?)", "(md_post_id, md_tag_id) VALUES ($1, $2)")
	src = crdbOnce(t, src, "(md_tag_id, similar_id) VALUES (?, ?)", "(md_tag_id, similar_id) VALUES ($1, $2)")
	src = strings.ReplaceAll(src, ` = ?", []any{`, ` = $1", []any{`)
	// The key is the server's gen_random_uuid(), version 4, as on
	// PostgreSQL. A random key is what CockroachDB wants: a time-ordered one
	// sends every insert to the same range.
	src = crdbOnce(t, src, `if v := row.ID[6] >> 4; v != 7 {
		t.Errorf("uuid version = %d, want 7", v)`, `if v := row.ID[6] >> 4; v != 4 {
		t.Errorf("uuid version = %d, want 4", v)`)
	// A time of day is a clock reading here, 00:00 to 24:00, as on
	// PostgreSQL; MySQL's signed duration is that fixture's own concern.
	src = crdbOnce(t, src,
		"storm.TimeOfDay(-((30*time.Hour + 20*time.Minute + 10*time.Second + 500*time.Millisecond) / time.Microsecond))",
		"storm.TimeOfDay((23*time.Hour + 20*time.Minute + 10*time.Second + 500*time.Millisecond) / time.Microsecond)")
	// The visited path is an array with no declared width, so a depth MySQL
	// refuses is one this back end runs.
	src = crdbBetween(t, src, "	// ...and so is one deeper than the cycle guard can hold.",
		"\n}\n\n// The cycle guard", `	// The visited path is an array with no declared width, so a depth that
	// MySQL refuses is one this back end runs.
	if deep, err := mdnode.Descend(ctx, ex, [][16]byte{id(0x70, 1)}, 100000); err != nil {
		t.Errorf("a deep traversal: %v", err)
	} else if len(deep) != 4 {
		t.Errorf("a deep traversal returned %d rows, want 4", len(deep))
	}
	_ = errors.Is`)
	if err := os.WriteFile(filepath.Join(dir, "live_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	crdbRun(t, "internal/"+base, []string{
		"TestPlanLoadsEveryChildInTwoRoundTrips",
		"TestChildTopUsesTheBatchLoader",
		"TestChildQueryFiltersByItsParent",
		"TestKeysetPagingOverTheParents",
		"TestDeclaredJoinReturnsBothSidesRows",
		"TestDeclaredAggregateGroupsAndFilters",
		"TestSemiJoinDoesNotMultiplyTheParent",
		"TestUnionMergesBothTablesInOneOrder",
		"TestRowLockingInsideATransaction",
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

// crdbFromPG points a PostgreSQL fixture at CockroachDB: its DDL back end is
// compile/crdbddl, which returns an error where pgddl returns a string. The
// rest — the driver, the scratch schema, the statements the fixture runs
// behind storm's back — is already PostgreSQL's, and CockroachDB takes it.
func crdbFromPG(t *testing.T, src string) string {
	t.Helper()
	src = crdbOnce(t, src, `"github.com/gsoultan/storm/v2/compile/pgddl"`, `"github.com/gsoultan/storm/v2/compile/crdbddl"`)
	src = crdbOnce(t, src, `pgddl.Create(s)`, `crdbDDL(crdbddl.Create(s))`)
	return src + `
func crdbDDL(ddl string, err error) string {
	must(err)
	return ddl
}
`
}

// tablePkg is the per-table package a generation wrote, for the fixtures
// that run inside one.
func tablePkg(t *testing.T, dir string, files map[string][]byte) string {
	t.Helper()
	for rel := range files {
		if strings.HasSuffix(rel, ".gen.go") && strings.Contains(rel, "/") {
			return filepath.Join(dir, filepath.Dir(rel))
		}
	}
	t.Fatal("no per-table package was generated")
	return ""
}

// TestSoftDeleteBehaviourAgainstCockroach is PostgreSQL's soft-delete
// fixture: the partial unique index that lets a deleted row's address be
// claimed again, and the upsert that matches it.
func TestSoftDeleteBehaviourAgainstCockroach(t *testing.T) {
	if os.Getenv(crdbDSNVar) == "" {
		t.Skip(crdbDSNVar + " unset")
	}
	base := "crsd" + strconv.Itoa(os.Getpid())
	dir, files := crdbGenerate(t, buildSoftDelete(t), base, false)
	pkgDir := tablePkg(t, dir, files)
	pkg := filepath.Base(pkgDir)
	src := strings.ReplaceAll(liveTestSrc, "PKG", pkg)
	src = strings.ReplaceAll(src, "IMPORTPATH", "github.com/gsoultan/storm/v2/internal/"+base+"/"+pkg)
	if err := os.WriteFile(filepath.Join(pkgDir, "live_test.go"), []byte(crdbFromPG(t, src)), 0o644); err != nil {
		t.Fatal(err)
	}
	crdbRun(t, "internal/"+base+"/"+pkg, []string{
		"TestDeletedRowVanishesFromEveryRead",
		"TestDeletingTwiceReportsNoRow",
		"TestTheAddressOfADeletedRowCanBeClaimedAgain",
		"TestSeveralDeletedRowsMayShareAUniqueValue",
		"TestTwoLiveRowsStillCannotShareAUniqueValue",
		"TestRestoreBringsTheRowBack",
		"TestUpsertMatchesThePartialUniqueIndex",
		"TestUpsertDoesNotResurrectADeletedRow",
		"TestHardDeleteActuallyRemoves",
		"TestDeleteAllMarksMatchingLiveRows",
		"TestUpdateAllSkipsDeletedRows",
		"TestOnlyAnAggregateDeclaredAcrossDeletedCountsMarkedRows",
	})
}

// TestSetBasedWritesAgainstCockroach is PostgreSQL's set-based write
// fixture: an accumulating upsert under concurrent writers, and UpdateAll and
// DeleteAll over a predicate.
func TestSetBasedWritesAgainstCockroach(t *testing.T) {
	if os.Getenv(crdbDSNVar) == "" {
		t.Skip(crdbDSNVar + " unset")
	}
	s, err := storm.Build(&wcBucket{})
	if err != nil {
		t.Fatal(err)
	}
	base := "crwc" + strconv.Itoa(os.Getpid())
	dir, files := crdbGenerate(t, s, base, false)
	pkgDir := tablePkg(t, dir, files)
	pkg := filepath.Base(pkgDir)
	src := strings.ReplaceAll(setBasedLiveSrc, "PKG", pkg)
	src = strings.ReplaceAll(src, "IMPORTPATH", "github.com/gsoultan/storm/v2/internal/"+base+"/"+pkg)
	if err := os.WriteFile(filepath.Join(pkgDir, "live_test.go"), []byte(crdbFromPG(t, src)), 0o644); err != nil {
		t.Fatal(err)
	}
	crdbRun(t, "internal/"+base+"/"+pkg, []string{
		"TestAddOnConflictAccumulates",
		"TestAddOnConflictSurvivesConcurrentWriters",
		"TestAddOnConflictInABatch",
		"TestSetAfterAddOverwrites",
		"TestUpdateAllWritesOnlyMatchingRows",
		"TestDeleteAllRemovesOnlyMatchingRows",
		"TestWriteAllRefusals",
	})
}

// TestDeleteBatchAgainstCockroach is PostgreSQL's bounded-purge fixture, which
// on this target names the rows it removes by key rather than by ctid.
func TestDeleteBatchAgainstCockroach(t *testing.T) {
	if os.Getenv(crdbDSNVar) == "" {
		t.Skip(crdbDSNVar + " unset")
	}
	s, err := storm.Build(&dbLog{})
	if err != nil {
		t.Fatal(err)
	}
	base := "crdb" + strconv.Itoa(os.Getpid())
	root, _ := filepath.Abs("..")
	dir := filepath.Join(root, "internal", base)
	if os.Getenv("STORM_CRDB_KEEP") == "" {
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	files, err := codegen.Package(s, codegen.PackageOptions{
		Dir: dir, Import: "github.com/gsoultan/storm/v2", Dialect: codegen.DialectCockroach,
		Package: "store", PackageImport: "github.com/gsoultan/storm/v2/internal/" + base,
	})
	if err != nil {
		t.Fatal(err)
	}
	for rel, b := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := strings.ReplaceAll(deleteBatchLiveSrc, "IMPORTPATH", "github.com/gsoultan/storm/v2/internal/"+base)
	// The sweep's skip-locked purge is the plain lock here: the skip-locked
	// modes are not generated for this target (compile/cockroach).
	src = crdbOnce(t, src, ".Limit(3).ForUpdateSkipLocked().DeleteBatch(ctx, ex)", ".Limit(3).ForUpdate().DeleteBatch(ctx, ex)")
	if err := os.WriteFile(filepath.Join(dir, "live_test.go"), []byte(crdbFromPG(t, src)), 0o644); err != nil {
		t.Fatal(err)
	}
	crdbRun(t, "internal/"+base, []string{
		"TestDeleteBatchRemovesAtMostTheLimitInTheReadsOrder",
		"TestDeleteBatchLeavesWhatTheReadDoesNotMatch",
		"TestASweepOfBatchesRemovesEverything",
		"TestDeleteBatchRefusesAnOffsetAndNoPredicate",
	})
}
