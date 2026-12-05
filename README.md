# storm

> **Every other Go ORM builds SQL at runtime. storm builds it at compile time —
> including the dynamic queries.**

An embeddable ORM for PostgreSQL and Go. Generated, not reflected. Imported,
not deployed. Zero CGO; the driver lives behind a four-method port.

**Model-first:** one plain Go struct per table — no tags, no DSL. Everything
the type cannot say goes in a `Schema` method using **field pointers**, so the
editor enforces names and refactors follow them. storm emits reviewable
migrations and **applies none of them** — unless you call `migrate.Auto`, the
opt-in automigrate for databases whose cost of being wrong is low.

> **Renamed from `raorm` (2026-08-27).** The module path is now
> `github.com/gsoultan/storm`, and **v0.2.0 is the first usable version under
> it** — GitHub's redirect makes the older tags *visible* under this path, but
> their `go.mod` declares the old one and Go rejects the mismatch. v0.1.x
> remains available as `github.com/gsoultan/raorm`. See
> [CHANGELOG.md](CHANGELOG.md) for the two-step migration.

## Status

**v1.0.0 is tagged — the API is stable.** Breaking the surface
[docs/STABILITY.md](docs/STABILITY.md) names now costs a major version; the
compiler's internals (`codegen`, `compile/*`, `schema`) are explicitly outside
it. The read path, migrations, relations, writes, the typed escape hatch and
the tooling gate are built, benchmarked and hardened; the first
adopter migrated a whole bounded context (M6) and runs on the published module
— and as of v0.15.0 that adopter runs **entirely** on storm: nine bounded
contexts, sqlc removed, 300-odd queries. That migration is what v1.0 waited
on, and what it cost storm is worth stating plainly, because one adopter going
deep is not the same as two going wide:
it found composite foreign keys, partitioned tables, functions/views/triggers,
a pinned-connection adapter, five things `storm import` was losing in silence,
and one silent wrong answer — a null check consumed the arena slot the next
predicate read, so `a = ? AND b IS NOT NULL AND c = ?` returned the wrong rows
while every pair of those three returned the right ones.
A second adopter would push on shapes this one never writes, and MySQL and
MariaDB have no adopter at all — supported and tested on every commit, running
in nobody's production. The API promise covers them; the evidence behind them
is storm's own tests.
v0.3.0 added model discovery, declared aggregations and joins, full-text
search, range types and typed constraint errors — and a MySQL DDL back end that
is **not** a runtime target
([ADR-0007](docs/adr/0007-mysql-runtime-needs-a-second-decoder-family.md)).
v0.4.0 makes every supported column type **filterable** — arrays and jsonb
round-tripped but could only be tested for NULL — and fixed a silent wrong
answer: through v0.3.0, two list predicates in one query bound the same list
twice and returned the wrong rows without erroring. **v0.4.1 fixes another, in
every version that has had `numeric`**: a `Decimal` whose scale is not a
multiple of four and whose value passes roughly 9.2e15 was encoded as zero, or
as a wrapped value that looks plausible.

**v0.5.0 closes the escape hatch's injection vector** — a `storm.SQL` statement
now runs only if `storm generate` PREPAREd its exact text, so **upgrading
requires regeneration** — and adds declared unions, declared parameters, the
anti-join, many-to-many, top-N by a measure, `AnyOf` for OR across whole
conditions, and **every index PostgreSQL has** — operator classes, collations,
`INCLUDE`, partial, expression, `NULLS NOT DISTINCT`, storage parameters, all
six access methods, `CONCURRENTLY` in migrations — plus MySQL's prefix,
`FULLTEXT` and invisible forms, each refused on the target that lacks it.
Upsert follows: **every unique index is a conflict target**, including the
expression and partial ones, with `DoNothing()` and a bulk form.
It carries two more silent failures: through v0.4.1 a table
past 512 filterable columns built its predicates from a wrapped child's
fragment table in a composed statement, and a `Batch` given no callback hung
the connection instead of reporting an error.

**v0.6.0 adds row locking** — `ForUpdate`, `ForUpdateSkipLocked`,
`ForUpdateNoWait` and the three `ForShare` forms — so a queue worker's claim
and a read-modify-write inside a transaction stay on the typed path. The lock
is part of the statement and so part of its cache key, `SKIP LOCKED` is proven
against two concurrent transactions, and a locked read is refused wherever
PostgreSQL refuses one.

