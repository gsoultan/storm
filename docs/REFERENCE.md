---
tags: [storm, reference, model]
updated: 2026-09-04
status: as-built — the modelling surface, verified against the shipped API
---

# Reference: declaring the model

[[EXAMPLE]] is the one-page introduction and [[API]] is the query surface. This
document is the other half: everything you can say in a `Schema` method, and the
relationship shapes storm knows how to generate.

> **Rewritten 2026-09-04.** The previous version of this file was a design
> sketch that predated the implementation, and most of its call shapes were
> never built — `t.ForeignKey`, `t.Inverse`, `t.Plan`, `t.Set`, `user.Get(...)`,
> `Between`, a `GroupBy(...).Select(...)` chain. It is easier to trust a short
> document than a long one with a warning on top, so the fiction is gone rather
> than annotated. What is genuinely not built is listed at the end.

## 1. Type mapping

The Go type is the column type. Nothing to annotate:

| Go | PostgreSQL |
|---|---|
| `bool` | `bool` |
| `int16`, `uint16` | `int2` |
| `int32`, `uint32` | `int4` |
| `int`, `int64`, `uint`, `uint64` | `int8` |
| `float32` / `float64` | `float4` / `float8` |
| `string` | `text` |
| `[]byte` | `bytea` |
| `[16]byte`, `storm.UUID` | `uuid` |
| `time.Time` | `timestamptz` |
| `storm.TimeOfDay` | `time` |
| `storm.Decimal` | `numeric` — unbounded unless you say `.Numeric(p, s)` |
| `storm.Interval` | `interval` |
| `storm.TstzRange` | `tstzrange` |
| `storm.TSVector` | `tsvector` |
| `netip.Prefix` | `inet`, or `cidr` with `.Cidr()` |
| `[]T` of a scalar | `T[]` |
| `map[string]string` | `hstore` |
| any other `map` or struct | `jsonb` |
| a named string type with declared values | an enum |
| `*T` | the same, nullable |

`storm.Decimal` is unbounded by default on purpose: `numeric` with no bounds is
legal and means "as much as you need". Money says so — `.Numeric(19, 4)` — and
the generator refuses a precision a `Decimal` cannot carry.

`netip.Prefix` covers both `inet` and `cidr`. An inet is an address that may
carry host bits; a cidr is a network where the *database* forbids them. One Go
type, and `.Cidr()` opts into the stricter one.

## 2. The `Schema` method

Everything the type cannot say. Declared with **field pointers**, so the editor
enforces the names and renaming a field refactors its declaration with it.

```go
func (u *User) Schema(t *storm.Table) {
    t.Col(&u.Email).Size(320)
    t.Col(&u.Balance).Numeric(19, 4)
    t.Col(&u.Status).Default("'pending'")
    t.Col(&u.Org).OnDelete(storm.Cascade)

    t.Unique(&u.Email)
    t.Index(&u.Org, storm.Desc(&u.CreatedAt))
    t.Check(storm.RawSQL(`balance >= 0`))
}
```

### On a column — `t.Col(&f)`

| | |
|---|---|
| `.Size(n)` | `varchar(n)` instead of `text` |
| `.Numeric(p, s)` | precision and scale |
| `.Date()` | `date` rather than `timestamptz` |
| `.Cidr()` | `cidr` rather than `inet` |
| `.Default(sql)` | a database default, e.g. `storm.Now()` |
| `.Generated(expr)` | a generated column — the `tsvector` case |
| `.NotNull()` / `.Nullable()` | override what the type implies |
| `.Unique()` | a single-column unique constraint |
| `.Immutable()` | refuse updates to this column |
| `.Version()` | the optimistic-locking column |
| `.OnDelete(a)` / `.OnUpdate(a)` | FK actions: `storm.Cascade`, `storm.Restrict`, … |
| `.Named(s)` | override the derived column name |
| `.Comment(s)` | a `COMMENT ON COLUMN` |
| `.Index()` | a single-column index |
| `.AcknowledgeNoFK(why)` | required on `storm.AnyRef`; on a reference to a model, leaves its foreign key out — see §6 |

### On the table

