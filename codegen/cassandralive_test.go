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
	"time"

	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/codegen"
	"github.com/gsoultan/storm/v2/compile/cqlddl"
	"github.com/gsoultan/storm/v2/schema"
)

const cqlDSNVar = "STORM_CQL_DSN"

// cqlGenerate generates s for Cassandra under internal/<base>, writes src
// (with IMPORTPATH, PKG and its DDL filled in) as its live test, runs it, and
// requires every named test to pass.
func cqlGenerate(t *testing.T, s *schema.Schema, prefix, pkgs, src string, mustPass []string) {
	t.Helper()
	sweepGenerated(t, prefix)
	stmts, err := cqlddl.Statements(s)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	base := prefix + strconv.Itoa(os.Getpid())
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
	src = strings.ReplaceAll(cqlMain+src, "IMPORTPATH", "github.com/gsoultan/storm/v2/internal/"+base)
	src = strings.ReplaceAll(src, "PKG", base)
	src = strings.Replace(src, "\t// DDL\n", ddl.String(), 1)
	var imp strings.Builder
	for _, p := range strings.Fields(pkgs) {
		imp.WriteString("\t\"github.com/gsoultan/storm/v2/internal/" + base + "/" + p + "\"\n")
	}
	if strings.Contains(src, base+".") {
		imp.WriteString("\t\"github.com/gsoultan/storm/v2/internal/" + base + "\"\n")
	}
	src = strings.Replace(src, "\t// IMPORTS\n", imp.String(), 1)
	if err := os.WriteFile(filepath.Join(dir, "live_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", "-v", "-timeout", "300s", "./internal/"+base+"/")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "STORM_DSN="+os.Getenv(cqlDSNVar))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the generated package does not run against Cassandra:\n%s", out)
	}
	if testing.Verbose() {
		t.Logf("%s", out)
	}
	for _, name := range mustPass {
		if !strings.Contains(string(out), "--- PASS: "+name) {
			t.Errorf("%s did not run:\n%s", name, out)
		}
	}
}

func TestGeneratedPackageRunsAgainstCassandra(t *testing.T) {
	if os.Getenv(cqlDSNVar) == "" {
		t.Skip(cqlDSNVar + " unset")
	}
	cqlGenerate(t, cqlModel(), "cqlgen", "author post", cqlLiveSrc, []string{
		"TestKeyedAndScannedReads",
		"TestPredicatesAreFinishedClientSide",
		"TestOrderingAndPaging",
		"TestVersionedUpdateIsOptimistic",
		"TestBulkWrites",
		"TestSoftDeleteAndRestore",
		"TestUniqueAndForeignKeyRules",
		"TestDeleteCascades",
		"TestChecksAndGeneratedColumns",
	})
}

const cqlMain = `package PKG_test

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
	// IMPORTS
)

var (
	_ = errors.Is
	_ = time.Now
	_ = runtime.ErrNoRow
	_ = strconv.Itoa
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

`