**v0.7.0 adds opt-in automigrate** (`migrate.Auto`), which takes an advisory
lock, computes the plan *after* taking it, and applies it in one transaction —
because `CREATE SCHEMA IF NOT EXISTS` is not atomic, and four processes racing
it leave three of them failed. **v0.9.0 and v0.10.0 add soft delete**, with the
part that is usually got wrong: a unique constraint on a soft-delete table
becomes a PARTIAL unique index scoped to the live rows, so a deleted row stops
holding its email hostage, and the predicate reaches every read path — joins,
aggregates, fetch plans and unions included.

**Functions, views and triggers are part of the model** (v0.14.0), declared
beside it with `storm.Function`, `storm.View` and `storm.Trigger`. The body is
text — storm does not parse PL/pgSQL — but the lifecycle is storm's: creation
order, change detection against the body PostgreSQL actually stored, and the
drop-then-create a trigger needs so a disabled one does not come back disabled.
**Composite foreign keys** land with them, via `t.ForeignKey(...).References(...)`:
a single-column key to `identities(id)` lets a row in one tenant reference a
parent in another, and only a key carrying the tenant stops it. Together these
were what stood between an existing schema and letting storm own its DDL — the
first adopter's whole schema, 28 functions and 38 triggers included, now imports
to a model that diffs empty against the database it came from.

**MySQL 8 and MariaDB are runtime targets.** The dialect is a build-time
parameter, `compile/mysql` and `compile/mariadb` hold the SQL each engine
actually accepts, `runtime/mydec` decodes the little-endian binary protocol, and
`runtime/mydrv` is a **stdlib-only** adapter that speaks the wire directly — TLS,
`caching_sha2_password`, a bounded pool, pinned transactions, and cancellation
that sends `KILL QUERY` from a second connection rather than just walking away.
Constraint violations arrive as the same `runtime.ConstraintError` PostgreSQL
produces, so a handler is written once. `storm generate -dialect mysql` (or
`mariadb`) is the whole of the wiring. An adopter who targets only PostgreSQL
links none of it.

**SQL Server is a runtime target too, and Oracle an experimental one.** SQL
Server has its own stdlib-only TDS client, `runtime/msdrv`, and as of v1.2.0
the whole migration half: `storm diff`, `storm verify` and `migrate.AutoMSSQL`.
Oracle generates, imports, diffs and upserts through any `database/sql` driver
via `runtime/sqldrv`. It is experimental in the sense
[docs/STABILITY.md](docs/STABILITY.md) defines, and
[docs/DIALECTS.md](docs/DIALECTS.md) lists what each engine does differently
and why.