| | |
|---|---|
| `t.PrimaryKey(&a, &b)` | a natural or composite key, instead of `storm.Model` |
| `t.Unique(&a, &b)` | a composite unique constraint |
| `t.Index(&a, storm.Desc(&b))` | an index; `storm.Desc` orders a key descending — every clause is in §2a |
| `t.Check(storm.RawSQL(...))` | a check constraint |
| `t.Exclude(...)` | an exclusion constraint — see §5 |
| `t.Through(&field, &JoinModel{})` | many-to-many with a payload — see §4 |
| `t.Name(s)` | override the derived table name |
| `t.Comment(s)` | a `COMMENT ON TABLE` |

### Sharding — `t.ShardKey(&f)`

Declares the column whose value decides which **database** a row lives in.

```go
func (o *Order) Schema(t *storm.Table) {
    t.ShardKey(&o.TenantID)
}
```

| rule | why |
|---|---|
| exactly one column | two keys are two answers for where a row lives, and a query naming one is unfindable under the other |
| `NOT NULL` | NULL names no shard, so the row could not be written anywhere or found again |
| `uuid`, text or an integer | the three shapes `shard.Key` holds. A timestamp would put every write on one shard; a bool is not sharding |

It emits **no DDL**. Each shard holds an ordinary table, and nothing in it
records that other servers hold the rest — which is exactly why the key is
enforced in the type system instead: a sharded model's generated calls take a
`shard.Bound`, so a query that does not name a tenant does not compile.

Generated alongside it, per sharded package:

```go
func ShardKeyOf(r Row) shard.Key      // the key, read from a row
```

and in the context package, `NewUnit()` returns a `*shard.Unit` whose `Add`
takes the `Bound` a write belongs to.

**Refused at generate time** — each names the model and the fix:

- an unsharded table declaring a relation into a sharded one
- two sharded tables related on different shard keys
- a declared join reaching either of those
- an implicit many-to-many touching a sharded table (the synthesized join
  table has only two FK columns, so no shard key fits — declare it with
  `t.Through`)
- a union reading a sharded table (a union has no driving table, so there is
  no shard to run it on)
- a plain `storm.SQL` naming a sharded table — use `storm.ShardedSQL`

See [API](API.md) §8c for the runtime side and
[ADR-0012](adr/0012-a-shard-key-in-the-type-system.md) for why it is a
type rather than a check.

### 2a. Indexes — every clause PostgreSQL has, and MySQL's own

An index is declared once and carries every fact the database can hold about
it. Each fact round-trips: the emitter writes it, introspection reads it back,
and the differ compares it — so a changed operator class is a migration, not a
silent difference.

```go
func (d *Document) Schema(t *storm.Table) {
    // A covering index under the C collation, which is what lets a plain
    // btree serve LIKE 'abc%'; fillfactor leaves room for in-place updates.
    t.Index(storm.Collate(&d.Slug, "C"), storm.NullsFirst(&d.Score)).
        Include(&d.Title, &d.PublishedAt).
        With("fillfactor", "70")

    t.Index(storm.OpClass(&d.Title, "text_pattern_ops"))                   // the opclass route to the same LIKE
    t.Index(storm.OpClass(&d.Meta, "jsonb_path_ops")).Using(storm.GIN)     // a smaller gin that answers only @>
    t.Index(storm.OpClass(&d.Body, "gin_trgm_ops")).Using(storm.GIN)       // ILIKE '%abc%'; installs pg_trgm
    t.Index(&d.PublishedAt).Using(storm.BRIN).With("pages_per_range", "32") // append-only timestamps
    t.Index(storm.IndexExpr(&d.Score, "%s + 1")).Named("ix_score_next")     // an expression key
    t.Index(&d.Ref).Unique().NullsNotDistinct()                             // at most one NULL (PostgreSQL 15+)
}
```

**On the index**