const cqlLiveSrc = `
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

// The relation model a Cassandra package runs: a has-many with soft delete on
// the child, its inverse, a many-to-many, a fetch plan, and the EXISTS
// predicates, probes and per-parent limits they bring.
type cqAuthor struct {
	storm.Model
	Name  string
	Posts []cqPost
	Likes []cqTag
}

func (a *cqAuthor) Plans(p *storm.Plans) { p.Named("Feed").With(&a.Posts) }

type cqPost struct {
	storm.Model
	Title     string
	Views     int64
	DeletedAt *time.Time
	Author    cqAuthor
}

func (p *cqPost) Schema(t *storm.Table) { t.SoftDelete(&p.DeletedAt) }

// Joins declares an inner join to the parent, ordered, and cqAuthor's a left
// join to the children, so both kinds run.
func (p *cqPost) Joins(j *storm.Joins) {
	var a cqAuthor
	j.Named("WithAuthor").
		Inner(&a, &p.Author).
		Take(&p.Title, "Title").
		Take(&p.Views, "Views").
		Take(&a.Name, "AuthorName").
		OrderDesc(&p.Views)
}

// Aggregates declares a grouped aggregation with a FILTER and a HAVING, one
// ordered by a measure, and one over the whole table.
func (p *cqPost) Aggregates(a *storm.Aggregates) {
	by := a.Named("ByAuthor")
	by.By(&p.Author)
	n := by.Count("Posts")
	by.Sum(&p.Views, "Views")
	by.Max(&p.Views, "TopViews")
	by.CountOf(&p.Views, "Big").Filter(a.Gte(&p.Views, a.Lit(5)))
	by.Having(a.Gt(n, 0))

	top := a.Named("TopAuthors")
	top.By(&p.Author)
	top.OrderDesc(top.Sum(&p.Views, "Views"))

	all := a.Named("Totals")
	all.Count("Posts")
	all.Avg(&p.Views, "Mean")
}

func (a *cqAuthor) Joins(j *storm.Joins) {
	var p cqPost
	j.Named("WithTitles").
		LeftAs("p", &p, j.OnCols("p", "author_id", &a.ID)).
		Take(&a.Name, "Name").
		Take(&p.Title, "Title")
}

// cqNode refers to itself, so its package has the recursive reads.
type cqNode struct {
	storm.Model
	Name     string
	Parent   *cqNode
	Children []cqNode
}

func (n *cqNode) Schema(t *storm.Table) { t.Col(&n.Parent).OnDelete(storm.Cascade) }

// cqNames merges authors and live posts, one branch filtered by a parameter.
var cqNames = storm.Union("CqNames", func(u *storm.UnionSpec) {
	var a cqAuthor
	authors := u.From(&a)
	authors.Take(&a.Name, "Text")
	authors.Const("Kind", "author")

	var p cqPost
	posts := u.From(&p)
	posts.Take(&p.Title, "Text")
	posts.Const("Kind", "post")
	posts.Where(storm.Exprs{}.Gte(&p.Views, u.Param("MinViews")))

	u.OrderAsc("Text")
})

type cqTag struct {
	storm.Model
	Label   string
	Authors []cqAuthor
}

func TestGeneratedRelationsRunAgainstCassandra(t *testing.T) {
	if os.Getenv(cqlDSNVar) == "" {
		t.Skip(cqlDSNVar + " unset")
	}
	s, err := storm.Build(&cqAuthor{}, &cqPost{}, &cqTag{}, &cqNode{}, cqNames)
	if err != nil {
		t.Fatal(err)
	}
	cqlGenerate(t, s, "cqlrel", "cqauthor cqpost cqtag cqauthorcqtag cqnode", cqlRelSrc, []string{
		"TestPlansLoadChildren",
		"TestChildTopKeepsNPerParent",
		"TestManyToManyLoadsThroughTheLinkTable",
		"TestExistsPredicates",
		"TestProbesFilterOnTheChild",
		"TestDeclaredJoins",
		"TestAggregations",
		"TestUnionMergesTheBranches",
		"TestRecursiveDescendsAndAscends",
	})
}

const cqlRelSrc = `
var ctx = context.Background()

type fixture struct {
	ann, bob, cy cqauthor.Row
	posts        map[string]cqpost.Row
}


