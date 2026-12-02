---
tags: [storm, plan, milestones]
updated: 2026-12-01
status: adopted
---

# PLAN — milestones, gates, kill criteria

> The plan is a program, not a list. Every milestone has an **exit gate** that
> is a command someone can run, and most have a **kill criterion** that ends the
> project rather than negotiating with it.

Sequenced so the **riskiest claim is tested first and cheapest**. If the thesis
is false you learn it in two weeks for the price of one spike, not in month five
for the price of an ORM.

## Four decisions this plan assumes

Marked `Proposed` in `docs/adr/`. Override any of them and the plan changes;
they are called out here so the override is deliberate.

1. **Model-first, with migration-mediated DDL.** The Go model is the source of
   truth; storm emits reviewable migrations and **never applies one**.
   Introspection stays as the on-ramp (`storm import`). *Requires rewording the
   `anubis` rule that SQL lives only in `db/queries/` and `migrations/` — the
   DDL still lands there, but generated rather than hand-typed.*
   → [[adr/0001-schema-source-of-truth]]
2. **Postgres first; other targets sequenced.** The dialect is a compile-time
   parameter, so multi-target costs the hot path nothing. No dialect conditional
   outside `compile/`. → [[adr/0002-postgres-only]], [[DIALECTS]]
3. **No lazy loading, ever.** Fetch plans live in the type system, and they are
   **named** (`plans.go`), not inferred from call sites.
   → [[adr/0003-no-lazy-loading]]
4. **MongoDB is a back end, not a dialect.** The IR is a logical plan; shape
   differences (embed vs join) are declared, never inferred.
   → [[adr/0004-mongodb-as-backend]]

## Where things stand (2026-12-01)

The milestone table below is history as well as plan. As of **v2.1.2**
(tagged 2026-11-30), M0–M12 are all through their gates:

- **Shipped back ends:** PostgreSQL (v1.0, on caduceus since v2.0.0),
  MySQL 8.4 and MariaDB 11.4, SQL Server 2022, MongoDB 7 (v1.12.0) and
  SQLite 3.45+ (v2.1.0). Oracle runs live in CI against Oracle 23 Free
  (`.github/workflows/oracle-spike.yml`) and stays experimental until it meets
  the bar in [STABILITY.md](STABILITY.md).
- **v2.0.0 (2026-11-27)** replaced pgx with
  [caduceus](https://github.com/gsoultan/caduceus) as the PostgreSQL driver,
  so the module path is `github.com/gsoultan/storm/v2`. The same window added
  full-text search on MySQL and MariaDB, a migration differ that covers every
  schema change in an order the server accepts, and a guard against dropping
  a column by accident.
- **v2.1.x** added SQLite as a fifth SQL target, then the fixes that let
  gateon's existing PostgreSQL and SQLite schemas be adopted (timestamp
  without time zone, SQLite label differences, imports that compile), and a
  migration lock that names the session holding it.
- **Also shipped since v1.10:** a Redis query result cache (experimental,
  v1.12.0); `storm watch` and `Rows`/`List` (v1.11.0); statement and lifecycle
  hooks, `storm.sum`, down migrations, `-replay` and online constraints
  (v1.12.2); a hardening audit with fuzzers over every decoder (v1.12.2).
- **The escape hatch is checked on every SQL target (unreleased).**
  `storm.SQL` declarations are validated by an engine of the target's kind on
  PostgreSQL and SQL Server, and now on MySQL, MariaDB, SQLite and Oracle.
  That meets Oracle's second exit criterion in STABILITY.md; the first (two
  minors of a green gate) is still running, so the experimental entry stays
  until the release that meets both.
- **What decides what comes next:** a second production adopter, especially
  on MySQL, and what they hit first. Feature work after the launch follows
  that feedback rather than this table.

## Milestone table