| | |
|---|---|
| `.Using(m)` | `storm.BTree` (default), `storm.Hash`, `storm.GIN`, `storm.GiST`, `storm.SPGiST`, `storm.BRIN`; for MySQL, `storm.FullText` (a single-column one gives that column `Matches`) |
| `.Unique()` | a unique index — btree only |
| `.NullsNotDistinct()` | a unique index treats NULLs as equal (PostgreSQL 15+) |
| `.Include(&a, &b)` | covering columns in the leaf entries — btree, gist, spgist |
| `.With(name, value)` | a storage parameter: `fillfactor`, `deduplicate_items`, `fastupdate`, `gin_pending_list_limit`, `pages_per_range`, `autosummarize`, `buffering` — checked against the method |
| `.Where(storm.RawSQL(...))` | a partial index |
| `.Invisible()` | hidden from the planner, still maintained (MySQL 8.0+) |
| `.Named(s)` | override the derived name; required when two indexes cover the same columns |

**On a key** — each takes a field pointer or another key, so they compose in
any order:

| | |
|---|---|
| `storm.Desc(k)` | descending |
| `storm.NullsLast(k)` / `storm.NullsFirst(k)` | the non-default NULL placement: LAST on a descending key, FIRST on an ascending one — the default placement is refused, because PostgreSQL does not record it and every diff would recreate the index |
| `storm.OpClass(k, "text_pattern_ops")` | an operator class; the classes storm knows are checked against the method |
| `storm.Collate(k, "C")` | a collation for this key |
| `storm.Lower(f)` / `storm.Upper(f)` | `lower(col)` / `upper(col)` |
| `storm.IndexExpr(f, "date_trunc('day', %s)")` | any expression over the column; `%s` is the column, and it must be IMMUTABLE |
| `storm.Prefix(f, n)` | the first `n` characters (MySQL) — the only way a `TEXT` column can be indexed there |

What each target lacks is refused at generate time, naming the alternative:
PostgreSQL has no prefix or invisible index; MySQL has no partial index, no
`INCLUDE`, no operator classes, no gin/gist/brin. `storm portable mysql` lists
every such index. A `TEXT` key without a prefix is refused for MySQL too,
because MySQL refuses the `CREATE`.

**Extensions.** A trigram class needs `pg_trgm`, an exclusion constraint needs
`btree_gist`; the DDL installs each `WITH SCHEMA public`, guarded against a
concurrent applier, and qualifies the classes it installed. A host that keeps
extensions elsewhere declares the class qualified — `"extensions.gin_trgm_ops"`
— and storm's install is a no-op against the copy that exists.

**Foreign keys are indexed for you.** Every foreign key column gets a btree
unless an index you declared already leads with it. PostgreSQL does not do
this, and a child table without one turns every relation load and every
cascading delete into a sequential scan.

## 3. Mixins are embedded structs

A struct of shared columns, with its own `Schema` method, embedded into real
models:

```go
type Auditable struct {
    Version int32
}

func (a *Auditable) Schema(t *storm.Table) {
    t.Col(&a.Version).Default("0").Version()
}

type Order struct {
    storm.Model
    Auditable          // version, and its declaration, come along

    Total storm.Decimal
}
```

A mixin looks exactly like a model — exported, with a `Schema` method — and
being *embedded* is the only thing that tells them apart. Storm classifies it
that way for exactly that reason, and generates no table for it.

## 4. Relationships

**Foreign key** — name the other struct as a field. The column and the
constraint are inferred:

```go
type Article struct {
    storm.Model
    Author Author        // author_id uuid, references authors(id)
}
```

**Has-many** — a slice of the child. Declare it only if you traverse that way.

```go
type Author struct {
    storm.Model
    Articles []Article
}
```

**One-to-one** is a foreign key that is unique. There is no separate
declaration, because there is no separate concept:

```go
func (p *Profile) Schema(t *storm.Table) {
    t.Col(&p.User).Unique().OnDelete(storm.Cascade)   // unique FK => one-to-one
}
```

**Many-to-many** is a slice on **both** sides. Storm generates the join table:

```go
type Post struct { storm.Model; Tags []Tag }
type Tag  struct { storm.Model; Posts []Post }
// → post_tags(post_id, tag_id)
```

Three round trips at any row count — parents, links, far side — not one per
parent. A join would return the same tag once per post carrying it, which is the
row multiplication a batch loader exists to avoid.

