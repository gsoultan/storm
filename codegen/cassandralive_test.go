// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package codegen_test

// The whole stack, RUN against Cassandra or ScyllaDB: model → generator
// (dialect cassandra) → generated package → runtime/caduceusdrv/cqldrv →
// caduceus's CQL client → a real server.
//
// The model is cqlModel, what compile/cqlddl accepts today, and the test
// drives every read and write the generated package has for it: keyed and
// scanned reads, ordering and paging, the JSON and text predicates, inserts,
// versioned updates, bulk writes, soft delete and restore, and the unique,
// foreign-key and CHECK rules and generated column cqldrv holds every write to.
//
// Skipped unless STORM_CQL_DSN names a server, e.g.
// cassandra://localhost:9042. scripts/check/cassandra.sh runs it in CI.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/compile/cqlddl"
)

const cqlDSNVar = "STORM_CQL_DSN"

func TestGeneratedPackageRunsAgainstCassandra(t *testing.T) {
	if os.Getenv(cqlDSNVar) == "" {
		t.Skip(cqlDSNVar + " unset")
	}
	sweepGenerated(t, "cqlgen")
	s := cqlModel()
	stmts, err := cqlddl.Statements(s)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	base := "cqlgen" + strconv.Itoa(os.Getpid())
	dir := filepath.Join(root, "internal", base)
	t.Cleanup(func() { os.RemoveAll(dir) })
	files, err := codegen.Package(s, codegen.PackageOptions{
		Dir: dir, Import: "github.com/gsoultan/storm/v2", Dialect: codegen.DialectCassandra,
		Package: base, PackageImport: "github.com/gsoultan/storm/v2/internal/" + base,
	})
	if err != nil {
		t.Fatalf("generating for cassandra: %v", err)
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
	var ddl strings.Builder
	for _, st := range stmts {
		ddl.WriteString("\t" + strconv.Quote(st) + ",\n")
	}
	src := strings.ReplaceAll(cqlLiveSrc, "IMPORTPATH", "github.com/gsoultan/storm/v2/internal/"+base)
	src = strings.ReplaceAll(src, "PKG", base)
	src = strings.Replace(src, "\t// DDL\n", ddl.String(), 1)
	if err := os.WriteFile(filepath.Join(dir, "live_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", "-v", "-timeout", "300s", "./internal/"+base+"/")
	cmd.Env = append(os.Environ(), "STORM_DSN="+os.Getenv(cqlDSNVar))
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the generated package does not run against Cassandra:\n%s", out)
	}
	if testing.Verbose() {
		t.Logf("%s", out)
	}
	for _, name := range []string{
		"TestKeyedAndScannedReads",
		"TestPredicatesAreFinishedClientSide",
		"TestOrderingAndPaging",
		"TestVersionedUpdateIsOptimistic",
		"TestBulkWrites",
		"TestSoftDeleteAndRestore",
		"TestUniqueAndForeignKeyRules",
		"TestDeleteCascades",
		"TestChecksAndGeneratedColumns",
	} {
		if !strings.Contains(string(out), "--- PASS: "+name) {
			t.Errorf("%s did not run:\n%s", name, out)
		}
	}
}

const cqlLiveSrc = `package PKG_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/gsoultan/caduceus/cassandra"
	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/runtime/caduceusdrv/cqldrv"

	"IMPORTPATH/author"
	"IMPORTPATH/post"
)

var ddl = []string{
	// DDL
}

var ex *cqldrv.Pool

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func TestMain(m *testing.M) {
	dsn := os.Getenv("STORM_DSN")
	if dsn == "" {
		os.Stderr.WriteString("STORM_DSN did not reach the generated package\n")
		os.Exit(1)
	}
	ctx := context.Background()
	ks := "storm_gen" + strconv.Itoa(os.Getpid())
	admin, err := cassandra.Connect(ctx, dsn)
	must(err)
	must(admin.Exec(ctx, "DROP KEYSPACE IF EXISTS "+ks))
	must(admin.Exec(ctx, "CREATE KEYSPACE "+ks+" WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}"))
	u, err := url.Parse(dsn)
	must(err)
	u.Path = "/" + ks
	s, err := cassandra.Connect(ctx, u.String())
	must(err)
	for _, q := range ddl {
		must(s.Exec(ctx, q))
	}
	ex, err = cqldrv.NewPool(ctx, s)
	must(err)
	code := m.Run()
	s.Close()
	admin.Exec(ctx, "DROP KEYSPACE IF EXISTS "+ks)
	admin.Close()
	os.Exit(code)
}

var ctx = context.Background()

func newAuthor(t *testing.T, email string) author.Row {
	t.Helper()
	n := author.Create()
	n.SetEmail(email)
	r, err := n.Insert(ctx, ex)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func newPost(t *testing.T, a [16]byte, title string, hits int64, meta string, at time.Time) post.Row {
	t.Helper()
	n := post.Create()
	n.SetAuthorID(a)
	n.SetTitle(title)
	n.SetHits(hits)
	n.SetAt(at)
	if meta != "" {
		n.SetMeta(runtime.JSON(meta))
	}
	r, err := n.Insert(ctx, ex)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func titles(rs []post.Row) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Title
	}
	return out
}

func same(a []string, b ...string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestKeyedAndScannedReads(t *testing.T) {
	a := newAuthor(t, "reads@x")
	p := newPost(t, a.ID, "keyed", 1, "", t0)
	got, ok, err := post.New().IDEq(p.ID).One(ctx, ex)
	if err != nil || !ok {
		t.Fatalf("keyed read: %v %v", ok, err)
	}
	if got.Title != "keyed" || got.Ver != 1 || !got.At.Equal(t0) || got.Meta.Valid {
		t.Errorf("keyed read returned %+v", got)
	}
	rs, err := post.New().IDIn(p.ID, [16]byte{1}).List(ctx, ex)
	if err != nil || len(rs) != 1 {
		t.Fatalf("IN by key: %d %v", len(rs), err)
	}
	rs, err = post.New().AuthorIDEq(a.ID).List(ctx, ex)
	if err != nil || len(rs) != 1 || rs[0].ID != p.ID {
		t.Fatalf("scan by a regular column: %v %v", rs, err)
	}
	n, err := post.New().AuthorIDEq(a.ID).Count(ctx, ex)
	if err != nil || n != 1 {
		t.Errorf("count: %d %v", n, err)
	}
	ok, err = post.New().TitleEq("nobody").Exists(ctx, ex)
	if err != nil || ok {
		t.Errorf("exists on nothing: %v %v", ok, err)
	}
	ok, err = post.New().TitleEq("keyed").Exists(ctx, ex)
	if err != nil || !ok {
		t.Errorf("exists: %v %v", ok, err)
	}
}

func TestPredicatesAreFinishedClientSide(t *testing.T) {
	a := newAuthor(t, "preds@x")
	newPost(t, a.ID, "Alpha one", 5, ` + "`" + `{"k":1,"tags":["x","y"]}` + "`" + `, t0)
	newPost(t, a.ID, "beta two", 10, ` + "`" + `{"j":2}` + "`" + `, t0.Add(time.Hour))
	newPost(t, a.ID, "gamma", 15, "", t0.Add(2*time.Hour))
	q := post.New().AuthorIDEq(a.ID).Order(post.Title.Asc())
	cases := []struct {
		name string
		q    post.Query
		want []string
	}{
		{"gt", q.HitsGt(5), []string{"beta two", "gamma"}},
		{"prefix", q.TitleHasPrefix("Al"), []string{"Alpha one"}},
		{"ilike", q.TitleILike("%ONE"), []string{"Alpha one"}},
		{"eqlower", q.TitleEqLower("GAMMA"), []string{"gamma"}},
		{"contains", q.TitleContains("ta t"), []string{"beta two"}},
		{"json contains", q.MetaContains(runtime.JSON(` + "`" + `{"tags":["y"]}` + "`" + `)), []string{"Alpha one"}},
		{"json any key", q.MetaHasAnyKey("j", "z"), []string{"beta two"}},
		{"null", q.MetaIsNull(), []string{"gamma"}},
		{"time", q.AtGte(t0.Add(time.Hour)), []string{"beta two", "gamma"}},
		{"any", q.Any(post.Hits.Eq(5), post.Hits.Eq(15)), []string{"Alpha one", "gamma"}},
		{"not", q.Not(post.Hits.Eq(10)), []string{"Alpha one", "gamma"}},
	}
	for _, c := range cases {
		rs, err := c.q.List(ctx, ex)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !same(titles(rs), c.want...) {
			t.Errorf("%s: got %v, want %v", c.name, titles(rs), c.want)
		}
	}
}

func TestOrderingAndPaging(t *testing.T) {
	a := newAuthor(t, "pages@x")
	for i := 0; i < 5; i++ {
		newPost(t, a.ID, "p"+strconv.Itoa(i), int64(i), "", t0.Add(time.Duration(i)*time.Minute))
	}
	q := post.New().AuthorIDEq(a.ID)
	rs, err := q.Order(post.Hits.Desc()).Limit(2).Offset(1).List(ctx, ex)
	if err != nil || !same(titles(rs), "p3", "p2") {
		t.Fatalf("desc, limit, offset: %v %v", titles(rs), err)
	}
	first, err := q.Order(post.At.Asc()).Limit(2).List(ctx, ex)
	if err != nil || !same(titles(first), "p0", "p1") {
		t.Fatalf("first page: %v %v", titles(first), err)
	}
	next, err := q.Order(post.At.Asc()).After(first[1]).Limit(2).List(ctx, ex)
	if err != nil || !same(titles(next), "p2", "p3") {
		t.Fatalf("keyset page: %v %v", titles(next), err)
	}
}

func TestVersionedUpdateIsOptimistic(t *testing.T) {
	a := newAuthor(t, "ver@x")
	p := newPost(t, a.ID, "v", 0, "", t0)
	p.Ver = 1
	m := post.Mutate(p)
	m.SetTitle("v2")
	m.IncHits()
	if err := m.Update(ctx, ex); err != nil {
		t.Fatal(err)
	}
	got, _, err := post.New().IDEq(p.ID).One(ctx, ex)
	if err != nil || got.Title != "v2" || got.Hits != 1 || got.Ver != 2 {
		t.Fatalf("after update: %+v %v", got, err)
	}
	stale := post.Mutate(p) // still holds version 1
	stale.SetTitle("lost")
	if err := stale.Update(ctx, ex); !errors.Is(err, runtime.ErrStaleWrite) {
		t.Errorf("a stale update: %v, want ErrStaleWrite", err)
	}
}

func TestBulkWrites(t *testing.T) {
	a := newAuthor(t, "bulk@x")
	rows := make([]post.Row, 3)
	for i := range rows {
		rows[i] = post.Row{ID: runtime.NewUUIDv7(), AuthorID: a.ID, Title: "b" + strconv.Itoa(i), Ver: 1, At: t0}
	}
	n, err := post.InsertAll(ctx, ex, rows)
	if err != nil || n != 3 {
		t.Fatalf("insert all: %d %v", n, err)
	}
	var m post.Mut
	m.SetHits(7)
	n, err = post.New().AuthorIDEq(a.ID).TitleIn("b0", "b1").UpdateAll(ctx, ex, m)
	if err != nil || n != 2 {
		t.Fatalf("update all: %d %v", n, err)
	}
	c, err := post.New().AuthorIDEq(a.ID).HitsEq(7).Count(ctx, ex)
	if err != nil || c != 2 {
		t.Errorf("after update all: %d %v", c, err)
	}
	if _, err := post.New().UpdateAll(ctx, ex, m); !errors.Is(err, runtime.ErrUnfilteredWrite) {
		t.Errorf("an unfiltered update: %v", err)
	}
	n, err = post.New().AuthorIDEq(a.ID).HardDeleteAll(ctx, ex)
	if err != nil || n != 3 {
		t.Fatalf("hard delete all: %d %v", n, err)
	}
}

func TestSoftDeleteAndRestore(t *testing.T) {
	a := newAuthor(t, "soft@x")
	p := newPost(t, a.ID, "s", 0, "", t0)
	if err := post.Delete(ctx, ex, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := post.New().IDEq(p.ID).One(ctx, ex); err != nil || ok {
		t.Fatalf("a soft-deleted row is read: %v %v", ok, err)
	}
	if err := post.Restore(ctx, ex, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := post.New().IDEq(p.ID).One(ctx, ex); err != nil || !ok {
		t.Fatalf("a restored row is not read: %v %v", ok, err)
	}
	if err := post.HardDelete(ctx, ex, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := post.HardDelete(ctx, ex, p.ID); !errors.Is(err, runtime.ErrNoRow) {
		t.Errorf("deleting a gone row: %v, want ErrNoRow", err)
	}
}

func TestUniqueAndForeignKeyRules(t *testing.T) {
	a := newAuthor(t, "uniq@x")
	n := author.Create()
	n.SetEmail("uniq@x")
	if _, err := n.Insert(ctx, ex); !errors.Is(err, runtime.ErrUniqueViolation) {
		t.Errorf("a duplicate email: %v", err)
	}
	dup := author.Row{ID: a.ID, Email: "other@x"}
	if err := author.Insert(ctx, ex, &dup); !errors.Is(err, runtime.ErrUniqueViolation) {
		t.Errorf("a duplicate key: %v", err)
	}
	p := post.Create()
	p.SetAuthorID([16]byte{9})
	p.SetTitle("orphan")
	p.SetAt(t0)
	if _, err := p.Insert(ctx, ex); !errors.Is(err, runtime.ErrForeignKeyViolation) {
		t.Errorf("a post with no author: %v", err)
	}
}

func TestDeleteCascades(t *testing.T) {
	a := newAuthor(t, "cascade@x")
	newPost(t, a.ID, "c1", 0, "", t0)
	newPost(t, a.ID, "c2", 0, "", t0)
	if err := author.Delete(ctx, ex, a.ID); err != nil {
		t.Fatal(err)
	}
	n, err := post.New().AuthorIDEq(a.ID).Count(ctx, ex)
	if err != nil || n != 0 {
		t.Errorf("posts left after their author: %d %v", n, err)
	}
}

func TestChecksAndGeneratedColumns(t *testing.T) {
	a := newAuthor(t, "checks@x")
	p := newPost(t, a.ID, "héllo", 0, "", t0)
	got, _, err := post.New().IDEq(p.ID).One(ctx, ex)
	if err != nil || got.TitleLen.V != 5 {
		t.Fatalf("the generated column: %+v %v", got, err)
	}
	p.Ver = 1
	m := post.Mutate(p)
	m.SetTitle("hi")
	if err := m.Update(ctx, ex); err != nil {
		t.Fatal(err)
	}
	if got, _, _ = post.New().IDEq(p.ID).One(ctx, ex); got.TitleLen.V != 2 {
		t.Errorf("the generated column after an update: %+v", got)
	}
	m = post.Mutate(got)
	m.SetHits(-1)
	if err := m.Update(ctx, ex); !errors.Is(err, runtime.ErrCheckViolation) {
		t.Errorf("a failing CHECK: %v", err)
	}
	n := post.Create()
	n.SetAuthorID(a.ID)
	n.SetTitle("neg")
	n.SetHits(-5)
	n.SetAt(t0)
	if _, err := n.Insert(ctx, ex); !errors.Is(err, runtime.ErrCheckViolation) {
		t.Errorf("an insert failing a CHECK: %v", err)
	}
}
`