**SQLite is a runtime target, with no server and no C toolchain.**
`storm generate -dialect sqlite` emits the same table API over
`runtime/sqlitedrv`, through `database/sql` and the pure-Go
[modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) driver, which the
adopter imports and storm does not. `storm import`, `storm diff`,
`storm verify` and `migrate.AutoSQLite` work against a database file. Every
change SQLite has no `ALTER` for becomes one table rebuild per table, with the
destructive guard kept step by step and foreign keys checked before the
commit. [docs/DIALECTS.md](docs/DIALECTS.md#sqlite-what-works-today) lists
what differs.

**CockroachDB is a runtime target, through the PostgreSQL client.**
`storm generate -dialect cockroach` emits the same table API over
`runtime/caduceusdrv`: CockroachDB speaks PostgreSQL's protocol, so the
decoders and almost all of the SQL are PostgreSQL's, and `storm ddl -dialect
cockroach` renders the DDL it accepts. What it cannot do faithfully — grouping
sets, `LOCK TABLE`, and the skip-locked queue claim, which CockroachDB applies
after a read's limit — is not generated, and the DDL constructs it lacks are
refused by name. The migration commands are PostgreSQL's only.
[docs/DIALECTS.md](docs/DIALECTS.md#what-differs-on-cockroachdb-and-why) lists
what differs.

**ClickHouse is a runtime target, with what it lacks emulated.**
`storm generate -dialect clickhouse` emits the table API over
`runtime/chdrv`, a `database/sql` adapter for the driver you import (storm is
tested against caduceus's). ClickHouse reports no UPDATE or DELETE count and
enforces no primary, unique or foreign key, so `chdrv` counts the rows a
write selects and checks every key `storm ddl -dialect clickhouse` records,
performing `ON DELETE` itself. There are no transactions or row locks: a
`StartTx` is a unit of work that says so on rollback, and the locking reads
and upserts are not generated.
[docs/DIALECTS.md](docs/DIALECTS.md#what-differs-on-clickhouse-and-why) lists
what differs, and where each emulation stops.

**Cassandra and ScyllaDB run native CQL.** `storm generate -dialect
cassandra` emits the table API over `runtime/caduceusdrv/cqldrv`, which runs
each statement as CQL through caduceus: a read that names the whole primary
key reads those partitions, any other read is a scan filtered at the server
and finished on the client, and every insert, update and delete is a
lightweight transaction. Unique and foreign keys, defaults and `ON DELETE`
are held by the driver from the rules `storm ddl -dialect cassandra` records,
and so are `CHECK` constraints and generated columns. Relations, fetch plans
and the EXISTS predicates run in the driver over the tables they name, and
so do declared joins, hash-joined by key, and aggregations, grouped in the
driver. Unions and recursive reads are refused by name for now; they are
being added in stages.
[docs/DIALECTS.md](docs/DIALECTS.md#cassandra-and-scylladb-run-native-cql)
says what works and what each read costs.

**MongoDB is a back end, not a dialect**
([ADR-0004](docs/adr/0004-mongodb-as-backend.md)), and unreleased.
`storm generate -dialect mongo` emits the same table API — the statements are
command documents rather than SQL — over `runtime/mgdrv`, another stdlib-only
client. A reference must say how it is stored (`OnDocument(storm.Reference())`),
and what has no faithful document form is refused at generate time, by name;
[docs/DIALECTS.md](docs/DIALECTS.md#mongodb-is-a-back-end-not-a-dialect) lists
both. [`examples/library`](examples/library) runs against MongoDB 7 in CI.

The milestone log with
every exit gate is [docs/PLAN.md](docs/PLAN.md), what would still stop a
team adopting this is written down, with gates, in
[docs/PRODUCTION-READINESS.md](docs/PRODUCTION-READINESS.md), and where the
declared surface ends is
[docs/COMPLEX-QUERIES.md](docs/COMPLEX-QUERIES.md).

Every claim below is a test or a benchmark in this repository. The quickstart
is executable: [`examples/blog`](examples/blog) runs as a test in CI, so it
cannot drift from the library the way prose does.

## Start here

- **Deciding whether to use it:** [docs/WHY-STORM.md](docs/WHY-STORM.md) —
  storm against sqlc, GORM, Ent, Bun and raw pgx, the numbers, and where
  storm is weaker, MySQL included.
- **New to storm:** [docs/GETTING-STARTED.md](docs/GETTING-STARTED.md) — from
  an empty module to a running query, migrations and CI checks included.
- **Coming from GORM:** [docs/MIGRATING-FROM-GORM.md](docs/MIGRATING-FROM-GORM.md)
  — adopt the tables GORM created without renaming anything, then port one
  bounded context at a time.
- **Coming from sqlc:** [docs/MIGRATING-FROM-SQLC.md](docs/MIGRATING-FROM-SQLC.md).
- **The tour, once you are set up:** [docs/EXAMPLE.md](docs/EXAMPLE.md), then
  [docs/API.md](docs/API.md) and [docs/REFERENCE.md](docs/REFERENCE.md).

## The sixty-second tour

```go
// The model: a plain struct. *T = nullable, Xxx Yyy = foreign key,
// []T = has-many. Field pointers declare the rest.
type Author struct {
    storm.Model            // uuid id + created_at/updated_at
    Name     string
    Email    string
    Articles []Article
}

func (a *Author) Schema(t *storm.Table)           { t.Unique(&a.Email) }
func (a *Author) Plans(p *storm.Plans)            { p.Named("Feed").With(&a.Articles) }
func (a *Author) Projections(p *storm.Projections) { p.Named("Card", &a.Name, &a.Email) }
```

```go
// Typed queries. A dynamic query has a bounded set of shapes; each compiles
// once, and a warm call allocates NOTHING to build its SQL.
rows, err := article.New().
    Where(article.AuthorID.Eq(id), article.PublishedAt.IsNotNull()).
    Order(article.PublishedAt.Desc()).
    All(ctx, ex, nil)

// The semi-join: authors who HAVE a published article. Child predicates are
// typed by the child's package; one EXISTS probe per row.
store.AuthorHavingArticles(author.New(), article.PublishedAt.IsNotNull())

// The named plan: authors WITH their articles — exactly two round trips
// whatever the row count, and reading an unloaded relation DOES NOT COMPILE.
feed, err := store.AuthorFeed().Limit(10).All(ctx, ex)

// Many-to-many: a slice on BOTH sides, and storm generates the join table.
// Three round trips — parents, links, far side — at any counts, not per parent.
type Post struct { storm.Model; Tags []Tag }
type Tag  struct { storm.Model; Posts []Post }   // → post_tags(post_id, tag_id)
rows, err := store.PostWithTags().All(ctx, ex)

// Writes are masked: unset columns take their database defaults, and an
// UPDATE writes only what was assigned. A version column makes stale writers
// lose loudly. Graph writes flush in FK order, one batch, atomic.
n := author.Create(); n.SetName("Ada"); n.SetEmail("ada@example.com")
ada, err := n.Insert(ctx, ex)

// Declared aggregations: GROUP BY without dropping to SQL. The result types
// are PostgreSQL's, not the input's — count is int64, sum(numeric) is a
// NULLABLE Decimal, because over zero rows it IS null. Each declaration hands
// back a handle, so a later clause refers to it by value, not by string.
func (o *Order) Aggregates(a *storm.Aggregates) {
    b := a.Named("ByStatus")
    b.By(&o.Status)
    orders := b.Count("Orders")
    b.Sum(&o.Total, "Revenue")
    b.Having(a.Gt(orders, 0))
}
rows, err := order.New().Where(order.PlacedAt.Gte(t)).AllByStatus(ctx, ex)

// Joins project ACROSS tables, declared with field pointers into a local var.
// LEFT is in the type: anything from the right side is Null[T].
func (o *Order) Joins(j *storm.Joins) {
    var c Customer
    j.Named("WithCustomer").Inner(&c, &o.Customer).
        Take(&o.ID, "OrderID").Take(&c.Email, "Email").OrderDesc(&o.PlacedAt)
}
rows, err := order.New().Where(order.Status.Eq("paid")).AllWithCustomer(ctx, ex)

// Every supported type is filterable, and the handle's TYPE decides how:
// Age.Like(...) does not compile. Arrays and jsonb get the operators a GIN
// index answers — never equality, which on both is a trap dressed as a feature.
product.New().Where(product.Tags.Overlaps("sale", "clearance"))         // &&
product.New().Where(product.Attrs.Contains(runtime.JSON(`{"c":"red"}`))) // @>
product.New().Where(product.Attrs.HasAllKeys("colour", "size_cm"))       // ?&
stockitem.New().Where(stockitem.OnHand.NotIn(0, 1))                      // <> ALL
customer.New().Where(customer.Email.ILike("ada@%"))                      // ILIKE

// Declared reports: a GROUP BY, the expressions over it, and the window
// frame a moving average needs. Predicates still compose at the call site.
func (o *Order) Aggregates(a *storm.Aggregates) {
    t     := a.Named("Trend")
    day   := t.ByExpr("Day", a.DateTrunc("day", &o.PlacedAt))
    since := t.Param("Since")            // "the last N days", fixed shape
    n     := t.Count("Orders").Filter(a.Gte(&o.PlacedAt, since))
    paid  := t.Count("Paid").Filter(a.Eq(&o.Status, "paid"))
    rev   := t.Sum(&o.Total, "Revenue")

    t.CountDistinct(&o.Customer, "Buyers")
    t.Compute("PaidRate", a.Div(paid, a.NullIf(n, a.Lit(0))))   // numeric, not 0 or 1
    t.AvgOver(rev, "Revenue7d", a.Over().OrderByAsc(day).
        Rows(a.Preceding(6), a.CurrentRow()))                   // a MOVING average
}

// The anti-join, and both halves in one statement: bought this, never that.
store.CustomerHavingOrders(customer.New(), coffee).AndNotHaving(equipment)

// A UNION: several tables merged, ordered and capped as a MERGE — twenty rows
// is the twenty most recent THINGS, not twenty of each. It has no driving
// table, so it is declared as a var rather than a method.
var Activity = storm.Union("Activity", func(u *storm.UnionSpec) { /* ... */ })
recent, err := store.Activity(ctx, ex, actorID, 20)

// Anything PostgreSQL can run, typed, validated against the model at
// generate time — mismatches fail the build naming the column and the fix.
// Only these DECLARED statements run: a statement assembled at run time is
// refused before it reaches the server, so the escape hatch is not one.
var Top = storm.SQL[TopRow](`WITH ranked AS (...) SELECT ... LIMIT $1`)
var Purge = storm.SQLExec(`DELETE FROM sessions WHERE expires_at < now()`)
```

## The numbers

Measured, never quoted from memory — the methodology and every caveat live in
[`bench/RESULTS.md`](bench/RESULTS.md). At 1,000 rows, allocations per query:

| storm | raw pgx | sqlc | Bun | Ent | GORM |
|---|---|---|---|---|---|
| **6** | 5,012 | 5,022 | 13,898 | 23,015 | 23,932 |

> **Re-measured for v1.2.0 on Go 1.27.1 (2026-09-25).** storm's count is the
> same as on Go 1.26.6; the rivals moved by one or two. The wall-clock figures
> were checked rather than re-published, and
> [`bench/RESULTS.md`](bench/RESULTS.md) says why.

Wall clock is round-trip-dominated for every ORM — the honest claims are
allocations, GC pressure (storm 17 GCs vs pgx's 81 on the 2M-row workload),
and the plans: `Exists()` is a `LIMIT 1` probe, relation loads carry no
useless `ORDER BY`, per-parent limits lower to `LATERAL` (measured 34× over
`row_number()` at 100 parents), and projections make index-only scans
possible.

## Tooling

Install it, run it, write no bootstrap. There is no registry to maintain and
no `main` to keep in step with your models — storm finds them by parsing
([ADR-0006](docs/adr/0006-discovery-replaces-the-bootstrap.md)):

```console
go install github.com/gsoultan/storm/v2/cmd/storm@latest
go get github.com/gsoultan/storm/v2/tool     # once per module

storm generate [dir]    # one package per table + the context package
      watch <dir>       # regenerate on save; leave it running while you edit
      models            # what discovery found, and which rule matched
      diff <name>       # a reviewable migration; never applied by storm
      verify            # drift: model vs database
      verify -stale     # generated code vs model (no database, unless you declare storm.SQL)
      diff <name> -down # ...with a .down.sql beside every .up.sql
      diff <name> -replay # built on what the migrations directory makes, not the dev database
      verify -pending   # model vs migrations — "forgot to diff" fails CI
      verify -sum       # no migration edited, added or removed behind storm.sum's back
      sum               # record a deliberate edit in storm.sum
      lint              # every named plan costed in round trips, budgeted
      explain           # every statement planned by the server; large seq scans flagged
      import            # an existing database, written back as a model draft
      portable <engine> # what in this model does NOT cross to another engine
```

A type is a model when it embeds `storm.Model`, or declares a `Schema`, `Plans`
or `Projections` method, or carries `//storm:model`; `//storm:ignore` opts out.
A type embedded in another struct is a **mixin**, not a table. `storm models`
prints the verdict and the rule behind it.

Field pointers still resolve at runtime — storm writes the bootstrap it used to
ask you for, runs it, and removes it. The hand-written
`tool.Main(model.All(), model.Queries())` is still supported and generates
byte-identical code ([EXAMPLE §2](docs/EXAMPLE.md)).

**You do not have to remember to regenerate.** The step cannot be removed — Go
has no build hook — but two things remove the remembering. `storm watch` keeps
the tree current as you save. And generated code carries a **shape assertion**,
so a model that gained, lost, renamed or reordered a field stops the build
naming that field, instead of silently missing it:

```
store/shape.gen.go:57:2: too few values in struct literal of type model.Product
```

Changes inside `Schema`, `Plans` or `Projections` are method bodies the type
system cannot see; `storm verify -stale` is still the check for those.

## A worked service

[`examples/orders`](examples/orders) is a Go kit microservice on storm, in its
own module: catalogue, checkout that reserves stock under concurrency, order
retrieval, and a finance report. Its concurrency test puts 12 goroutines
against a stock of 20 and asserts nothing is oversold.

```console
$ cd examples/orders && storm generate store && go test ./orders/
```

## Design documents

[CONCEPT](docs/CONCEPT.md) · [ARCHITECTURE](docs/ARCHITECTURE.md) ·
[DIALECTS](docs/DIALECTS.md) · [COMPARISON](docs/COMPARISON.md) ·
[PLAN](docs/PLAN.md) — the ADRs, including the rejected-ideas list, are under
[docs/adr](docs/adr). Some API sketches in the design docs describe planned
surface (joins with cross-table rows, aggregate projections); the example and
the generated code are the as-built truth.

## Scheduling without a race

```go
During storm.TstzRange                       // in the model
t.Exclude(storm.With(&b.Room, storm.OpEq),
          storm.With(&b.During, storm.OpOverlaps))

booking.New().Where(booking.During.Overlaps(window)).All(ctx, ex, nil)
```

Half-open by default, so `[09:00, 11:00)` and `[11:00, 12:00)` abut rather than
clash. The overlap is enforced by a GiST exclusion constraint — two concurrent
bookings for one room cannot both commit — and the loser gets
`runtime.ErrExclusionViolation`. **No other Go ORM models exclusion
constraints**, and they are the correct answer to booking, scheduling and
rate-plan overlap.

## Full-text search

```go
Search storm.TSVector          // in the model
t.Col(&p.Search).Generated(storm.RawSQL(`to_tsvector('english', name)`)).Index()

product.New().Where(product.Search.WebSearch(q)).All(ctx, ex, nil)
```

Filterable, never readable: a tsvector is index support, so it is absent from
`Row` and from writes. The term is bound, so a search for `'); DROP TABLE --`
is a search for those words. Optional filters compose without a nil check:
`q = product.WhenSet(q, f.MinPrice, product.Price.Gte)`.

On MySQL and MariaDB the answer is a `FULLTEXT` index rather than a column,
and a text column that one covers on its own gets `Matches`:

```go
t.Index(&a.Body).Using(storm.FullText)                  // in the model

article.New().Where(article.Body.Matches(q)).All(ctx, ex, nil)
// MATCH (`body`) AGAINST (REPLACE(?, '*', ' ') IN NATURAL LANGUAGE MODE)
```

Natural-language mode, so the term is words and never operators, and any one
of them is enough. A multi-column `FULLTEXT` index gives no
column `Matches` (InnoDB answers `MATCH` only through an index over exactly its
column list), and there is no `WebSearch` here, because boolean mode ORs its
terms where `websearch_to_tsquery` ANDs them. SQL Server, Oracle, SQLite and MongoDB
have no full-text predicate yet; each needs an index storm does not model.

## Errors you can switch on

Constraint violations are typed at the driver boundary, so a handler never
decodes a SQLSTATE:

```go
_, err := n.Insert(ctx, ex)
switch {
case errors.Is(err, runtime.ErrUniqueViolation):     // 409, and ce.Constraint says which
case errors.Is(err, runtime.ErrForeignKeyViolation): // 400
case runtime.Retryable(err):                          // 40001/40P01 — run it again
}
```

`ConstraintError` names the constraint, table and column and carries **no bound
value**; PostgreSQL's own diagnostic does, and it stays reachable through
`Unwrap`. Anything storm has no opinion about comes back unchanged.

## Hooks

```go
db := hooks.WrapDB(pool, hooks.Hooks{After: func(ctx context.Context, s *hooks.Statement) {
    slog.DebugContext(ctx, "sql", "sql", s.SQL, "rows", s.Rows, "took", s.Duration, "err", s.Err)
}})

article.Hooks.BeforeCreate = func(ctx context.Context, ex storm.Executor, n *article.Ins) error {
    n.SetAuthorID(authorFrom(ctx))
    return nil
}
```

Statement hooks see every statement through one wrapped Executor; lifecycle
hooks run around each table's Insert, Update, Delete and full-row reads, in
the caller's transaction. Both cost nothing when unset. See
[docs/API.md § 8d](docs/API.md).

## Caching reads in Redis

```go
cached := qcache.New(pool, redisdrv.Open(redisdrv.Options{Addr: "cache:6379"}), qcache.Options{})

ctx = qcache.Scoped(ctx, tenantID)
list, err := product.New().Where(product.Active.Eq(true)).
    List(qcache.For(ctx, time.Minute, "products"), cached)

err = cached.Invalidate(ctx, "products") // after the write commits
```

Opt-in per call, keyed by who asked, invalidated by tag, and never the reason
a query fails. The Redis client is stdlib-only. See
[docs/CACHING.md](docs/CACHING.md).

## Boundaries

No applied DDL. No lazy loading — ever; unloaded relations do not compile. No
runtime dialect branch. No reflection under `runtime/`. Every "no" is a year
of maintenance not spent; the reasoning lives in the ADRs.