**Self-referential many-to-many** is a slice of the same type. The two columns
cannot both be named for the table, so the second is named for the **field**:

```go
type Post struct { storm.Model; Related []Post }
// → post_related(post_id, related_id), both referencing posts
```

The edge is directed and stored once: inserting A→B does not make B→A, because
"related to" and "follows" are both spelled this way and only one is symmetric.
Two self-referential slices to the same type — `Following` and `Followers` — are
**refused**. They are one relationship seen from both ends, storm cannot tell
that from two, and two generated tables would mean following somebody does not
make you their follower. That is a wrong answer, not a missing feature.

**With a payload**, write the join as a model and name it. Storm generates
nothing — your model *is* the join table:

```go
func (o *Org) Schema(t *storm.Table) {
    t.Through(&o.Members, &Membership{})
}
```

## 5. Table-level constraints

```go
t.Unique(&u.TenantID, &u.Email)          // composite
t.Check(storm.RawSQL(`total >= 0`))
```

An **exclusion constraint** is the one worth spelling out, because the
alternative is a race:

```go
func (b *Booking) Schema(t *storm.Table) {
    // EXCLUDE USING gist (room WITH =, during WITH &&): no two rows may share
    // a room AND overlap in time.
    t.Exclude(
        storm.With(&b.Room, storm.OpEq),
        storm.With(&b.During, storm.OpOverlaps),
    )
}
```

Storing two timestamps and checking in Go loses the boundary cases, and races
anyway. A violation arrives as `runtime.ErrExclusionViolation`.

## 6. Polymorphic associations

Two strategies, and the choice is about referential integrity.

**`storm.OneOfN` — the exclusive arc.** One nullable FK column per variant, with
a check constraint that exactly one is set. The database still enforces every
reference:

```go
type Attachment struct {
    storm.Model
    Subject storm.OneOf2[Post, Comment]     // OneOf2 … OneOf8
}
```

**`storm.AnyRef` — the discriminator.** One `subject_type` + `subject_id` pair,
Rails-style. It cannot have a foreign key, so the database can no longer tell you
the row exists — and storm makes you say that out loud:

```go
type AuditEntry struct {
    storm.Model
    Subject storm.AnyRef
}

func (a *AuditEntry) Schema(t *storm.Table) {
    t.Col(&a.Subject).AcknowledgeNoFK("audit rows outlive their subjects by design")
}
```

Without `AcknowledgeNoFK`, generation fails naming referential integrity and
pointing at `OneOf`. The reason is not paperwork: an `AnyRef` is the one place
storm cannot give the guarantee it gives everywhere else, and a cost you
acknowledged is different from one you did not notice.

**A reference without its foreign key.** The same call on an ordinary reference
keeps the field typed and leaves the constraint out. The column is still
`instance_id`, of the target's key type, indexed, and the relation still loads
and joins; only the `FOREIGN KEY` is gone:

```go
type RetentionHold struct {
    storm.Model
    Instance ProcessInstance
}

func (h *RetentionHold) Schema(t *storm.Table) {
    t.Col(&h.Instance).AcknowledgeNoFK("placing a hold must not wait on the instance's row lock")
}
```

It is for the reference a database deliberately does not enforce: a key whose
check would make a write wait on a lock the referenced row's owner holds, or a
row meant to outlive what it names. The alternative was a bare `uuid` field,
which loses the type, the join and the reason all at once. The reason lands on
the relation (`schema.Relation.NoFK`). Combining it with `OnDelete`, `OnUpdate`
or `ConstraintName` on the same column fails the build, since those describe the
key it leaves out.

Without a key nothing keeps the target there, so a plan that loads one loads it
into a pointer: `RetentionHoldWithInstanceRow.Instance` is a `*processinstance.Row`,
nil when the row it names is gone. A reference with its key fails the plan on a
missing target instead, because there that can only mean the constraint was
dropped.

## 7. Declared reads

The reads whose *shape* must be known at build time are declared on the model:
`Plans`, `Projections`, `Aggregates` and `Joins`. [[API]] §6 and §7 cover all
four with examples.