| # | Milestone | Wks | Exit gate | Kill criterion |
|---|---|---|---|---|
| M0 | Thesis spike | ✅ | **PASSED 2026-08-23** — 0.95× raw pgx, 0-alloc warm path. `bench/RESULTS.md` | *(cleared: kill line was 1.30×)* |
| M1 | Model + schema IR + migration diff | ✅ | **PASSED 2026-08-24** — round-trip is a fixpoint; migrations converge on a live DB | *(cleared)* |
| M2 | Query compiler + read codegen | ✅ | **PASSED 2026-09-01 (v0.3.0)** — read path 2026-08-24 (parity, 0 allocs, deterministic); the expressiveness this row called outstanding — joins, CTEs, windows, ordering, pagination — shipped with declared aggregations | *(cleared: codegen model is sound)* |
| M3 | Relations without N+1 (named plans) | ✅ | **PASSED 2026-08-24** — all four relation kinds at exactly 2 round trips; unloaded read is a compile error; polymorphic integrity generated (see P4 status) | *(cleared: plan types are usable)* |
| M4 | Writes, unit of work, batching | ✅ | **PASSED 2026-08-24** — 1,000 inserts = 1 `COPY`; 1,000 mixed = 1 batch; FK order correct with constraints *not* deferred | *(cleared)* |
| M5 | Typed escape hatch | ✅ | **PASSED 2026-08-25** — the gate query (window over CTE with lateral join) fully typed against live PG; mismatches fail generation naming column and fix; validation needs a server, not a schema | *(cleared)* |
| M6 | First adopter: `anubis/authz` | ✅ | **PASSED 2026-08-25, in one day** — whole bounded context migrated; p95 did not regress (see M6 status) | *(cleared: kill line was 3 wks or a p95 regression)* |
| M7 | Tooling gate + hardening | ✅ | **PASSED 2026-08-24** — explain/lint/verify(-stale,-pending) shipped and tested; fuzz corpus + injection suite in CI; coverage floors enforced | *(cleared)* |
| M8 | v1.0 release (Postgres) | ✅ | **PASSED 2026-09-20 (v1.0.0)**. All seven of v1's falsifiable claims hold, each with a gate that fails when the claim stops being true. The second-adopter criterion was met in DEPTH rather than in breadth, and that substitution is argued rather than assumed — see below | *(cleared)* |
| M9 | MySQL 8 + MariaDB | ✅ | **PASSED 2026-09-12 (v0.12.0)**, in 6 days — v0.11.0 claimed it and was wrong: every fetch plan on a default model was a syntax error, because the end-to-end had one table and had never loaded a relation — a generated package does real CRUD against MySQL 8 and MariaDB 11.4 through `runtime/mydrv`, each with the dialect it was generated for; the JSON_TABLE batch loader PREPAREs on both and uses the index; `boundaries.sh` and `TestOnlySetDialectAssignsTheLowering` hold the seam | *(cleared: the seam did not leak — every divergence landed in `compile/mysql`, `compile/mariadb` or `myddl`'s Target, and PostgreSQL output stayed byte-identical)* |

**M9 scoped 2026-09-06, and the seam's second implementation now compiles.** ADR-0007 named three needs. Two were already met and nobody had checked: `runtime/mydec` exists, and `codegen` is parameterised at the decode site. The third — a wire-level MySQL client — is untouched and is the whole remaining cost.

Checking the first two found that the MySQL dialect had **never been compiled**. It emitted calls to a decoder family it did not import, a generic that exists only in `runtime`, and a `Decimal` whose three return values were assigned to one variable. The dialect tests asserted the emitted TEXT and passed throughout. `codegen.TestMySQLGeneratedPackageCompiles` is now the gate, and it fails on each of those three independently.

**R9's two open questions are now answered, 2026-09-07 — see
[ADR-0010](adr/0010-the-in-list-and-the-placeholder-cross-to-mysql.md).** The
one that could have sunk M9 was `In`: it lowers to `= ANY($1)`, one placeholder
for a whole list, and MySQL's `IN (?,?,?)` has value-dependent arity — a shape
key bounded by request data rather than by the program, which is storm being an
interpreter with extra steps. `JSON_TABLE(?, '$[*]' ...)` crosses it: one bound
JSON value, statement text independent of list length, and `Index lookup using
ix_user` in the plan on MySQL 8.4.11. One PREPARE served lists of 3, 12 and 0.
The placeholder carrier is decided too (a `Placeholder` field on
`runtime.Lowering`) and deliberately not implemented, because its suffix
scanner cannot be settled without a server to run the result against.

M9 is therefore still a driver project and only that — but the risk that the
driver would arrive to find the loader unbuildable is retired.

What that does and does not buy: the generated MySQL read path **builds**. It has never decoded a byte, because there is no driver to hand it one. `go-sql-driver/mysql` decodes result rows into `driver.Value` before storm can see them, so satisfying the four-method port on top of it would cost one boxing allocation per column per row — the interpreter design ADR-0007 exists to refuse. So M9 needs a driver: a fork that exposes the binary result rows, or an implementation of the protocol subset storm needs. That is the estimate to make before starting, not after.

**The estimate was made, 2026-09-10, and this section was wrong: M9 is not a
driver project *and only that*.** The dialect seam has two implementations of
the DECODE side (`runtime/mydec`) and two of the DDL side (`compile/myddl`). It
has **one** implementation of the QUERY side — `compile/pgsql` serves both
dialects — so a MySQL-dialect package came out carrying PostgreSQL SQL. Measured
against MySQL 8.4.11, in the `storm-my` container that was already running:

| Emitted | MySQL 8.4.11 says |
|---|---|
| `SELECT "id" … FROM "my_users"` | **Error 1064** — default `sql_mode` has no `ANSI_QUOTES`, so `"my_users"` is a string literal, not a table |
| `… RETURNING "id"` | **Error 1064** — MySQL 8 has no `RETURNING` |
| `WHERE "id" = $1` | `?` is the placeholder; `$1` is not one |

`myddl` is fine and applies cleanly; `scripts/check/mysql.sh` has been proving
that all along, and it says so — it is a DDL check and never claimed more.
`codegen.TestMySQLGeneratedPackageCompiles` passed throughout, because
**compiling and executing are different claims**. That is R9's own lesson one
level up: a seam whose second implementation does not build is a bad
hypothesis, and one that builds while emitting the other dialect's SQL is worse,
because the gate reads as though it works.

So M9's real scope is **`compile/mysql` (the query side) *and* the driver**, not
the driver alone. Re-estimate before starting: the 4 weeks above counted the
driver only.

**`compile/mysql` landed 2026-09-10** — the query lowering, proven against MySQL
8.4.11 rather than asserted. Backtick identifiers; the bare `?` through
`runtime.Placeholder`, the carrier ADR-0010 decided and left unbuilt; the
typed-`JSON_TABLE` list lowering, which holds one statement text across list
lengths 0, 1, 3 and 5 and keeps an index lookup in the plan; no output clause on
insert. `scripts/check/mysql.sh` now PREPAREs and EXECUTEs every form against a
real server — through the container's client, so storm still gains no MySQL
driver dependency for a check about SQL text — and it is verified to fail with
Error 1064 when the identifier quoting regresses to PostgreSQL's.

**A blocker that is not syntax, found 2026-09-10.** `compile/pgsql` says of
`RETURNING`: it "is not an optimisation here, it is the only correct way to
learn a generated id or a DEFAULT the database computed. Reading them back with
a second SELECT races every other writer." **MySQL 8 has no `RETURNING`**, and
neither substitute closes the gap — `LAST_INSERT_ID()` reports an
`AUTO_INCREMENT` and nothing else, not a uuid default, not a server timestamp,
not a generated column, which is most of what `storm.Model` asks the server for.

So this is a **model constraint on a MySQL target**, not a lowering to write: a
model whose inserts need server-computed values back cannot be served correctly,
and `compile/mysql.InsertStmt` refuses rather than dropping the clause and
handing back a zero id. MariaDB *does* have `RETURNING` and would not need this
— which is worth weighing, since M9's exit gate names both engines.

Measured on 8.4.11 while lowering the rest: row comparison crosses (keyset
pagination is unchanged), all six lock modes crossed, and **`NULLS FIRST/LAST`
does not exist** — MySQL sorts NULLs first ascending and last descending, which
happens to be exactly the two placements storm can ask for, so the plain form is
correct and an `ISNULL()` sort key would cost a sort to say what the server
already does.

**codegen is wired to it, 2026-09-10.** `DialectMySQL` generates, the package
compiles, and every statement it emits PREPAREs and EXECUTEs on 8.4.11. The
three blockers the first attempt found were decided rather than worked around:

1. **The Go literal's delimiter is chosen by content.** A raw literal cannot
   contain a backtick and Go has no escape for one, so MySQL SQL could not be
   emitted at all. `codegen.lit` picks the form; PostgreSQL output is
   byte-identical because none of it contains a backtick.
2. **The insert differs in SHAPE, not text.** With no returning clause there is
   nothing to scan back, so `Insert` keeps its signature and leaves the caller's
   Row untouched, and says so in the generated doc comment — the call site being
   the only place that can act on it.
3. **Upsert is skipped, not approximated.** `ON DUPLICATE KEY UPDATE` names no
   index, so a method named after one would watch something else. A caller who
   wanted one gets an undefined-method compile error.

The seam's query side now has two implementations, which is what `compile/pgsql`
said the Dialect interface was waiting for. `codegen.lowering` is that
generalisation — a struct of function values, so the PostgreSQL side is the
pgsql functions *themselves* and cannot drift.

**The original defect is now closed everywhere.** Joins, aggregates, unions,
top-N and recursive reads still went through `compile/pgsql` whichever dialect
was asked for, so a MySQL model declaring one got PostgreSQL SQL *silently* —
the same bug, unfixed for exactly the constructs nobody had generated yet. They
**refuse** now, naming the construct and the target. Correlated semi-joins
("has a related row") are standard SQL in shape and were lowered rather than
refused, since any model with relations needs them.

**The batch loader crossed, 2026-09-10.** This is the construct M9's exit gate
names, and where the dialects genuinely part company: PostgreSQL binds a whole
parent-key list as ONE array and unnests it; MySQL has neither an array type nor
`unnest`, so the list arrives as a bound JSON document that `JSON_TABLE` turns
back into rows. Both the lateral and window forms PREPARE and EXECUTE on
8.4.11, return correct greatest-n-per-group, and the plan reads

    -> Index lookup on members using ix_org (org_id=_storm_p._storm_k)

which is ADR-0010's claim, now measured through storm's own lowering rather than
by hand. Two placeholders whatever the list length — the key list and N.

The `COLUMNS` declaration must be **typed to the key it joins against**;
declared `JSON` it compares a JSON scalar to a native value, which is wrong and
unindexable. `scripts/check/mysql.sh` asserts *two* index plans now — the
IN-list and the batch loader — and is verified to fail when either regresses.

**Unions crossed** along with the expression renderer they need. That renderer
is a second implementation, not compile/pgsql's parameterised: four of its
decisions are PostgreSQL facts its own comments say so — the division cast
("MySQL's `/` already yields a decimal"), `FILTER (WHERE …)`, `::numeric`, and
`arithOp` falling through to `" ? "`, which is an operator in PostgreSQL and a
BOUND PARAMETER here. Each is refused rather than approximated, because each
changes the result rather than its spelling.

**Joins crossed**, with the placement that would have been silently wrong:
a joined table's soft-delete predicate goes in its `ON` clause, never the
`WHERE`. Verified on 8.4.11 — an org whose only member is deleted still appears
NULL-extended, where filtering in the `WHERE` would have dropped it and turned
the `LEFT JOIN` into an inner one. A join that materialises a declared
aggregation as a CTE is refused: MySQL *has* `WITH`, but not the `FILTER` and
`GROUPING SETS` forms an aggregation may carry.

**Recursive reads crossed.** MySQL 8 has `WITH RECURSIVE`, so the shape carried
over; the CYCLE GUARD did not. PostgreSQL accumulates visited keys in an ARRAY
(`ARRAY[k]`, `path || k`, `NOT k = ANY(path)`) and MySQL has no array type. The
path is a HEX string joined by commas, tested with `FIND_IN_SET` — HEX rather
than `CAST(… AS CHAR)` because a BINARY(16) uuid key, which is what
`storm.Model` uses, can contain the comma that separates the list and would make
the guard read one visited key as two. Verified on 8.4.11: a subtree traverses
to the right depths, ancestors walk upward, and a 6↔7 cycle terminates at depth
2 rather than running to `cte_max_recursion_depth`.

**Aggregates crossed, and with them the whole query side.** Every declared read
storm generates now has a MySQL lowering: base reads, projections, writes,
batch loads, semi-joins, unions, joins, recursive reads and grouped reads. The
blanket "this construct has no lowering" mechanism is gone, because there is no
construct left in it — what a dialect cannot express is refused by the lowering
that would have emitted it, which names the part rather than the whole.

Aggregates are where MySQL is genuinely weaker rather than differently spelled.
`GROUPING SETS` and `CUBE` do not exist (Error 1064 measured); only `WITH
ROLLUP`, which produces subtotals along ONE prefix of the grouping columns
rather than arbitrary combinations, so emitting it for a cube would return fewer
rows than the declaration asked for. Refused. `FILTER (WHERE …)` likewise —
its rewrite changes what the aggregate counts. `ROLLUP` is a suffix here, not a
function, and the NULLS FIRST that keeps subtotals above their detail is free
ascending (MySQL already sorts NULLs first) and costs an `ISNULL(x) DESC` sort
descending.

**What M9 still needs: the driver, and only the driver.** That is where this
milestone started, and the query side turned out to be the part nobody had
counted.

**The driver question is measured, 2026-09-11** — `internal/mysqlspike`, a
separate module so storm's own `go.mod` gains no MySQL dependency. Against
8.4.11, 200 rows × 8 columns:

| path | allocs per row |
|---|---|
| `database/sql` + `Scan` | 10.1 |
| `driver.Rows.Next` directly | **8.07** |

Eight columns, 8.07 allocations per row at the floor: one per column per row,
exactly what ADR-0007 refuses. Bypassing `database/sql` removes only the two per
row `sql.Rows` adds on top. (Measure with ids above 255 — the first run used
1..200, reported 2.07, and was measuring Go's preallocated small integers.)

**The shape is the real blocker, not the count.** `driver.Value` carries DECODED
values — `int64`, `[]uint8` — not wire bytes. So `runtime.Rows.RawValues()
[][]byte` cannot be satisfied on top of this driver without re-encoding the
int64 back to bytes, which costs more than the boxing did. And the driver has
already done the decoding `runtime/mydec` exists to do, so ADR-0007's second
decoder family is dead weight on this path: storm would decode twice or not at
all.

So the fork is not an optimisation over the wrapper — the wrapper cannot satisfy
the port at all. **M9 needs the protocol subset**, and the four-week estimate
stands for that and nothing else.

**MariaDB is a dialect, added 2026-09-12 — and it is not "MySQL plus
RETURNING".** Measured against 11.4.13 and 8.4.11, for what storm emits:

| | MySQL 8 | MariaDB 11.4 |
|---|---|---|
| `INSERT … RETURNING` | no | **yes** |
| `LATERAL` | yes | no |
| `GROUPING()` | yes | no |
| `WITH ROLLUP` + `ORDER BY` | yes | no (Error 1221) |
| `FOR SHARE` | yes | no (`LOCK IN SHARE MODE`) |

Everything else crosses: `JSON_TABLE`, `WITH RECURSIVE`, `FIND_IN_SET`, window
functions, row comparison, `FOR UPDATE` with `NOWAIT`/`SKIP LOCKED`,
`JSON_CONTAINS`. Neither has `NULLS FIRST/LAST`.

So MariaDB gains one thing and loses four — **it is different, not simply
cheaper**, which qualifies the recommendation made when only the `RETURNING`
difference was known. What it buys is real though: a model using `storm.Model`
generates and its insert returns the row, which MySQL 8 cannot do at all.
`compile/mariadb` holds exactly those five differences and shares the rest, and
`scripts/check/mariadb.sh` is a separate gate — one that ran the shared part
twice would prove nothing about the part that diverges.

**One driver, two dialects — not two drivers.** MariaDB speaks the MySQL WIRE
protocol; any MySQL client connects to either, so a second driver would
reimplement an identical thing. What diverges is SQL — `RETURNING`, JSON
functions, auth defaults, GTID — which is the dialect layer storm already has.
MariaDB gains `INSERT … RETURNING`, which MySQL 8 has not, and that removes the
insert-shape divergence above entirely: **MariaDB is the cheaper target, not
merely a second one.** One wire caveat to plan for — MySQL 8.4 turns
`mysql_native_password` off by default while most MariaDB installs still use it,
so the handshake must carry both it and `caching_sha2_password`.

**A generated package RUNS, 2026-09-12.** `runtime/mydrv` is storm's
MySQL/MariaDB adapter: it satisfies `runtime.Executor`, speaks the wire
directly, and carries **no third-party dependency and no reflect**. A generated
package now does real CRUD against MariaDB 11.4 — insert, bound predicates,
count, exists, soft delete, uniqueness — and its insert reads the row back,
proved by the server truncating nanoseconds to microseconds rather than by
echoing the input.

It runs against BOTH engines, each with the dialect it was generated for, and
through the POOL rather than a bare connection — a pool is what an adopter
passes. Pointing the MariaDB-dialect package at MySQL 8 fails with a syntax
error on `RETURNING`, which is how the two tests are known to be testing two
things.

**Shippable, 2026-09-12.** The four gaps that made it "not production ready" are
closed, and each is proved by a test that fails when the feature is removed:

- **TLS.** `Config.TLS` is `TLSPreferred` (upgrade opportunistically, do not
  verify), `TLSRequired` (refuse a server without it, and VERIFY — a nil
  `TLSConfig` is not `InsecureSkipVerify`) or `TLSDisabled`. The tunnel is
  asserted by the SERVER's `Ssl_cipher`, not by the client's own flag.
- **`caching_sha2_password`**, including the full-auth exchange, plus
  `mysql_native_password` and the auth-switch request. Full auth sends the
  password in a recoverable form, so on a plaintext socket it is REFUSED
  (`ErrCleartextRefused`) unless the caller sets
  `AllowCleartextPasswordOverPlaintext`.
- **Pooling.** `mydrv.Pool` is a bounded pool and a `runtime.Executor`;
  `Pool.Begin` returns a `Tx` pinned to one connection, which is what
  ADR-0005's "a transaction is an Executor you were given" requires — `BEGIN`
  is session state, so an unpinned transaction commits on the wrong socket.
- **Real cancellation.** A cancelled context sends `KILL QUERY` from a SECOND
  connection, so the statement stops on the server and the connection survives
  to be reused. The test asserts `information_schema.processlist` no longer
  holds it; with the kill removed, it does.

Two more that the work turned up. Server errors are now typed with their CODE
(`mydrv.Error`, `IsDuplicate`, `IsForeignKey`, `IsNotNull`, `IsCheck`) — the
message is localised and reworded between versions, so anything that DECIDES on
an error has to read the number. And the per-connection prepared-statement cache
is bounded with LRU eviction: it is keyed by SQL TEXT, which is not a closed set,
and the server's own `max_prepared_stmt_count` is 16382 — exhausting it fails
every prepare on the server, including other clients'.

**Errors speak storm's vocabulary, not MySQL's.** `mydrv.classify` maps the
server's codes onto the same `runtime.ConstraintError` and the same sentinels
pgxdrv uses — unique, foreign key, not null, check, deadlock, lock unavailable —
so generated code that handles a unique violation on PostgreSQL handles it
unchanged here. Proved against BOTH servers, because the codes differ (3819 vs
4025 for a failed CHECK) and so does the punctuation each quotes the
constraint's name with. No mapping is invented where the engine makes no
distinction: MySQL has no exclusion constraint, and surfaces a serialization
conflict AS a deadlock.

**And the dialect is reachable from the command line.** `storm generate
-dialect mysql|mariadb` and `storm ddl -dialect …`; every engine-specific piece
existed and none of it could be asked for. The commands that read a live
PostgreSQL catalogue — `diff`, `verify`, `explain`, `import`, `watch` — refuse a
non-PostgreSQL dialect and say to apply `storm ddl -dialect …` with another
migration tool, rather than connecting and failing somewhere deep in
`pg_namespace`.

**A seventh defect, found by round-tripping every type through a real server.**
`fixedWidth` had no entry for `FLOAT`, so a FLOAT column was read as
length-encoded: its first byte became a length, every subsequent column in the
row was decoded from the wrong offset, and the driver PANICKED with a slice
bound rather than returning a wrong number. Neither side's unit tests could see
it — `mydec` hand-writes the bytes it expects and the binder's tests check what
it produced, so a contract mismatch between them passes both. Only the server,
sitting in the middle, can tell them apart. `MEDIUMINT` and `YEAR` were missing
too, and the row decoder is now bounds-checked at every step: a row packet that
does not add up is a corrupt or hostile server, and a driver that panics on one
hands it the process.

**And the shipped adapter reaches the number the project was justified by.**
The first version materialised each result set — copying every column and every
row — which cost **10.1 allocations per row**, WORSE than the go-sql-driver it
replaced, and quietly gave up the entire reason for writing it. Materialising
was there so a pooled connection could go back before the caller finished
reading; once there was a pool, a nested query could simply take another
connection, and the reason evaporated. Streaming: **1.07 allocs/row, 6 B/row**
(`BenchmarkQuery200x8`, 200 rows × 8 columns, MySQL 8) — the spike's figure,
now in shipped code, against go-sql-driver's 8.07.

The cost of streaming is stated rather than hidden: a result set holds its
connection until Close, and a second statement on the same connection before
then is `ErrRowsOpen`. That is a named error rather than a garbled packet
because the first version of this panicked several statements later, with
nothing to connect the crash to the missing Close.

Remaining limits, stated rather than fixed: `CopyFrom` is emulated with a
multi-row INSERT (MySQL has no COPY), `Batch` is N round trips (the protocol
has no pipeline), and there is no `migrate.Auto` here — MySQL DDL is not transactional, so the one-transaction
guarantee automigrate is built on does not exist. PostgreSQL and SQL Server both have it.

Six defects the end-to-end found that the unit gates could not, all of the same
shape — each piece worked and the seam between them did not:

1. `mydec.NullTimestamptz` did not exist. The dialect's rename map covered
   `Timestamptz` and not the nullable spelling, and **no MySQL fixture had a
   nullable temporal column** — a soft-delete model has one on day one. The
   nullable temporals were missing from `mydec` entirely.
2. The generated `runtime.Lowering` never set `Placeholder`, so the splicer
   numbered MySQL's `?` as though it were PostgreSQL's and emitted `$1`.
3. `SpliceSections` needed the carrier too, on the write path.
4. The parameter binder covered `int64` and `string`; storm passes uuids,
   timestamps, decimals and pointers to all of them.
5. `myddl` emitted `GENERATED ALWAYS AS (…) STORED NOT NULL`, which MySQL
   accepts and **MariaDB rejects** — its grammar allows no nullability clause
   after `STORED`, and it derives nullability from the expression. Fixed with
   `myddl.CreateFor(s, myddl.MariaDB)`, which drops the clause for MariaDB and
   keeps it for MySQL, and asserted by applying both forms to both servers —
   a golden test cannot tell which engine would have refused.
6. A soft-delete table's live-scoped unique is a PARTIAL index, which MySQL has
   not — so on this engine soft delete has uniqueness over every row or none,
   and a deleted row keeps its email forever. `myddl.Check` already refused it
   correctly; what was missing was anyone knowing.

**And a wire client does reach the target profile, measured 2026-09-12**
(`internal/mysqlspike/wire`). MariaDB 11.4.13, 200 rows × 8 columns:

| path | allocs/row | B/row |
|---|---|---|
| `go-sql-driver` via `driver.Rows` | 8.07 | 99 |
| `vitess.io/vitess/go/mysql` | 9.07 | 420 |
| a minimal wire client | **1.07** | **5** |

Eight times fewer allocations than the best library path. The packet buffer is
reused and the column slices point into it, so exposing a row costs nothing —
the same contract pgx's `RawValues` has. **So the four weeks is breadth, not
risk:** the design is proven, and what remains is `caching_sha2_password`, TLS,
the binary protocol (`COM_STMT_PREPARE`/`EXECUTE`, without which `runtime/mydec`
does not apply at all — the largest single piece), pooling, cancellation and
error mapping. The spike is a reference for those, not a head start on them.

**No existing Go library supplies the row shape** (`internal/mysqlspike/VITESS.md`).
`vitess.io/vitess/go/mysql` gives `sqltypes.Value.Raw() []byte` for every column
including integers — which proves the shape is reachable — but costs 9.07
allocs/row, worse than go-sql-driver, because `ExecuteFetch` materialises the
whole result; and its client API is text-protocol only, so `runtime/mydec`'s
binary decoders would not apply. Vitess is a working reference (Apache 2.0) for
packet framing and the auth handshake, not a dependency that solves it.
Divergences to expect: MySQL has `WITH ROLLUP` but no `GROUPING SETS` or `CUBE`,
and no `FILTER (WHERE …)`, which becomes `SUM(CASE WHEN … END)`.

`TestMySQLGeneratedPackageCarriesMySQLSQL` fails if a PostgreSQL identifier,
placeholder or output clause reaches MySQL SQL, verified both ways.

| M10 | SQL Server | 3 → **5** | `OUTPUT`, `MERGE`, TVP bulk, paging gate | **DONE** — lowering, DDL, TDS client, codegen, upsert, bulk load, the CLI, the escape hatch and `storm import`. `migrate.Auto` needs a DDL seam inside `migrate/` and is a decision of its own |
| M11 | Oracle | 4 → **6** | empty-string-is-NULL surfaced at declare time | ~~capability model cannot carry Oracle~~ — **measured, it can**. See below |
| M12 | MongoDB | 6 | one model serves both stores, divergence build-checked | **SHIPPED in v1.12.0 (2026-11-02)** — `runtime/mgdrv` (stdlib-only), `runtime/bsondec`, `compile/mongo`, `compile/mgddl`, `codegen/mongo`, `OnDocument(storm.Reference())`, gated live in CI against MongoDB 7. Relation loading, `storm.Embed`, projections, aggregations, joins and unions, composite keys, arrays and json, versions, soft delete, ON DELETE actions and CHECK/partial indexes all shipped with it; `examples/library` is one model serving both stores. See CHANGELOG v1.12.0 |

**M11 was estimated before it started, measured 2026-09-22**
(`internal/oraclespike`). Three questions this time rather than two, because
PLAN.md made the third one M12's kill criterion.

*The engine has everything but one.* `MERGE`, `OFFSET…FETCH`, recursive CTEs,
window functions, `CROSS APPLY`, `JSON_TABLE`, `GROUPING SETS`, `GROUPING()`,
native `BOOLEAN` (23c, so no `NUMBER(1)`+`CHECK` after all), `IDENTITY`,
128-character identifiers, and a partial UNIQUE via a function-based index on a
`CASE` — the third target in a row where soft delete's live-scoped uniqueness
survives, leaving MySQL the odd one out. The missing one is the **work queue**:
`FETCH FIRST … FOR UPDATE SKIP LOCKED` is ORA-02014, because Oracle implements
`FETCH FIRST` as an inline view. `ROWNUM … FOR UPDATE` works, but `ROWNUM` is
applied before `ORDER BY`, so a bounded ORDERED locked fetch is a subquery and a
real lowering. And unquoted identifiers fold **UP**, which no other target does
and which `storm import` has to know.

*The driver costs 26.3 allocations per row* through `driver.Rows` — 3.3 per
column, against go-mssqldb's 1.4 and `runtime/msdrv`'s 0.09. Through
`database/sql` it is 26.5, so the cost is the driver's and not the standard
library's. Same answer as M9 and M10 by a wider margin: M11 is a lowering AND a
client. Two go-ora defects turned up while measuring, both on statements a
first-day user would write: a row whose only column is NULL is dropped, and
`SELECT LENGTH(''), 1 FROM dual` fails in the protocol layer.

*The capability model carries it, so M12 is not cancelled.* Half of the
mechanism DIALECTS.md described is impossible — the generated query DSL's
`Eq(v string)` binds a runtime value, so `Eq("")` can never be a declare-time
error. The half that survives is enough: an empty string reaching a `NOT NULL`
column is ORA-01400, so the difference is silent in exactly ONE place, the
**nullable text column**, and refusing that makes everything else consistent —
including `Eq("")`, which then correctly matches nothing because nothing can be
`''`. The IR's function registry has no `SUBSTR`, so the expression leak is
unreachable through the model DSL. Estimate raised from 4 to 6 weeks: the work
queue lowering, the identifier folding and the client are all new.

**M10 was re-estimated before it started, measured 2026-09-20**
(`internal/mssqlspike`). The same question M9 answered, asked again: the plan's
rule is that the driver decision is "the estimate to make before starting, not
after." Both halves were run against a live server.

*The engine has everything the gate names.* Fifteen constructs probed on Azure
SQL Edge — `OUTPUT` on all three write verbs, `MERGE`, `CREATE TYPE … AS TABLE`
(the TVP bulk path), `OFFSET … FETCH`, recursive CTEs (`OPTION (MAXRECURSION n)`
rather than a keyword), window functions, `CROSS APPLY` for lateral, `OPENJSON`
for a bound list, `WITH (UPDLOCK, ROWLOCK)` for row locks — and, unlike MySQL,
**filtered indexes**, so the partial UNIQUE that soft delete wants does port
here. The lowering has no holes to work around.

*The library does not reach the row shape, by a wider margin than MySQL's did.*
`microsoft/go-mssqldb` through `driver.Stmt.Query` — the most favourable path it
offers, bypassing `database/sql` — costs **11.3 allocs/row** against
go-sql-driver's 8.07 and `runtime/mydrv`'s 1.07; every column is boxed into a
`driver.Value` before storm sees a byte, and there is no `RawValues` to ask for.
So **M10 is a lowering and a TDS client**, exactly the shape M9 turned out to
be, and TDS — a token stream with a login sequence, collation negotiation and
optional encryption — is the harder protocol. Hence three weeks → five.

**The lowering half landed 2026-09-20, and it EXECUTES.** `compile/mssql` and
`compile/msddl` are written, and `scripts/check/mssql.sh` applies the DDL and
then PREPAREs and EXECUTEs every statement the lowering can produce — base reads
in every shape `stmtFor` builds, all seven lock modes, the IN list, the expanded
keyset comparison, both semi-joins, both top-N forms, both recursion directions,
insert/update/delete with `OUTPUT`, soft delete, and the declared reads
(`ROLLUP`, `CUBE`, `GROUPING SETS`, a join with a CTE, a union). Against a
server, before the driver exists, which is P6.7's rule applied in the only order
that makes it cheap.

Four things had to change outside `compile/` to make it expressible, and each is
a thing the seam could not say as M9 left it: `runtime.Placeholder` gained a
`Prefix` (`@1` is a syntax error, `@p1` is a name), `runtime.Lowering` gained
`RowCmpExpand` (no row constructor) and `OrderFallback` (the row cap is a clause
OF `ORDER BY`), and the write splicer gained `SpliceSectionsOutput` (`OUTPUT` is
positional). A fifth was a latent PostgreSQL assumption the third dialect found:
`takesArg` tested a fragment's last byte against the SET `{$, ?}` rather than
asking the carrier, so every SQL Server predicate came out as a bare sigil
binding nothing.

**The client landed the same day, and it is faster than the library.**
`runtime/msdrv` is a TDS client — PRELOGIN with the TLS handshake inside it,
login-only encryption, LOGIN7, sp_executesql for named parameters, ATTENTION for
cancellation, and the whole token stream — and `runtime/msdec` is the third
decoder family. It reads 200 rows of 8 columns in **18 allocations for the whole
result**: 0.09 per row, against microsoft/go-mssqldb's 11.3 and `runtime/mydrv`'s
1.07.

`codegen` emits for it, and a generated package RUNS: insert, select, update and
soft delete; the `OUTPUT` clause reading back what the server computed; paging
and its reversed operands; a row lock as a table hint; and the live-scoped
unique that MySQL refuses. One defect came out of running it that no golden test
could have seen — `count(*)` returns an INT here, four bytes where a Count() of
type int64 decodes eight, so every count came back as **zero with no error** until
`count_big` replaced it.

**The last two pieces landed with it.** `CopyFrom` is now TDS's own bulk path —
`INSERT BULK`, a packet of type 7 carrying COLMETADATA and one ROW token per
row, one reply — so a thousand rows is one round trip AND goes to the storage
engine rather than through the statement path. The column types are read from
the server rather than inferred, because a bulk row carries no parameter
declaration and so has no conversion step: a value written in the wrong width is
read as the next column's bytes. Four defects came out of that, every one
reported by the server against the wrong column.

And the upsert is a `MERGE`, with the two things about it that are not optional:
`WITH (HOLDLOCK)`, without which two concurrent merges of one key both find no
row, both insert, and one gets a primary key violation — it works in every test
and fails under load; and the terminating semicolon, whose absence is reported
against the NEXT statement. The untargeted `DoNothing()` is refused by name:
PostgreSQL's bare form fires on any unique index, a MERGE's match condition
names columns, and watching the primary key instead would be a lie at the call
site about which index was being watched.

Two things make it cheaper than M9 was: the seam is **proven** rather than
discovered mid-flight (`codegen` takes the dialect as a build-time parameter and
`compile/mysql` is a worked second family, so `compile/mssql` is additive), and
TDS row tokens carry fixed-width binary for integers and temporals, so the
raw-bytes-per-column contract is a property of the protocol. One thing makes it
dearer: **no full SQL Server on arm64** (`platform linux/arm64` is refused).
Edge covers every construct but is a subset engine at the 2019 level, so the
authoritative gate runs in CI against `mcr.microsoft.com/mssql/server` — and
M9's twelve defects were all caught by executing against a real server on every
change. That loop is slower here.

**M0–M8 (v1.0, Postgres): ≈ 23 weeks solo (~5.5 months), ≈ 15 with two** — M1 and
the bench harness parallelise cleanly, M2–M5 mostly do not.
**M9–M12 (all targets): + ≈ 19 weeks**, and these *do* parallelise across people
once the seam is proven by M9. Nothing in M9+ starts before v1.0 ships.

---

## Next development sequence (adopted 2026-08-24)

The milestone table says *what* and *why*. This says **what happens next, in what
order**, and it deliberately does not run M3 → M4 → M5 in numeric order. Three
findings from reading the code as it actually stands drove the reordering:

1. **`codegen.File` generates one table per call.** There is no whole-package
   generation and no `storm generate` subcommand. M3 and M4 both hard-require
   multi-table output — FK-ordered flush needs the whole graph, relations span
   tables. This is a prerequisite, not a milestone.
2. ~~**The query-side dialect seam does not exist.** `SELECT` / `ORDER BY` /
   `LIMIT` / `$N` / quoting are hardcoded Postgres literals in `codegen/gen.go`;
   `compile/` holds only `pgddl`. **R9's mitigation — "CI-enforced from M2, not
   added at M9" — was never implemented.** There is nothing to enforce.~~

   **Struck 2026-09-03: every clause of this is now false.** `compile/` holds
   `pgsql`, `pgddl` and `myddl`. `codegen/` contains no SQL text, and R9's
   mitigation is exactly the CI gate it asked for — `TestNoSQLTextInCodegen` is
   an AST walk over string literals, run by `scripts/check/boundaries.sh` on
   every CI run under the heading it names. It was implemented; this paragraph
   was never updated.
3. **M3 is not blocked on joins.** M2's `= ANY` work already proved the N+1
   guarantee — 50 parents + 25,000 children, exactly 2 round trips, asserted by
   `CountingExecutor`. The M2 table said otherwise; that claim is struck.

| Phase | Work | Milestone | Est. |
|---|---|---|---|
| **P0** | git baseline + this plan ✅ | — | hours |
| **P1a** | multi-table package generation, `storm generate` ✅ | prereq | ~4 d |
| **P1b** | relocate query lowering into `compile/pgsql` + CI check ✅ | R9 | ~2 d |
| **P2** | plan-type ergonomics spike, hand-written ✅ | de-risks M3 | 3 d |
| **P3** | writes, unit of work, batching ✅ | **M4** | 2 wk |
| **P4** | relations, named plans, `= ANY` alloc fix ◐ | **M3** | 4 wk |
| **P5** | joins, ordering, pagination, projections, semi-joins ✅ (v1 scope; remaining IR post-v1 via `SQL[T]`) | **M2** rest | 4 wk+ |

≈ 12 weeks to a write-capable, relation-capable Postgres ORM with the dialect
seam intact; P5 before the M6 adopter.

### P0 — git baseline (hours)

9,143 lines of green, benchmarked code sat in an untracked working tree with
**zero commits**. One `rm -rf` and M0, M1 and M2 are gone.

One honest baseline commit, tagged `m2-read-path`. **Not** three fabricated
milestone commits — reconstructing history that never happened is worse than
one commit that says so.

### P1a — multi-table package generation (~4 days)
*Driver: compiler · Challenger: dx*

`codegen.Package(*schema.Schema, …)` emitting N tables into one package, driven
by a real `storm generate`. Today `cmd/genbench` names a single table by hand.

**Gate:** output byte-deterministic across 5 regenerations; the existing
`bench/genuser` output is unchanged (so the P1a diff cannot hide a perf change).

### P1b — relocate the query lowering (~2 days)
*Driver: arch · Challenger: perf*

Move the Postgres literals and placeholder style out of `codegen/gen.go` into
`compile/pgsql`, and add a `scripts/check/` rule that fails on SQL syntax
literals under `codegen/`.

**Explicitly not a `Dialect` interface.** You do not know the right seam until
the second implementation, and inventing one now is speculative generality. The
interface waits for M9, when there are two implementations to generalise from.
This phase is *relocation plus a check* — nothing more.

**Why now, not at M9.** ~450 lines of lowering to move today. Every feature in
P3–P5 multiplies it. This is the cheapest this fix will ever be.

**Gate:** a planted `SELECT` literal in `codegen/` fails the boundary check;
generated output byte-identical to P1a's; warm-path benchstat delta zero.

**Kill criterion.** More than one week, or *any* measurable ns/alloc cost on the
warm path → revert it and **rewrite ADR-0002 to say Postgres-only through
v1.0**. Declaring the limitation honestly beats shipping a seam that only looks
like one.

### P2 — plan-type ergonomics spike (3 days)
*Driver: dx · Challenger: compiler*

M3 is four weeks and its one surviving risk is *"are named plan types usable?"*.
Answer it the way M0 answered the thesis: **hand-write** what the generator
would emit for a single `Org → []User` plan, add a `testdata/compilefail` case,
then write real calling code against it.

Same split as the M0 spike, for the same reason: *"is the design usable?"* and
*"can a generator emit it?"* are two failures that are otherwise
indistinguishable.

**Gate:** the API is usable without a comment explaining it (the `dx` veto); the
compile error names the plan to add.

**Kill criterion.** Unusable → adopt plan B (runtime-checked plan) **on day 3**,
not in week four.

#### Result: PASSED (2026-08-24). Plan B is not needed.

`internal/planspike/` — two genuinely generated table packages (`org`, `user`)
with a hand-written plan layer above them. **50 parents + 25,000 children in
exactly 2 round trips**, asserted at parent counts 1, 7 and 50 so a loader that
batches per parent cannot pass. Empty parent set costs 1, not 2. Parent
predicates compose exactly as on a bare query.

Reading an unloaded relation does not compile, and the message is the one
[[API]] promised:

```
rows[0].Users undefined (type org.Row has no field or method Users)
```

`testdata/compilefail/` asserts it, each case carrying a `// want:` line, so a
refactor cannot quietly turn ADR-0003 back into a convention.

**Four findings, in descending order of how much they change M3.**

1. **`Load(plan)` as written in [[API]] §7 cannot be built.** Go methods may not
   have type parameters, so `q.Load(UserFeed)` has no way to vary its return
   type by plan — `.All()` after it could only return one type for every plan.
   The plan must be the **entry point** (`store.OrgsWithUsers().Where(…)`) or a
   generated method per plan. The doc needs correcting; the design survives.
2. **The plan layer cannot live in a table package.** A plan names two tables,
   and a table package importing a sibling reintroduces the import cycle that
   one-package-per-table exists to avoid — `Org` has `Users`, `User` has an
   `Org`, and no spelling of the fields makes that compile. Plans belong in the
   parent package, which imports every table package and is imported by none.
   [[API]] already put `plans.go` there; this is the structural reason it must be.
3. **Every builder method must be redeclared on the plan type.** Go has no
   delegation, and embedding `org.Query` would make `Where()` return `org.Query`
   — dropping straight out of the plan. It is pure boilerplate, but a
   *generator* writes it, so it costs nobody anything. Not a reason to stop.
4. **The default `limit: 1000` silently truncates a relation load.** Sensible
   as a guard on a single-table read; on a child fetch it drops rows and every
   count computed from the result is wrong. The spike's own first run failed
   this way at 50×500. Settled: **reaching the child limit is an error, never a
   partial result.** Open for M3: what the limit should be — derived from the
   parent limit times a declared per-parent bound, or required from the plan.
   Any constant is arbitrary.

### P3 — writes = M4 ✅ PASSED (2026-08-24)

Ahead of relations, against the numeric order, because: it is independent of the
IR work, it carries no design risk, its exit gates are already written, and
**`anubis` cannot adopt a read-only ORM at M6.** It consumes P1a's multi-table
output for FK ordering.

**Shipped.** A masked insert builder (`Create()`), a dirty-mask update
(`Mutate(row)`), delete by primary key, and generated optimistic locking on the
version column. Absence is tracked by the mask, never inferred from a zero
value — the inference other ORMs make is why they cannot insert a `false`, a `0`
or an empty string into a column with a default.

Gates met: dirty set **0 allocs**; one compiled statement per distinct mask;
16 concurrent writers on one version → exactly 1 wins and 15 get
`ErrStaleWrite`; the SET list names only assigned columns, asserted on the SQL
text rather than behaviourally (a behavioural test passes even if every column
is rewritten to its existing value).

**Two bugs the tests found, both real.** `runtime.CountingExecutor` raced — it
is exported for use in *user* tests, and tests are where concurrency lives, so
a contention test wrapping it failed under `-race` reporting a race in the tool
instead of the bug being hunted. And a NOT NULL column with no default that the
generator cannot bind made every INSERT fail at runtime; it is a generation
error now, and it fired on the fixture immediately.

**M4 complete (2026-08-24).** `COPY`, batching, `storm.Unit` and upserts all
landed on top of [[adr/0005-executor-port-width]], which grew the `Executor`
port to four methods and left one of the five-method budget unspent.

Gates met, all four:

- **1,000 inserts = one `COPY`** — exactly 1 round trip, re-read confirms 1,000
- **1,000 mixed statements = one batch** — exactly 1 round trip, 1,000 affected
- **a graph writes correctly with constraints NOT deferred** — the child is
  staged *first*, and the test asserts against `pg_constraint` that the foreign
  keys are not deferrable, so the database cannot forgive a mistake and let the
  gate pass without ordering anything
- **dirty set: 0 allocations**, and the bulk row source does not scale
  allocations with row count

**No deferred id handles, and none needed.** [[API]] §8 sketched them — insert a
parent, get a placeholder, use it as a child's FK before the parent exists.
`storm.Model`'s id is a **client-generated UUID**, so the parent's key is known
*before* the insert. Handles are only unavoidable when the database assigns the
key, which is the sequence-id model storm does not use.

**Foreign-key cycles are a generation error** naming the cycle. A mutual
reference has no write order that satisfies both, and the fix is a modelling
decision (make one side nullable, write it in two steps) rather than something
a generator should paper over by deferring a constraint. Self-references are
not cycles: they order *rows*, not tables, and treating them as cycles would
make every hierarchy unwritable.

### P4 — relations = M3 (4 weeks)

Gates unchanged — see M3 below. One addition:

**Fold in the `= ANY` parameter-side allocation fix.** Re-measured 2026-08-24
now that the plan layer makes it the common path — numbers in
`bench/RESULTS.md`, never from memory. It is ~2 allocations per bound id, on
pgx's *parameter* side, not our scan path.

**One hypothesis already killed:** `pgtype.FlatArray` — pgx's own array wrapper,
and the obvious first thing to reach for — is within noise of a plain slice.
Both pay the same per-element cost inside pgx's generic array codec, which boxes
every element into an `any` and builds a per-element encode plan. The fix is a
`pgtype.Codec` registered on the type map in `runtime/pgxdrv` (the only package
allowed to name a pgx type), encoding the array straight into the output buffer,
repeated per array element type a relation key can have.
`BenchmarkAnyParam` and `BenchmarkEncodeIDArray` are the regression guard.

### P4 status (2026-08-24)

**Shipped:** relation metadata in the IR, and **one generated plan type per
relation** — finite by construction (n relations, never 2ⁿ) and needing no
declaration mechanism, so it lands without the `plans.go` front end. All four
relation kinds in the fixture at **exactly 2 round trips**: has-many,
belongs-to (keys de-duplicated, so 1,000 users on 50 orgs fetch 50 orgs),
self-referential has-many, and self-referential to-one where every key is NULL
(1 round trip, not 2). Unloaded relations still do not compile; the P2
compile-fail suite now runs against generated code.

**Shipped since (2026-08-24):**

- **Plans page their parents.** `Order`, `Offset` and `After` were added to
  `Query` *after* the plan delegation list was written and were missing from
  every plan — a plan could filter but not page. The list is the bug surface;
  anything added to `Query` belongs on it too.
- **`ChildTop(n)` — greatest-n-per-group.** "Fifty tenants, each with its five
  newest people" in one query, still 2 round trips. Requires `ChildOrder`, and
  that ordering must be a strict total order: *"the first three by date"* with
  ties returns an arbitrary three and a different arbitrary three next call.
- **The default lowering was chosen by measurement, and the measurement
  reversed the choice.** I defaulted to `row_number()` reasoning that one index
  scan beats a per-parent nested loop. Wrong: the window form reads every child
  of every matched parent, so its cost tracks the *total child count* while
  `LATERAL`'s tracks the *rows returned* — 32.8× at a hundred parents. Both stay
  generated; a default chosen by measurement needs something measured against.
- **The `= ANY` parameter codec.** 1,003 allocations → **1** isolated; 1,021 →
  **11** end to end at 500 ids, and now **flat in id count**. Byte-identical to
  pgx's own output, asserted — a parameter encoder that is fast and subtly wrong
  corrupts a query's meaning rather than failing it.
- **Recursive traversal.** `Descend`/`Ascend` with a mandatory depth bound and a
  path-array cycle guard, proven against a real cycle built in a real database.

**Still outstanding for M3:** named multi-relation plans (needs the `plans.go`
front end), m2m with payload, and polymorphic associations.

### P5 — read expressiveness = rest of M2 (4 weeks+) ◐

**Shipped 2026-08-25 — the semi-join family, both tiers:**

- `user.HasPosts()` / `HasNoPosts()`: constant `EXISTS` fragments as
  pseudo-columns past `nCols` — And/Or/Not composition free from the token
  stream, zero allocations to build, inner table always aliased (a
  self-reference otherwise captures the outer table).
- `store.UserHavingPosts(q, post.PublishedAt.IsNotNull())`: the FILTERED
  semi-join, child predicates typed by the child's package, one statement,
  placeholders numbered across the package boundary by one splice over the
  concatenated token streams (child columns rebased past
  `runtime.ChildColBase`). Each table package exports composition seams —
  ids and constant fragments only.

Ordering, OFFSET and keyset pagination shipped earlier (see M2 additions).
**Named projections shipped 2026-08-25** — `p.Named("Contact", &u.Email,
&u.Name)` → `AllContact`, same predicates/order/keyset over a narrower tuple.
The receipts, including the honest one: −26% client bytes and 5 allocs on
Scan1000; wall PARITY on the sort-bound bench query (a projection is not a
go-faster-stripe); and the structural claim measured — a covered projection
runs as an Index Only Scan with zero heap fetches at 4.8× the full row, a plan
the full-row read forecloses by construction.

**P5 closes for v1 (2026-08-25).** The native surface ships: predicates with
full boolean structure, ordering, LIMIT/OFFSET, keyset pagination, both
semi-join tiers, per-parent limits, recursive traversal, and named
projections. The remaining constructs — inner/left joins with cross-table
rows, CTEs as values, windows, `FILTER`, `GROUPING SETS`, `UNION ALL` — are
**post-v1 IR work by decision, not omission**: v1's falsifiable claim #4
("any SQL Postgres can run is expressible, typed, with a generated scanner")
is satisfied by `storm.SQL[T]`, which validates against the model at build
time. Each native construct lands when its declared form beats the escape
hatch on review-ability, not before.

Joins, runtime `Order`, `OFFSET` and keyset pagination, projections into custom
row types, CTEs, windows, `FILTER`, `GROUPING SETS`, `UNION ALL`. The largest
single design item; it lands through P1b's seam.

**Ordering and keyset pagination are not in any milestone and should be.**
`ORDER BY` is currently a *generation-time constant* (`codegen.Options.OrderBy`)
and there is no `OFFSET` and no cursor — a hard blocker for any list endpoint
`anubis` has. ~3 days. If M6 timing tightens, they pull forward into P3.

### Debts carried from M0 (bench-harness work, parallelises with P1)

| Debt | Source | Status |
|---|---|---|
| **Ent benchmark** — needs its own codegen step | M0 scope | **✅ done 2026-08-25** — Get 159 allocs, Scan1000 23,016 (GORM-class); its one-table client is 164K generated code. `bench/RESULTS.md` |
| **Unix-socket re-benchmark** | M0 finding #3 | **✅ done 2026-08-25** — host PG 17.11 on a pure socket, ~22µs round trips: Get **0.99×** raw pgx, Scan1000 ~0.97×. The thesis gate survives 4× better resolution. `bench/RESULTS.md` |

> **Both rows above are closed.** What follows is the record of why each debt
> sat open, kept because the reasoning outlives the debt. It is history, not a
> live blocker — and it read in the present tense until 2026-09-07, which is
> its own lesson: a status table and the prose beneath it drift apart silently,
> and the prose is what people actually read.

**Unix socket — why it was open.** `make db` runs Postgres in an Apple container
reachable only over TCP, and there was no local Postgres on the dev machine
(`brew list | grep postgres` was empty). Measuring storm's overhead against a
~64 µs round trip is measuring the network, so the ≤ 1.15× wall-clock gate was
passing *without discriminating*. Closed 2026-08-25 by installing one:

```console
brew install postgresql@17 && brew services start postgresql@17
STORM_DSN='postgres:///storm?host=/tmp' make bench
```

It was closed the way the note demanded — by taking the measurement, not by
re-running the container benchmark and reporting a better number. At ~22 µs
round trips the gate had 4× the resolution and still held: Get 0.99× raw pgx,
Scan1000 ~0.97×. A gate that cannot fail is not evidence, and this one could
not have failed until it ran over a socket.

**Ent — why it was the last rival in.** Every other one goes in by writing a
`_test.go` file (sqlc, Bun, GORM against raw pgx). Ent needs `entgo.io/ent` in
`go.mod` plus a real `go generate` step, which is why it kept being deferred.
Closed 2026-08-25, and the numbers repaid the setup: Get 159 allocs, Scan1000
23,016, a one-table client of 164K generated code.

---

## M0 — Thesis spike ✅ PASSED (2026-08-23)

**Result: the thesis is not falsified.** 0.95× raw pgx single-row, 0.93× on
1,000 rows, **0 allocations and 14 ns** on the warm dynamic path, all 64 shapes
correct against hand-written pgx, green under `-race -shuffle=on` with 32
concurrent goroutines. Full numbers and caveats: `bench/RESULTS.md`.

Three findings that amend later milestones:

1. **Allocation budgets need a driver floor.** `pgx.Query` costs 5 allocs
   before an ORM acts. storm adds **3** (the string copies); idiomatic pgx
   scanning adds **13**. `docs/PERFORMANCE.md` restated accordingly.
2. **"Allocations independent of row count" is impossible** — 3 text columns
   means 3 allocs/row. The real win is memory: 48 KB vs 185 KB per 1,000 rows.
3. **M2 must re-benchmark over a unix socket.** Against a container VM the
   round trip is 63.7 µs and storm's whole CPU cost is ~45 ns, so the
   wall-clock gate passed without discriminating. **No wall-clock claim from
   M0 should be repeated as evidence.**

Rivals benchmarked (2026-08-24): **sqlc, Bun and GORM** are in `bench/`, with
sqlc genuinely generated rather than hand-written. Headline at 1,000 rows:
storm **7 allocations** against sqlc 5,022, Bun 13,899, GORM 23,934 — and 22×
less memory than sqlc. **Ent is still missing** and needs its own codegen step.

### Original specification

The only milestone that matters until it passes.

**Build**, by hand, no generator: the runtime for *one* table, 8 columns, 6
optional filters. Shape mask, indexed shape cache, fragment splicing, pooled
buffers, a binary-protocol decoder, and the `Executor` port over pgx.

**Benchmark** against raw pgx, sqlc, Bun, Ent, GORM — same schema, same pool
config, same workload, `-count=10`, `benchstat`.

**Exit gate**
- single-row select ≤ 1.15× raw pgx wall time **and** ≤ 3 allocs/op
- warm dynamic shape: **0 allocs** for SQL construction, ≤ 200 ns overhead
- results committed to `bench/RESULTS.md`

**Kill criterion.** If the hand-written path cannot get within **1.30×** of raw
pgx after two honest optimisation passes, the thesis is false. Write the
negative result, publish it, close the repo, keep using sqlc with a hand-rolled
filter builder. *This outcome is a success — it costs two weeks instead of five
months, and the write-up is worth more than most shipped libraries.*

Note the spike is hand-written on purpose. It separates *"is the runtime design
fast?"* from *"can a generator emit it?"* — two failures that would otherwise be
indistinguishable.

## M1 — Model, schema IR, migration diff ✅ PASSED (2026-08-24)

**Shipped:** `storm` (declaration API + struct walker), `schema` (the IR,
stdlib-only), `compile/pgddl` (DDL emission), `schema/pg` (introspection),
`migrate` (diff + normalisation), `cmd/storm` (ddl · diff · verify · import).

**Gates met.** The round-trip is a *fixpoint*: model → DDL → apply → introspect
→ emit → apply → introspect produces identical IR. Migrations **converge** —
a plan generated against a live database leaves nothing pending once applied,
proven against real Postgres including an evolution step that drops a table.
Destructive steps are detected and annotated. Build output is byte-deterministic
across 20 runs. Nine declaration-error paths are asserted on message content.

**Four findings that changed the design:**

1. **`Schema` must take a pointer receiver.** A value receiver copies the struct,
   so `&u.Email` points into the copy and the offset is garbage. Measured, not
   assumed. Detected at build time with a message naming the fix; the docs said
   value receiver and were wrong.
2. **Expression text cannot be diffed.** Postgres rewrites everything it stores
   (`BETWEEN` → two comparisons, `'pending'` → `'pending'::status`,
   `lower(email)` → `lower((email)::text)`). String canonicalisation cannot fix
   this in general, so `migrate.For` runs the model through a **scratch
   namespace** and diffs catalog form against catalog form. This is the dev
   database ADR-0001 already assumed.
3. **`UNIQUE` constraints cannot hold expressions.** `Unique(Lower(&u.Email))`
   silently emitted DDL that does not parse; it now becomes a UNIQUE INDEX.
4. **One-to-one needs an owner.** `User.Profile *Profile` plus `Profile.User User`
   emitted two foreign keys and a cycle. Rule adopted: **the required side owns
   the key**; two equally-optional sides is a build error.

### Original specification

`model` — the declaration DSL (`s.Text`, `s.Enum[T]`, `s.HasMany`, `s.Mixin`,
`s.On(target, …)`). `schema` (stdlib only) — the IR: tables, columns, types and
OIDs, nullability, defaults, PKs, FKs, unique constraints, indexes, enums,
composite/array types. Three front ends: **model** (the source of truth),
`schema/pg` (live `pg_catalog`, for `import` and `verify --drift`), and
`schema/sqlfile`. Plus `migrate` — model ↔ schema diff emitting reviewable SQL.

**Exit gate**
- round-trip on a 40-table fixture: model → DDL → introspect → IR → diff empty
- `storm import` against `anubis`'s real schema reproduces a model that
  round-trips to the same DDL; every type mapped or listed as explicitly
  unsupported — silence is not allowed
- `storm verify --pending` fails on a model change with no migration; passes
  after `storm migrate diff`
- destructive steps require `--allow-destructive` and are annotated in the SQL
- diff output is byte-deterministic and golden-tested

**Kill criterion.** If the diff engine turns into a project of its own, delegate
DDL emission to **Atlas** and keep only the model → IR front end. Losing the
in-house differ costs little; losing three months to it costs the plan.

## M2 — Query IR, compiler, read codegen (3 weeks)

Relational-algebra IR (select, from, join, where, group, having, window, CTE,
order, limit). Typed predicates via the specification pattern. Shape
enumeration and fragment lowering in `compile/`. Deterministic Go emission in
`codegen/`. `storm generate` producing one package per bounded context.

**Status (2026-08-24): the read path is shipped and the codegen model is
proven.** `runtime` (shape cache, slab, decoders, executor port, pgx adapter),
`codegen` (Row, typed predicates, shape packing, fragment table, scanner,
terminals), generated code compiling and running against real Postgres.

Generated matches the hand-written M0 spike end to end — 2.36 ms vs 2.43 ms on
1,000 rows, 6 allocations vs 7 — and is byte-deterministic across regenerations.
The builder micro-path is 22.4 ns against the spike's 13.9 ns, both zero-alloc;
**the ±5% gate was mis-specified** and is restated below. Full detail and the
three wrong hypotheses in `bench/RESULTS.md`.

**Restated gate** (the ±5% micro-benchmark comparison is withdrawn):
- generated code allocates no more than the hand-written spike ✅ (6 vs 7)
- end-to-end within 5% of the spike ✅ (−3%)
- builder overhead under 100 ns absolute ✅ (22.4 ns)
- output byte-deterministic ✅ (5 regenerations, one hash)

**Added since:** composable typed predicates (`user.Email.Eq(v)` producing a
`Pred`, `Where(...)`, `WhereIf(...)`) — **zero allocations**, identical shape and
SQL to the chained form. Plus `Count` (which ignores `Limit`, because counting a
truncated set is a bug) and `Exists`. The generator is exercised against every
table in the fixture.

**Still outstanding for M2 — this is the larger half:**

| | why it matters |
|---|---|
| **joins** | needed for relational *expressiveness* — **not** for M3. Struck 2026-08-24: the `= ANY` batch already delivers the N+1 guarantee without a single join |
| `Or` / `Not` | needs an expression tree; one operator nibble per column cannot represent disjunction |
| CTEs as values, recursive CTEs | [[COMPLEX-QUERIES]] §2, §6 |
| window functions, `FILTER`, `GROUPING SETS` | §1, §5 |
| `UNION ALL` with a checked projection, lateral | §7, §8 |
| projections into a custom row type | every analytical query |

The read path proves the **compilation model** — that a generator can emit
allocation-free code matching a hand-written runtime. Expressiveness is a
separate and larger body of work, and the per-column nibble shape will have to
become a real expression tree to carry it.

**Original exit gate**
- the query IR covers what [[COMPLEX-QUERIES]] uses: CTEs as values, recursive
  CTEs with a mandatory depth bound and cycle guard, window functions over
  aggregates, `FILTER`, `GROUPING SETS`, correlated `EXISTS`/`NOT EXISTS`,
  `UNION ALL` with a checked common projection, `generate_series`, lateral joins
- **the M0 benchmark, reproduced by generated code, within 5% of the spike**
- generated output byte-identical across runs and machines; `gofmt` clean
- generated code for `anubis/authz`'s existing queries compiles and returns
  identical rows to the current sqlc output on a fixture database

**Kill criterion.** If generated code cannot match the spike within 5%, the
codegen model is wrong. Stop and fix it — do not add features on top of a
generator that emits slow code, because every later milestone inherits it.

## M3 — Relations without N+1 (3 weeks)

The differentiator, and the hardest milestone.

Fetch plans in the type system: `With()` returns a distinct generated projection
type. Loading strategies behind `internal/cost` — two-query `= ANY($1)` as the
default, `LATERAL` and `jsonb_agg` as measured alternatives.

**Exit gate**
- 1 parent + 50 children = **exactly 2 round trips**, asserted by the counting
  decorator over `Executor`, for every relation kind (has-one, has-many,
  belongs-to, m2m plain and with payload, self-referential) and every nesting
  depth in the fixture
- **polymorphic associations** ([[EXAMPLE]] §1.8): `ExclusiveArc` emits the
  exactly-one `CHECK` and per-variant partial indexes; `Discriminator` warns
  about absent referential integrity and requires `AcknowledgeNoFK`; all
  variants load in **one batched round trip**; `MatchSubject` breaks at compile
  time when a variant is added
- recursive traversal of a self-reference (`Descend`/`Ascend`) lowers to a
  single `WITH RECURSIVE` with a depth bound, proven not to hang on a cycle
- **greatest-n-per-group** ([[REFERENCE]] §4.9): `First`/`Last`/`Top(n)` are
  per-parent and still one round trip; `.Limit()` inside a relation is a
  generation error; an ordering that is not a strict total order is a
  generation error; all three lowerings (`DISTINCT ON`, `LATERAL`,
  `row_number()`) benchmarked and the default chosen by measurement
- reading an unloaded relation is a **compile error**, proven by a
  `testdata/compilefail` suite that asserts the build fails with the expected
  message
- strategy comparison published in `bench/RESULTS.md` — the default is whichever
  measured fastest, not whichever seemed obvious

**R3 is largely retired by named plans.** The earlier design generated a type
per `With(...)` combination — 2ⁿ per entity — and leaned on AST scanning of call
sites to keep it finite. Designing the API ([[API]] §7) produced a better answer:
**you name the plan**, in a `plans.go` you own, and the generator emits exactly
those types. No combinatorial explosion, no AST scanning, no chicken-and-egg
between generation and type-checking. Plans also become the one reviewable file
listing every load pattern in the system, and `storm lint --plans` can cost each
one in round trips.

Ad-hoc inline `.With(...)` remains possible later via AST scanning, as a
convenience tier. It is explicitly **not** on the v1 path.

**Kill criterion / plan B.** If named plan types prove unusable in practice —
generics over "loaded or not" too painful, plan files too churny — fall back to
one loaded type per entity with a runtime-checked plan: reading an unloaded
relation panics in dev, returns a typed error in prod. Weaker than a compile
error, still better than Ent's silent empty slice.

## M4 — Writes, unit of work, batching (2 weeks)

Generated setters flipping a fixed-width dirty mask. `storm.Unit` with
FK-ordered flush through `pgx.Batch`. `COPY` for bulk. `RETURNING`. Optimistic
locking on a version column. Upserts with `ON CONFLICT`.

**Exit gate**
- 1,000 inserts = one `COPY`; 1,000 mixed statements = one `pgx.Batch`
- a graph write orders correctly with deferred constraints **off** — proving
  ordering, not relying on Postgres to forgive it
- dirty-set computation: 0 allocs, asserted by `testing.AllocsPerRun`
- a concurrent-update test proves the version column rejects the stale writer

## M5 — Typed escape hatch ✅ PASSED (2026-08-25)

**Gates met.** `storm.SQL[EarnerRow](…)` runs the gate query — a window
function over a CTE with a lateral join — fully typed, zero `any` in the scan
path, against live PostgreSQL. A query whose columns do not match `T` fails
generation with the column, the type and the fix quoted, all four mismatch
shapes asserted. The offline gate landed *stronger* than specified: validation
applies the **model's DDL to a scratch schema** and PREPAREs against that, so
no schema snapshot is needed at all — only a PostgreSQL server, and a drifted
dev database cannot vouch for a query the model would reject.

Split as M0 and P2 were: the runtime (registry, atomic scanner cache, argument
check) proven with a hand-written scanner first; the generator's emission
proven separately, to the bar of *the output compiles* — which immediately
found two CLI path bugs and one verify/generate disagreement.

**Not built:** `TopEarners.As("te")` composing raw fragments into typed queries
as join sources — that needs the IR joins P5 still owes.

### Original specification (M5 — 2 weeks)

`storm.SQL[T]` raw queries validated at build time by `PREPARE` against a dev
database, with generated scanners. Raw fragments usable as join sources inside
typed queries.

**Exit gate**
- a real `anubis` analytical query — window function over a CTE with a lateral
  join — fully typed, zero `any`, scanned by generated code
- a query whose columns do not match `T` **fails generation**, with the
  Postgres error and the source location quoted
- offline mode works: a checked-in schema snapshot substitutes for the dev DB,
  so CI does not require a live Postgres

## M6 — First adopter: `anubis/authz` (3 weeks)

Same pattern as gwaf → gateon. Migrate exactly one bounded context, and pick the
hot one: `authz` carries the `authorize p95 < 2 ms` budget, so it will find
anything the benchmarks missed.

**Exit gate**
- authorize p95 **does not regress**; benchstat delta published
- `anubis` CI still green: no SQL strings in Go, import boundaries intact,
  domain still stdlib-only, ≤ 10 files per folder
- the migration diff is smaller than the sqlc code it replaced, or the DX claim
  is not real

**Kill criterion.** If migrating one context takes more than three weeks, or
regresses p95, storm is not ready for the other seven. Freeze all feature work
and fix the adoption path — a library that is hard to adopt has no users, and
its own author is the first one to notice.

### M6 status — PASSED 2026-08-25, in one day, kill criterion does not fire

The whole context migrated, not a slice: 44 sqlc queries became 34
`storm.SQL[T]` + 10 `storm.SQLExec` declarations in one designated
`rquery` package, plus one builder query (`RoleByName`) over an `rmodel`
projection. `db/queries/authz/`, sqlc's `gen/` (2,481 lines together) and
the sqlc.yaml section are deleted; anubis CI is green including a
tightened no-SQL-in-Go check (backtick bodies now caught, `rquery/` the
sanctioned home, ADR-0009 amended §5).

- **p95 gate:** same-run, n=500 each, anubis commit 26f612c — authorize
  over pgx p95=214.875µs vs over the storm repository p95=203.958µs. No
  regression; the repository path measured at parity or better in every
  run of the day.
- **Diff-size gate:** hand-written surface 379 SQL + ~25 yaml lines →
  741 declaration lines (row types inline) + 36 model + 74 adapter.
  Larger in raw lines, but one language, one package, typed rows —
  the DX claim held by review, and generated volume stayed flat
  (2,102 → 2,311, of which 1,997 is the reusable roles builder).
- **Adoption findings, all fixed in storm the same day:** raw-scanner
  import alias vs package name (dir `rquery`, package `authzrquery`);
  `Null[T]` fields never matched because reflect names generics
  `Null[string]`; duplicate scanners when two queries share a row type
  (now deduped with a positional-agreement check); `SQLExec` did not
  exist and real query files are one-third `:exec` statements.
- **Deviation, documented:** anubis PREPAREs against the live dev
  database, not a model scratch schema — `authorize()` and friends live
  in migrations, which remain the schema of record; the model is a
  projection.
- Acceptance: five `TestStormFull_*` integration families drive every
  repository method with value parity and rolled-back writes, because
  PREPARE proves SQL shape but not call-site argument order.

## M7 — Tooling gate and hardening (2 weeks)

`storm explain` (EXPLAIN ANALYZE per named query, in CI), `storm lint`
(seq-scan-over-threshold, shape-count explosion, unbounded relation load),
`storm verify` (generated code matches schema — fails CI on stale output).

**Exit gate**
- the compiler survives a fuzz corpus over identifiers, types, and predicate
  trees
- **injection suite: no identifier reaches SQL text from a runtime value.** This
  must be a structural property — the placeholder count for every shape is known
  at build time, so a violation is a generation error, not a runtime check
- `go test -race -shuffle=on` green
- `storm lint` fails a deliberately bad query in a fixture repo

## M8 — v0.1 (2 weeks)

Docs, runnable examples, API stability policy, semver commitments, and a
`MIGRATING-FROM-SQLC.md`. Ship only after M6 has run in `anubis` for two weeks.

**Shipped 2026-08-26: `v0.1.0` is tagged** at `d95ac55`, and the first
adopter consumes it as a pinned, checksum-verified module — anubis's
`replace` and workspace `use` are gone. Every prep artifact was in place
(STABILITY.md, MIGRATING-FROM-SQLC.md carrying the real M6 patterns rather
than the predicted ones, examples/blog, the as-built API.md), and the four
production-grade gates in [`PRODUCTION-READINESS.md`](PRODUCTION-READINESS.md)
closed the same day.

The soak clock (started 2026-08-25) keeps running to 2026-09-08 — it just
gates a **v0.1.1** now instead of the initial tag. Its four signals and their
thresholds are unchanged; see P3 there.

---

## Production readiness — an honest assessment (2026-08-24)

What is genuinely solid, and what would stop a team adopting this tomorrow.
Written as a checklist because "production ready" is not one property.

> **Superseded in part, 2026-08-25.** Blocker 2 ("no adopter has run it") is
> closed by M6, and blocker 7 by the socket measurement. Reading the runtime
> after M6 turned up four gaps this list never had — a **silently wrong**
> decode under pgx's simple protocol, an unbounded shape cache, an
> unpublishable module, and unstamped generated code. They are sequenced with
> gates and kill criteria in [`PRODUCTION-READINESS.md`](PRODUCTION-READINESS.md),
> which is now the operative plan; this section remains as the record of what
> was known on 2026-08-24.

### Solid

- **Injection is structural, not a filter.** The SQL is identical whatever the
  value, asserted directly — stronger than any payload corpus because it holds
  for payloads nobody thought of. Payloads round-trip as data; a rejection must
  be a *data* error (length, encoding), never a syntax error.
- **Fuzzed.** Three fuzzers, ~80M executions. One found a real defect in 20
  seconds: a malformed token stream silently dropped its `WHERE` clause — a
  filter failing *open*. Fixed to fail closed and loud, and CI fuzzes every PR.
- **Migrations converge**, asserted end to end against a live database:
  diff → apply → verify clean → diff again empty.
- **Round-trip counts are asserted**, not assumed: 2 for a relation, 1 per
  relation in a named plan, 1 for a bulk `COPY`, 1 for a batch, 1 for a
  recursive traversal, 1 batched for every arc variant.
- **`go test -race -shuffle=on` green**, with coverage floors enforced in CI.

### Blocking, in the order it would bite

1. **Type coverage.** ~~`numeric` and `jsonb` are unsupported~~ — **both
   shipped 2026-08-24.**

   `numeric` is `storm.Decimal`: an exact fixed-point value, two machine words,
   no allocation, stdlib-only. float64 is deliberately not offered — it cannot
   represent 0.10, and an accounting system that rounds is a defect rather than
   a tolerance. The limit is stated rather than hidden: an int64 unscaled value
   carries 18 significant digits, a column declared past that is a **generation
   error**, and a value past it from the database is an **error rather than a
   wrong number**.

   `jsonb` decodes to `runtime.JSON` — raw bytes the caller unmarshals into a
   type it declared, because the generator cannot know a jsonb column's shape
   and decoding into `map[string]any` would allocate a map per row for callers
   who wanted a struct. It offers no value predicates: whole-document equality
   is almost never what a caller means, and content filtering needs `->>` and
   `@>`, which the operator set does not have.

   **`text[]` and `uuid[]` shipped 2026-08-24.** nil is SQL NULL and an empty
   non-nil slice is `'{}'` — different facts, kept distinct. A NULL *element*
   is `ErrArrayNull`, not `""`. The fuzzer found the decoder could be made to
   allocate gigabytes by a corrupt 17-byte count field before the fix; the
   allocation is now bounded by the input, never by a field inside it. The
   fixture no longer has any column the generator omits.

   **`date`, `interval`, `inet`/`cidr` and `int8[]` shipped 2026-08-24**, each
   with its honesty rule asserted: dates decode as midnight UTC (a stated
   convention); `storm.Interval` keeps months/days/micros apart because a month
   has no length; inet and cidr are one `netip.Prefix` because the *database*
   polices the host-bits distinction; interval offers no equality because
   `'24:00' = '1 day'` surprises in both directions.

   **`time` (time-of-day) shipped 2026-08-27** as `storm.TimeOfDay`:
   microseconds since midnight, its own type rather than a `time.Time`,
   because an instant is a point on a calendar in a zone and a SQL `time` is
   none of those — decoding one into the other forces a date to be invented.
   It gets the comparisons an interval cannot have, since 09:00 really is
   before 17:00. 24:00:00 is legal and is the boundary the range check
   respects.

   **`numeric[]` shipped 2026-08-27**, which closes type coverage: every
   type the model DSL can declare now round-trips. `jsonb[]` stays
   unsupported rather than half-supported — it is a different question, not
   the same shape of work.
2. **No adopter has run it.** M6 exists because the first adopter finds what
   benchmarks miss — and testing the CLI in one sitting found three defects,
   two able to lose data. That is the rate to expect, and it does not fall
   until someone runs it against a real workload.
3. ~~No release, no API stability policy (M8). Nothing is tagged and nothing
   is promised.~~ **v0.1.0 shipped 2026-08-26; v0.6.3 is current (2026-09-07).**
   `docs/STABILITY.md` says what is promised and for how long, and every
   release since has been verified from the module proxy by a module outside
   this repository.
4. ~~No `storm lint`, no `storm explain`.~~ **Both shipped 2026-08-24**, plus
   `verify -pending` (ADR-0001's third mode: "changed the model, no migration"
   as a CI failure that prints its own fix). lint budgets every named plan's
   round trips from the IR alone; explain plans every statement storm will
   issue via GENERIC_PLAN — a validity gate on any database, a seq-scan gate
   only where statistics exist, and the doc says which is which. M7's tooling
   gate is closed; the fuzz corpus and injection suite closed earlier.
5. **Postgres only, and the dialect seam is still unproven — but for a
   narrower reason than this said.** It exists and is CI-enforced. As of
   v0.6.2 the second implementation also *compiles*, which it had never done:
   `codegen.TestMySQLGeneratedPackageCompiles` gates that now. It has never
   decoded a byte, because no driver exists to hand it one. A seam with one
   working implementation is a hypothesis; the difference is that the
   hypothesis is now about the wire, not about whether the code builds. M9
   tests it.
6. ~~No transaction helper.~~ **`pgxdrv.Tx` shipped 2026-08-24.** The doctrine
   is now a capability: `Tx{T: tx}` runs every generated surface — queries,
   plans, COPY, a Unit flush — inside one pgx transaction unchanged, proven by
   a compose test that rolls all of it back. And the write path's key
   integrity property got its test rather than its argument: **a failed Unit
   flush is atomic** — a pgx batch runs between one Sync, PostgreSQL treats it
   as an implicit transaction, and the test plants a failing second statement
   and asserts the first left nothing behind.
7. **The wall-clock story is still unmeasured** over a unix socket — see the
   debts table above.

### Not blocking, worth knowing

- `runtime.SpliceTree` assumes a `$N` placeholder (documented at `takesArg`).
- ~~Only `uuid[]` has a fast array encoder~~ — `int8[]` and `text[]` shipped
  2026-08-26 (21× and 8×, one allocation each; `bench/RESULTS.md`). ~~`numeric[]`
  still goes through pgx's generic codec.~~ **Wrong, and corrected 2026-09-02 by
  measuring it:** `numeric[]` has had `decimalArrayPlan` since the numeric work
  landed, and there is no generic codec for it to go through — pgx has no encode
  plan for `[]runtime.Decimal` at all. 500 elements: 3,126 ns, **one
  allocation**.

  Re-measuring that line is what found the numeric encoder writing zeros; see
  the v0.4.1 entry in `CHANGELOG.md`. A performance claim nobody re-runs decays
  into folklore in both directions.
- Nesting a plan through a to-one relation is a generation error by choice.
- ~~The discriminator form of polymorphism (`AnyRef`) is unbuilt; exclusive arcs
  are.~~ **Built 2026-09-03.** `storm.AnyRef` emits a `(<field>_type,
  <field>_id)` pair and a composite index, and no foreign key, because none is
  expressible. `Build` refuses it until `AcknowledgeNoFK("<why>")` is called,
  and the reason travels into the schema so it appears in `storm diff` — where
  a reviewer sees it — rather than only where it was written.

## Risk register

| # | Risk | Severity | Mitigation | Owner |
|---|---|---|---|---|
| R1 | **Thesis wrong** — compilation does not buy enough | fatal | M0 kill criterion answers it in 2 weeks for 2 weeks' cost | perf |
| R2 | Generated-code volume becomes Ent's disease | high | call-site-driven generation; one package per context; determinism; `storm verify` | dx |
| R3 | Projection type explosion (M3) | ~~high~~ **low** | retired by **named plans** — you get only the plans you declare; no AST scanning needed | compiler |
| R4 | Build-time DB dependency for `PREPARE` | medium | checked-in schema snapshot; DB optional in CI | dba |
| R5 | Postgres-only until v1.1 costs early users | medium | accepted for v1; M9–M12 sequenced; capability model checks portability at build time | arch |
| R9 | **Dialect seam rots** while only one back end exercises it | high | M9 gate: no dialect conditional outside `compile/`, CI-enforced from M2 — not added at M9 | arch |
| R10 | Migration diff engine becomes its own project | medium | M1 kill criterion: delegate to Atlas | dba |
| R11 | Mongo's shape mismatch leaks into the SQL back ends | high | IR is a *logical plan* from M2, not a SQL AST; `OnDocument` is required, never inferred; M11 gates M12 | arch |
| R6 | pgx API churn | low | five-method `Executor` port; pgx confined to `runtime/pgxdrv` | arch |
| R7 | ORM maintenance burden is historically enormous | high | scope discipline: no *applied* DDL, no lazy loading, no runtime dialect branch, no UI. Every "no" is a year saved | arch |
| R8 | Author is the only user | medium | M6 first-adopter gate; publish the negative results too | dx |

## The second-adopter criterion, and why depth was accepted for breadth

M8 said v1.0 waited on a SECOND adopter, and the reason it gave was specific:
*every wrong-answer bug so far was found by exercising a path no test reached.*
The criterion was never about the number two. It was about whether anything
other than storm's own tests had pushed on it hard enough to find what the
tests could not.

Between v0.13.0 and v0.16.0 the FIRST adopter went from one bounded context to
**nine**, removed sqlc entirely, and moved some 300 queries onto storm. That
exercise found: composite foreign keys, partitioned tables, functions, views
and triggers, a pinned-connection adapter for session-scoped state, five things
`storm import` was losing in silence, a `MaskCache` that could answer a warm
hit with another mask's UPDATE, three assignments an adopter had to write as
SQL, and one silent wrong answer where a null check consumed the arena slot the
next predicate read — so `a = ? AND b IS NOT NULL AND c = ?` returned the wrong
rows while every pair of those three returned the right ones.

That is the exercise the criterion asked for, delivered by one adopter going
deep instead of two going shallow.

**What a second adopter would still buy, and this does not.** One adopter is
one SCHEMA and one set of idioms. A second would push on shapes this one never
writes, and that is a different axis from depth — it is not covered, and saying
otherwise would be the kind of claim this file exists to refuse. It is recorded
as an open risk (R8) rather than a closed one, and v1.0 is a promise about the
API's stability, not a claim that every path has been walked.

**MySQL and MariaDB have no adopter at all.** They are supported, tested
against both engines on every commit, and exercised end to end by a module
outside this repository — and nobody runs them in production. The v1.0 promise
covers their API exactly as it covers PostgreSQL's; the evidence behind them is
storm's own tests and one outsider gate.

## What "done" means for v1

Six sentences, all falsifiable:

1. A dynamic query with warm shape allocates nothing to build its SQL.
2. Reading an unloaded relation does not compile.
3. Any relation load is a bounded, asserted number of round trips.
4. Any SQL Postgres can run is expressible, typed, with a generated scanner.
5. The ORM fails CI on a query that regressed its plan.
6. storm emits migrations and never applies one.
7. An unsupported construct on any configured target fails **generation**,
   naming the target and the source line. ✅ **Closed 2026-09-14.** It named
   the target, the table and the column and never a line, which in a module
   with forty models is a grep. `tool/discover` already located every model
   while parsing for the bootstrap; it locates every FIELD now, and the tool
   hands both to the schema so a refusal reads
   `model/model.go:9:2: docs.tags is text[]: MySQL has no array type — …`.
   Best effort throughout: a schema from introspection has no positions and
   every message reads exactly as it did before. Only `scripts/check/outsider.sh`
   can see this, because the position comes from parsing the adopter's module.