func seed(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{posts: map[string]cqpost.Row{}}
	author := func(name string) cqauthor.Row {
		n := cqauthor.Create()
		n.SetName(name)
		r, err := n.Insert(ctx, ex)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	sfx := strconv.FormatInt(time.Now().UnixNano(), 36)
	f.ann, f.bob, f.cy = author("ann"+sfx), author("bob"+sfx), author("cy"+sfx)
	post := func(a cqauthor.Row, title string, views int64) {
		n := cqpost.Create()
		n.SetAuthorID(a.ID)
		n.SetTitle(title)
		n.SetViews(views)
		r, err := n.Insert(ctx, ex)
		if err != nil {
			t.Fatal(err)
		}
		f.posts[title] = r
	}
	post(f.ann, "a1", 5)
	post(f.ann, "a2", 9)
	post(f.ann, "a3", 7)
	post(f.bob, "b1", 1)
	post(f.cy, "c1", 3)
	for _, gone := range []string{"a3", "c1"} {
		if err := cqpost.Delete(ctx, ex, f.posts[gone].ID); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func mine(f *fixture) cqauthor.Query {
	return cqauthor.New().IDIn(f.ann.ID, f.bob.ID, f.cy.ID).Order(cqauthor.Name.Asc())
}

func titles(rs []cqpost.Row) string {
	var b []byte
	for _, r := range rs {
		b = append(b, r.Title...)
		b = append(b, ' ')
	}
	return string(b)
}

func TestPlansLoadChildren(t *testing.T) {
	f := seed(t)
	rows, err := PKG.CqAuthorWithPosts().Where(cqauthor.ID.In(f.ann.ID, f.bob.ID, f.cy.ID)).
		Order(cqauthor.Name.Asc()).ChildOrder(cqpost.Title.Asc()).All(ctx, ex)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || titles(rows[0].Posts) != "a1 a2 " || titles(rows[1].Posts) != "b1 " || len(rows[2].Posts) != 0 {
		t.Fatalf("the plan: %+v", rows)
	}
	feed, err := PKG.CqAuthorFeed().Where(cqauthor.ID.Eq(f.ann.ID)).All(ctx, ex)
	if err != nil || len(feed) != 1 || len(feed[0].Posts) != 2 {
		t.Fatalf("the named plan: %+v %v", feed, err)
	}
	back, err := PKG.CqPostWithAuthor().Where(cqpost.ID.Eq(f.posts["b1"].ID)).All(ctx, ex)
	if err != nil || len(back) != 1 || back[0].Author.ID != f.bob.ID {
		t.Fatalf("the inverse: %+v %v", back, err)
	}
}

func TestChildTopKeepsNPerParent(t *testing.T) {
	f := seed(t)
	rows, err := PKG.CqAuthorWithPosts().Where(cqauthor.ID.In(f.ann.ID, f.bob.ID)).Order(cqauthor.Name.Asc()).
		ChildOrder(cqpost.Views.Desc(), cqpost.ID.Asc()).ChildTop(1).All(ctx, ex)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || titles(rows[0].Posts) != "a2 " || titles(rows[1].Posts) != "b1 " {
		t.Fatalf("ChildTop(1): %+v", rows)
	}
}

func TestManyToManyLoadsThroughTheLinkTable(t *testing.T) {
	f := seed(t)
	tag := func(label string) cqtag.Row {
		n := cqtag.Create()
		n.SetLabel(label)
		r, err := n.Insert(ctx, ex)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	x, y := tag("x"), tag("y")
	for _, l := range []cqauthorcqtag.Row{{CqAuthorID: f.ann.ID, CqTagID: x.ID}, {CqAuthorID: f.ann.ID, CqTagID: y.ID},
		{CqAuthorID: f.bob.ID, CqTagID: y.ID}} {
		if err := cqauthorcqtag.Insert(ctx, ex, &l); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := PKG.CqAuthorWithLikes().Where(cqauthor.ID.In(f.ann.ID, f.bob.ID, f.cy.ID)).
		Order(cqauthor.Name.Asc()).ChildOrder(cqtag.Label.Asc()).All(ctx, ex)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || len(rows[0].Likes) != 2 || rows[0].Likes[0].Label != "x" || len(rows[1].Likes) != 1 || len(rows[2].Likes) != 0 {
		t.Fatalf("many-to-many: %+v", rows)
	}
	back, err := PKG.CqTagWithAuthors().Where(cqtag.ID.Eq(y.ID)).All(ctx, ex)
	if err != nil || len(back) != 1 || len(back[0].Authors) != 2 {
		t.Fatalf("the other direction: %+v %v", back, err)
	}
}

func TestExistsPredicates(t *testing.T) {
	f := seed(t)
	has, err := mine(f).Where(cqauthor.HasPosts()).All(ctx, ex, nil)
	if err != nil || len(has) != 2 || has[0].ID != f.ann.ID || has[1].ID != f.bob.ID {
		t.Fatalf("HasPosts: %+v %v", has, err)
	}
	// cy's only post is soft-deleted, so cy has none.
	none, err := mine(f).Where(cqauthor.HasNoPosts()).All(ctx, ex, nil)
	if err != nil || len(none) != 1 || none[0].ID != f.cy.ID {
		t.Fatalf("HasNoPosts: %+v %v", none, err)
	}
	n, err := mine(f).Any(cqauthor.HasNoPosts(), cqauthor.Name.Eq(f.bob.Name)).Count(ctx, ex)
	if err != nil || n != 2 {
		t.Fatalf("an EXISTS under Any: %d %v", n, err)
	}
}

func TestProbesFilterOnTheChild(t *testing.T) {
	f := seed(t)
	rows, err := PKG.CqAuthorHavingPosts(mine(f), cqpost.Views.Gt(8)).All(ctx, ex)
	if err != nil || len(rows) != 1 || rows[0].ID != f.ann.ID {
		t.Fatalf("Having: %+v %v", rows, err)
	}
	rows, err = PKG.CqAuthorNotHavingPosts(mine(f), cqpost.Views.Gt(8)).All(ctx, ex)
	if err != nil || len(rows) != 2 || rows[0].ID != f.bob.ID || rows[1].ID != f.cy.ID {
		t.Fatalf("NotHaving: %+v %v", rows, err)
	}
	n, err := PKG.CqAuthorHavingPosts(mine(f), cqpost.Views.Lt(6)).AndNotHaving(cqpost.Views.Gt(8)).Count(ctx, ex)
	if err != nil || n != 1 {
		t.Fatalf("Having and NotHaving: %d %v", n, err)
	}
}

func TestDeclaredJoins(t *testing.T) {
	f := seed(t)
	// The inner join, in its declared order, with the child's deleted rows
	// out and a call-site predicate on the driving table.
	rows, err := cqpost.New().Unordered().Where(cqpost.AuthorID.In(f.ann.ID, f.bob.ID, f.cy.ID)).AllWithAuthor(ctx, ex)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Title != "a2" || rows[0].AuthorName != f.ann.Name || rows[2].Title != "b1" ||
		rows[2].AuthorName != f.bob.Name {
		t.Fatalf("the inner join: %+v", rows)
	}
	rows, err = cqpost.New().Unordered().Where(cqpost.AuthorID.Eq(f.ann.ID)).Limit(1).AllWithAuthor(ctx, ex)
	if err != nil || len(rows) != 1 || rows[0].Title != "a2" {
		t.Fatalf("the inner join, limited: %+v %v", rows, err)
	}
	// The left join keeps cy, whose only post is deleted, with no title.
	left, err := cqauthor.New().Unordered().Where(cqauthor.ID.In(f.ann.ID, f.bob.ID, f.cy.ID)).AllWithTitles(ctx, ex)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string][]string{}
	for _, r := range left {
		title := "-"
		if r.Title.Valid {
			title = r.Title.V
		}
		byName[r.Name] = append(byName[r.Name], title)
	}
	if len(left) != 4 || len(byName[f.ann.Name]) != 2 || byName[f.cy.Name][0] != "-" || byName[f.bob.Name][0] != "b1" {
		t.Fatalf("the left join: %v", byName)
	}
}

func TestAggregations(t *testing.T) {
	f := seed(t)
	q := cqpost.New().Where(cqpost.AuthorID.In(f.ann.ID, f.bob.ID, f.cy.ID))
	by, err := q.AllByAuthor(ctx, ex)
	if err != nil {
		t.Fatal(err)
	}
	// Grouped by author; cy's only post and ann's a3 are deleted. The groups
	// come in key order, and which of ann and bob sorts first is chance: their
	// ids are uuidv7s made in the same millisecond, whose remaining bits are
	// random. So each group is found by its author rather than its place.
	if len(by) == 2 && by[0].AuthorID != f.ann.ID {
		by[0], by[1] = by[1], by[0]
	}
	if len(by) != 2 || by[0].AuthorID != f.ann.ID || by[0].Posts != 2 || by[0].Views.V.String() != "14" ||
		by[0].TopViews.V != 9 || by[0].Big != 2 || by[1].AuthorID != f.bob.ID || by[1].Posts != 1 || by[1].Big != 0 {
		t.Fatalf("ByAuthor: %+v", by)
	}
	top, err := q.AllTopAuthors(ctx, ex)
	if err != nil || len(top) != 2 || top[0].Views.V.String() != "14" || top[1].Views.V.String() != "1" {
		t.Fatalf("TopAuthors: %+v %v", top, err)
	}
	if one, err := q.Limit(1).Offset(1).AllTopAuthors(ctx, ex); err != nil || len(one) != 1 || one[0].Views.V.String() != "1" {
		t.Fatalf("a page of TopAuthors: %+v %v", one, err)
	}
	tot, err := q.AllTotals(ctx, ex)
	if err != nil || len(tot) != 1 || tot[0].Posts != 3 || tot[0].Mean.V.String() != "5" {
		t.Fatalf("Totals: %+v %v", tot, err)
	}
	none, err := cqpost.New().Where(cqpost.Views.Gt(1 << 40)).AllTotals(ctx, ex)
	if err != nil || len(none) != 1 || none[0].Posts != 0 || none[0].Mean.Valid {
		t.Fatalf("Totals over no rows: %+v %v", none, err)
	}
}

func TestUnionMergesTheBranches(t *testing.T) {
	f := seed(t)
	names, err := PKG.CqNames(ctx, ex, 4, 100000)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for i, n := range names {
		if i > 0 && names[i-1].Text > n.Text {
			t.Fatalf("out of order at %d: %+v", i, names)
		}
		kinds[n.Text] = n.Kind
	}
	// b1 has too few views, and a3 and c1 are deleted in every seed.
	if kinds[f.ann.Name] != "author" || kinds["a2"] != "post" || kinds["b1"] != "" || kinds["a3"] != "" || kinds["c1"] != "" {
		t.Fatalf("the merged rows: %v", kinds)
	}
	if two, err := PKG.CqNames(ctx, ex, 4, 2); err != nil || len(two) != 2 {
		t.Fatalf("the cap: %+v %v", two, err)
	}
}

func TestRecursiveDescendsAndAscends(t *testing.T) {
	//   root
	//   |- child - grandchild
	//   \- sibling
	node := func(name string, parent *cqnode.Row) cqnode.Row {
		n := cqnode.Create()
		n.SetName(name)
		if parent != nil {
			n.SetParentID(parent.ID)
		}
		r, err := n.Insert(ctx, ex)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	root := node("root", nil)
	child := node("child", &root)
	node("sibling", &root)
	grand := node("grandchild", &child)
	names := func(rs []cqnode.Row) map[string]bool {
		m := map[string]bool{}
		for _, r := range rs {
			m[r.Name] = true
		}
		return m
	}
	for depth, want := range map[int64]int{1: 1, 2: 3, 10: 4} {
		got, err := cqnode.Descend(ctx, ex, [][16]byte{root.ID}, depth)
		if err != nil || len(got) != want {
			t.Fatalf("descend to %d: %+v %v", depth, got, err)
		}
	}
	up, err := cqnode.Ascend(ctx, ex, [][16]byte{grand.ID}, 10)
	if n := names(up); err != nil || len(up) != 3 || !n["root"] || !n["child"] || n["sibling"] {
		t.Fatalf("ascend: %+v %v", up, err)
	}
	if _, err := cqnode.Descend(ctx, ex, [][16]byte{root.ID}, 0); err == nil {
		t.Error("an unbounded traversal ran")
	}
}
`