A **union** is the exception, and the only declared read that is not a method:
it merges several tables and belongs to none, so it is a package-level
`storm.Union` var passed to `Build` with the models
([ADR-0008](adr/0008-union-has-no-driving-table.md)). See [[API]] §7.

Two things live only here.

### n children per parent

On the plan's query, not in the declaration:

```go
p, err := store.CommentWithReplies().
    ChildOrder(comment.CreatedAt.Desc(), comment.ID.Asc()).
    ChildTop(3).                    // three replies PER COMMENT, not three total
    All(ctx, ex)
```

`ChildTop` requires `ChildOrder`, and that ordering must be a strict total
order — two rows sharing a `created_at` would otherwise give a different answer
per run. `ChildLimit(n)` is the other one and means something different: a cap on
the total children fetched, not per parent.

This is the query every ORM gets wrong the same way. In GORM, Ent and Bun a
`Limit` inside an eager load applies to the whole loaded set, so "one post each"
across fifty users returns one post *total*. Here they are two methods with two
names.

It lowers to a `LATERAL` join by default, chosen by measurement rather than
argument: measured 2026-08-24, LATERAL beat the `row_number()` form at every
parent count and every n — 3.5x at one parent, 33x at a hundred — because the
window form reads every child of every matched parent and discards the ones past
n, so its cost tracks the total child count rather than the rows returned.
`DISTINCT ON` is deliberately absent: it only expresses n = 1, so it would be a
strategy that silently stopped applying when somebody changed `ChildTop(1)` to
`ChildTop(2)`.

### Walking a self-reference

A model whose foreign key points at its own table gets two generated
traversals, each a single `WITH RECURSIVE`:

```go
subtree, err := org.Descend(ctx, ex, [][16]byte{rootID}, 10)  // root + 9 levels
chain,   err := org.Ascend(ctx, ex, [][16]byte{leafID}, 10)   // leaf -> root
```

The roots are included, at depth 1, so `maxDepth` of 1 returns exactly the
roots. A depth bound is **required** — `ErrDepth` otherwise — because
`parent_id` being a foreign key does not stop A pointing at B pointing at A, and
unbounded recursion over a cycle does not return. The generated statement also
carries an explicit path array and refuses a row already on it, so a cycle in
the data cannot hang the connection.

Rows come back in **no guaranteed order**. A tree has no total order, inventing
one would be a lie, and every row carries its `parent_id` — so the caller
reassembles the shape it wanted.

## 8. What is not built

Listed because the previous version of this file documented all of it as though
it were:

- **A server-side cursor.** `Each` streams a result row by row in constant
  memory ([[API]] §4), but there is no `DECLARE CURSOR` and no fetch-in-pages
  across transactions.
- **Declaration-time `Latest`/`Earliest`/`Top` on a relation.** The per-parent
  limit is `ChildTop`/`ChildOrder` at the call site, as above.
- **Call-site `GroupBy(...).Select(...)`.** Not missing — refused. An unbounded
  set of result shapes can have neither a generated scanner nor a compiled
  statement, which is the whole thesis. Aggregations are declared; [[API]] §7.
- **`Between` and jsonb `Path`.** The predicate vocabulary is generated per
  column type and is listed in [[API]] §3; `Gte` with `Lte` is `Between`.
- **`FOR KEY SHARE`.** `ForNoKeyUpdate` and the other row locks are built — see
  [[API]] §8. The weakest lock exists for a foreign-key check, which the server
  already takes on its own.
- **Package-level `user.Get(ctx, db, id)` one-liners.** It is
  `user.New().IDEq(id).One(ctx, ex)`, plus a generated shorthand per column.
- **MySQL tooling beyond generation.** MySQL 8.4 and MariaDB 11.4 *are* runtime
  targets now (`storm generate -dialect mysql`, `runtime/mydrv`; ADR-0007 is
  history). What is not built for them is `storm import`, `diff`, `verify` and
  `explain`. `storm.SQL` declarations are validated against a MySQL or
  MariaDB server at generate time, with `-dsn mysql://user:pass@host/db`;
  on SQLite against the linked driver, and on Oracle against a server with
  `-dsn oracle://user:pass@host:1521/service`.
  See [[DIALECTS]].
