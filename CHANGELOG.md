---
tags: [storm, releases]
updated: 2026-12-11
---

# Changelog

Versions follow [semver](https://semver.org). Until v1.0 the *generated* API
may change with a minor bump; what is promised, and for how long, is
[docs/STABILITY.md](docs/STABILITY.md).

Every entry names what changed and — where it matters — what it cost, because
a release note that cannot be checked is marketing.

## Unreleased

### Changed: caduceus v0.3.0 and Go 1.27.5, one allocation fewer again

Every module that depends on caduceus moves from v0.2.8 to v0.3.0, and every
module's `go` directive from 1.27.4 to 1.27.5, the release caduceus now
requires for the standard library's security fixes. No storm API changed
(`scripts/check/apicompat.sh` is clean against v2.1.6).

caduceus v0.3.0 gives a pooled connection back through a value instead of a
closure over an `atomic.Bool`, so a `caduceusdrv.Pool` query allocates once
less. Every gated PostgreSQL path in bench/ALLOCS drops by one: a point read
is 2 allocations (was 3), 1,000 rows 2 (was 3), `List` of 1,000 3 (was 4).
The MySQL budget is unchanged.

### Changed: one allocation fewer on every PostgreSQL query

A `caduceusdrv.Pool` or `Conn` query opens caduceus's cursor inside storm's
adapter (`caduceus.Conn.QueryInto`), so the two are one allocation. Every
gated path in bench/ALLOCS drops by one: a point read is 3 allocations (was
4), 1,000 rows 3 (was 4), `List` of 1,000 4 (was 5). The combined object
lands in a larger size class, so a query allocates 24 bytes more. A
transaction's queries are unchanged: `caduceus.Tx` has no `QueryInto`.

### Fixed: `migrate.AutoPool` gave back a connection still holding its lock

When the unlock or the session restore failed on a connection that was
itself healthy (their own deadline passed), the connection went back to the
pool holding the session-scoped migration lock, so every later migration
through the pool waited out `LockWait` and failed with `ErrLockBusy`.
AutoPool now closes such a connection; the server drops the lock with it.

### Added: a goroutine leak gate

`internal/leakcheck` fails a package's tests when they leave a goroutine
blocked for ever, using Go 1.27's `goroutineleak` profile, so it stays
standard-library only. The root package, `runtime` and its drivers,
`migrate`, `pglock` and `pgstat` run under it.

### Security: toolchain Go 1.27.5

govulncheck reported GO-2026-7038 (encoding/json) as reachable through
`runtime.JSON.Unmarshal` on Go 1.27.4. The modules now name `toolchain
go1.27.5` and CI runs it. The `go` line stays 1.27.4, so adopters are not
forced up, but should build with 1.27.5 or later.

### Added: `caduceusdrv.Pool.Stat`

A pool's state for metrics: connections acquired, idle and being opened,
the most it opens, and counters of acquires, of the ones that waited and for
how long, and of the ones given up. The names are `pgxpool.Stat`'s, so an
application moving from `pgxdrv` keeps its pool dashboards. The counters are
atomics on the acquire path; `Stat` takes the pool's lock once, to count the
idle list.

### Fixed: reliability review of 2026-12-03

Each fix ships a test that fails before it and passes after.

- **SQL Server: a transaction whose context ran out could hand its open
  transaction to the next caller.** `runtime.InTx` rolls back on the caller's
  context; when that context had already ended, the ROLLBACK failed before it
  was sent and `msdrv` put the connection back in the pool anyway. The next
  statement drawn from the pool ran inside that transaction, held its locks,
  and never committed. A COMMIT or ROLLBACK that fails now discards the
  connection, which makes the server roll the transaction back. Reproduced
  against SQL Server 2022.
- **MongoDB: setting an application name broke every connection.** With
  `appName` in the URI (or `Config.AppName`), the hello command's
  `application` sub-document was written to a shadowed slice, so the server
  received a malformed document and refused the handshake.
- **`migrate.Auto` could leave the caller's connection inside its
  transaction.** A context that ended before the migration's COMMIT stopped
  the COMMIT client-side; caduceus counts the transaction settled at that
  point, so the deferred rollback did nothing. The connection now comes back
  idle. `AutoPool` was not affected: the pool rolls back what it is given
  back.
- **`caduceusdrv.Row` scanned twice hung.** The second `Scan` gave the
  connection back a second time, which blocks for ever on a pool with nothing
  else in use, and read from a connection already back in the pool. It now
  returns an error, and a `Scan` that panics still gives the connection back.
- **SQLite: a non-ASCII or invalid UTF-8 index name panicked the schema
  reader** (found by fuzzing). `parseIndex` sliced the SQL at an offset found
  in `strings.ToUpper` of it, which does not keep byte offsets.
- **`runtime.InTx` and `shard.Set.InTx` roll back on a context of their
  own.** The usual reason fn fails is that ctx ran out, and a ROLLBACK sent
  on it never left the client, so the transaction stayed open on the server
  with its locks. The rollback now keeps ctx's values and drops its
  cancellation, bounded by `runtime.RollbackTimeout` (5s).
- **`caduceusdrv.Pool` connections get a connect timeout.**
  `PoolConfig.ConnectTimeout`, default `DefaultConnectTimeout` (10s), applies
  when the DSN sets no `connect_timeout`; negative turns it off. Before, a
  server that accepted the connection and never answered held a caller with
  no deadline for ever, and `AcquireTimeout` does not cover the dial.
- **SQLite and Oracle scanners refuse what they used to read as zero.** The
  value-family decoders for integers, floats, booleans, uuids and text could
  not fail: a NULL in a NOT NULL column, text in an integer column, a
  fraction where the model says integer or an int4 past 32 bits all came back
  as a plausible zero. Generated scanners now check each such column with
  `valdec.WantInt`/`WantFloat`/`WantBool`/`WantUUID`/`WantText` first and
  return `runtime.ErrShape` naming it, as the byte families already did.
  Regenerate SQLite and Oracle packages to pick this up.

### Added: Cassandra and ScyllaDB as a target

`storm generate -dialect cassandra` (also `scylla`), `storm ddl` and
`storm portable`. A generated package sends `compile/cql`'s statements and
`runtime/caduceusdrv/cqldrv` runs them as native CQL through caduceus: a
read that pins the whole primary key reads those partitions; any other read
is a scan, filtered at the server where a column is set equal to one value
and finished in the driver (the rest of the WHERE, ordering, paging, counts).
Inserts are `IF NOT EXISTS`; updates and deletes read their rows, then write
each as a lightweight transaction conditioned on what was read.
`compile/cqlddl` writes the CQL tables and records each table's NOT NULL
columns, defaults, unique and foreign keys, `CHECK` constraints and
generated columns in `_storm_schema`, and the driver holds every write to
them, `ON DELETE` included. Relations, fetch plans, many-to-many loads,
`ChildTop` and the `Has…` predicates and probes run too: an EXISTS is
answered by the driver from one read of the related table. Declared joins,
inner and LEFT, are hash-joined in the driver, each joined table read once by
`IN` over the keys the rows so far carry. Aggregations (`count`, `sum`, `avg`,
`min`, `max`, `DISTINCT`, `FILTER`, `HAVING`) are grouped in the driver, unions merged there, and a self-reference's
`Descend`/`Ascend` read one level per read with a per-path cycle guard. The adapter's contract and a
generated package's reads and writes pass against Cassandra 5.0 and ScyllaDB
2025.1, held there by a new CI job (`scripts/check/cassandra.sh`).

- **Not generated yet, refused by name:** grouping sets, `FirstOf`, window
  functions, a join over an aggregation, projections, arcs, row locks, upserts
  and `RETURNING`, and a `CHECK` or generated column using a cast or a function
  the driver does not evaluate. They are being added in stages.
- **Limits:** a scan costs the rows the server filter lets through; a
  statement over several rows is atomic per row, not as a whole; unique and
  foreign-key checks are not locked against a concurrent writer; `StartTx` is
  a unit of work, and `Rollback` after a write returns `cqldrv.ErrNoRollback`.

### Added: ClickHouse as a target

`storm generate -dialect clickhouse`, `storm ddl -dialect clickhouse` and
`storm portable clickhouse`. A generated package runs over `runtime/chdrv`,
a `database/sql` adapter; the driver is the adopter's, and storm is tested
against caduceus's (`caduceus-clickhouse`). The SQL is `compile/clickhouse`'s
and the DDL `compile/chddl`'s: MergeTree tables with lightweight UPDATE and
DELETE enabled. The relation fixture passes against ClickHouse 26.8, and a
new CI job (`scripts/check/clickhouse.sh`) holds it there.

ClickHouse lacks much of what storm's API promises, so `runtime/chdrv`
emulates it, and docs/DIALECTS.md says where each emulation stops:

- **Row counts:** an UPDATE or DELETE is preceded by a count of the rows its
  WHERE selects, which ClickHouse does not report.
- **Keys:** `compile/chddl` records every primary key, unique and foreign key
  in a `_storm_keys` table, and `chdrv` refuses an `INSERT … VALUES` that
  breaks one with `runtime.ErrUniqueViolation` or
  `runtime.ErrForeignKeyViolation`. A parent DELETE performs `ON DELETE`
  (`CASCADE`, `SET NULL`, `RESTRICT`, `NO ACTION`). Best effort: with no
  transactions, two writers racing on one key can both succeed.
- **Transactions:** `StartTx` is a unit of work on one connection; rolling one
  back after a write returns `chdrv.ErrNoRollback`.
- **PostgreSQL's answers:** session settings (`chdrv.DSN`) for NULL-producing
  joins and empty aggregates; Decimal arithmetic at the column's scale;
  `NULLS FIRST` for descending order; UTF-8 case folding; NULL-passing
  CHECKs; `lag`/`lead`/`first_value` that return NULL at a partition's edge.
- **Not generated:** row locks (`ForUpdate`, `ForShare`, `Take`,
  `LockTables`), upsert, `RETURNING`, `DISTINCT ON` and `LATERAL`.
- **Refused at generate time:** array columns, serial and identity keys,
  tables with no primary key, exclusion constraints, partitioning,
  `ON DELETE SET DEFAULT`, and the PostgreSQL-only types.

### Added: CockroachDB as a target

`storm generate -dialect cockroach`, `storm ddl -dialect cockroach` and
`storm portable cockroach`. CockroachDB speaks PostgreSQL's protocol, so a
generated package runs over `runtime/caduceusdrv` with PostgreSQL's decoders
and `compile/pgsql`'s SQL; `compile/cockroach` and `compile/crdbddl` hold only
what differs, and `codegen`'s `cockroachLowering` overrides only those fields.
The relation, soft-delete, set-based-write and bounded-purge fixtures pass
against CockroachDB 25.2, and a new CI job (`scripts/check/cockroach.sh`)
holds them there.

- **Not generated:** `ForUpdateSkipLocked`, `ForShareSkipLocked` and `Take`.
  CockroachDB locks the rows a read has already chosen, after its limit, so a
  capped skip-locked read returns nothing while another worker holds the
  first row instead of stepping to the next. `LockTables` is not generated
  either (no `LOCK TABLE`); `LockTimeout` is.
- **Refused at generate time:** grouping sets, `ROLLUP`, `CUBE` and
  `GROUPING()`; exclusion constraints, `NULLS NOT DISTINCT`, index-key
  collations, declarative partitioning, deferrable foreign keys, and the
  types `cidr`, `macaddr`, `tstzrange`, `hstore` and `json`.
- **Widened:** hash and brin indexes become ordered ones; `text_pattern_ops`,
  `jsonb_path_ops` and storage parameters are dropped. `INCLUDE` is
  `STORING`, an invisible index is `NOT VISIBLE`, a serial is an identity
  column at its declared width, and `DeleteBatch` names rows by primary key
  where PostgreSQL uses `ctid`.
- `migrate.Auto` refuses a CockroachDB server with `migrate.ErrCockroach`:
  its `pg_advisory_lock` does nothing, so concurrent appliers would not be
  serialised. `import`, `diff`, `verify`, `explain`, `watch` and `storm.SQL`
  refuse `-dialect cockroach`.

### Changed: caduceus v0.2.4

storm's Postgres driver moves from caduceus v0.2.2 to v0.2.4 (the root module,
`bench`, `examples/orders` and the two internal check modules). No storm code
changed. What reaches storm through `runtime/caduceusdrv`: `Commit` on a
transaction whose context has ended rolls it back instead of leaving it open;
pools survive a panicking callback, a silent server and a dead idle
connection; a protocol violation names what the server sent; `BeginFunc`
rolls back when its context is cancelled; and the batch, pipeline, copy and
exec paths allocate nothing in steady state. Earlier in the series (v0.2.0 to
v0.2.2): a cancel request stays with the statement it was sent for, a
malformed array is an error instead of a panic, a `driver.Valuer` parameter
is called, and the password file is read per host. The MySQL, SQL Server,
MongoDB and Oracle drivers, and the CDC sources, in those releases are not
used by storm; the ClickHouse and Cassandra drivers are what storm's new
targets run on.

## v2.2.0 — 2026-12-02

### Added: `storm.SQL` on MySQL and MariaDB

`storm generate -dialect mysql` (or `mariadb`) used to refuse any registered
`storm.SQL` or `storm.SQLExec` declaration, because storm had no server-side
check for those targets and the escape hatch's safety is that a server of the
target's own kind types every statement. It has one now.

- **Validation.** `-dsn mysql://user:pass@host:3306/db` (or `mariadb://`).
  The model is applied to a scratch database, `storm_sqlcheck_<pid>`, which is
  dropped afterwards, and every declaration is described there with
  `COM_STMT_PREPARE`: parameter count and result columns, nothing executed.
  `-raw-schema live` validates against the named database as it is. The
  account needs CREATE and DROP for the scratch database.
- **Argument count.** A `?` has no ordinal, so the text cannot say how many
  arguments a call takes. The generator records the server's count with the
  new `storm.RegisterStatementArgs`, and a call is held to it. `?` is not
  counted from text anywhere, because on PostgreSQL it is a jsonb operator.
- **Types.** Integers, floats, `DECIMAL`, text, `BINARY(16)` as a UUID, other
  binary as bytes, `JSON`, `DATETIME`/`TIMESTAMP`, `DATE` and `TIME`. A
  one-byte `TINYINT` that is not `TINYINT(1)`, and any `UNSIGNED` integer, are
  refused at generate time naming the cast, because decoding them as the
  signed type they would land in reads the wrong width or overflows.
- **`runtime/mydrv`:** `Conn.Describe` reports a statement's shape without
  running it, and closes the handle it made.
- **Proof.** `tool/mytool`'s live tests generate a package from three
  declarations, write rows, read them back through the generated scanners on
  MySQL 8.4 and MariaDB 11.4, and check a call one argument short is refused.

### Added: `storm.SQL` on SQLite and Oracle

With that, every SQL target checks the escape hatch at generate time; MongoDB,
which has no SQL, still refuses it.

- **How.** Neither target's `database/sql` driver exposes a descriptor, so the
  new `tool/rawprobe` runs each statement inside a transaction that is rolled
  back, every parameter NULL (zero if NULL is refused), and reads the result
  columns off the rows. Neither driver reports a bind count, so the count is
  found by running one short until the driver stops refusing, and recorded
  with `storm.RegisterStatementArgs`.
- **SQLite.** `-raw-schema model` builds the model in memory; `-raw-schema
  live -dsn app.db` checks against a temporary copy of the file, so nothing a
  statement does reaches the original.
- **Oracle.** `-raw-schema model` applies the model to a scratch user,
  `STORM_SQLCHECK_<pid>`, dropped with `CASCADE` afterwards, which needs
  `CREATE USER`; an application account uses `-raw-schema live`. This meets
  the second of Oracle's two exit criteria in docs/STABILITY.md. The entry
  stays until a release meets both.
- **Types.** Both targets report less than a descriptor would. SQLite types
  are storage classes and an expression has none; go-ora reports an
  expression, a bare `NUMBER` and a `BOOLEAN` alike as `NUMBER(38,255)`. So a
  column names the kinds it can faithfully land in and the row field picks
  among them; a field outside them is refused naming the column's type.
- **Runtime.** `storm.RegisterValueScanner` registers a scanner over decoded
  values, which is what a generated SQLite or Oracle package emits for a
  `storm.SQL[T]`, and `Query` reads value rows for it.
- **Proof.** `internal/sqlitecheck` and `internal/oraclespike` generate a
  package from three declarations, write rows, read them back through the
  generated scanners, run the exec, and check a call one argument short is
  refused.

### Fixed

- `TestPreparedStatementCacheIsBounded` counted prepared statements across the
  whole server, so other packages' live tests could push it over its limit.
  It counts its own session now, and runs on MariaDB as well.

## v2.1.2 — 2026-11-30

### Changed: a stuck migration lock names its holder

- **`migrate.Auto` says which session holds the advisory lock** when it first
  logs that it is waiting and when it gives up: process id, application name,
  client address, when it connected and its state, read from `pg_locks` and
  `pg_stat_activity`. A stale lock — a pooler keeping a server connection, a
  connection the server has not noticed is gone, another replica — can be
  found and ended instead of guessed at. Best effort: nothing is added when
  the session cannot be seen.

## v2.1.1 — 2026-11-29

- **caduceus v0.2.0 is required**, by the root module and by
  `internal/sqlitecheck`, so the adapter's suite runs the driver an adopter
  builds.

### Fixed: an existing schema can now be adopted

Found by pointing storm at gateon's databases, which its own hand-written
migrations build on PostgreSQL and on SQLite.

- **`timestamp` without a time zone is bound and decoded.** It had no Go kind:
  `storm import` omitted every such column, and a NOT NULL one with no default
  refused the whole package because no INSERT could fill it. It is a
  `time.Time`, read by the timestamptz decoder and offered the same
  operators; `.WithoutTimeZone()` declares one, as `.Date()` declares a date.
  A UTC value is stored as its UTC wall clock whatever the session zone is,
  which the live test checks in an Asia/Jakarta session.
- **The SQLite differ compares what SQLite stores, not its labels.** Integer
  widths, float widths, and timestamp against timestamptz store identically,
  so a difference inside one of those groups is no longer a table rebuild. A
  unique constraint that was written without a name is matched by its columns,
  and a primary key column is NOT NULL, which SQLite's NULL-in-a-key quirk does
  not change. Anything that alters an answer still diffs, and a test holds
  each such case to that. A named constraint keeps its name.
- **An imported model compiles when a column has to be left out.** An index,
  unique or key over an omitted column named a field the struct did not have.
  It now goes to the NOT CARRIED OVER list. Imports also say
  `.WithoutTimeZone()` and `.Date()`, which a `time.Time` field does not mean by
  default.

## v2.1.0 — 2026-11-28

### SQLite: a fifth SQL target

storm now generates for, migrates and imports SQLite 3.45 and later.

- **Runtime.** `runtime/sqlitedrv` is the adapter, over `database/sql`. storm
  imports no driver; it is written and tested against `modernc.org/sqlite`,
  which is pure Go, so a build needs no cgo. `sqlitedrv.DSN(path)` turns on
  foreign keys, case-sensitive `LIKE`, a busy timeout, `BEGIN IMMEDIATE` and,
  for a file, WAL. Bulk loads are multi-row `INSERT`s, in one transaction
  when they go through the pool.
- **Codegen.** `storm generate -dialect sqlite`. Queries, relations,
  aggregates, unions, recursive loads, soft delete, upserts and bulk inserts
  are generated. Lists bind as one JSON array unpacked with `json_each`. There
  are no row locks, `LATERAL`, `DISTINCT ON` or data-modifying `WITH`, so the
  methods built on the last three are not generated. The lock modes add nothing
  to the statement.
- **Introspection.** `schema/sqlite` reads `sqlite_schema` and the pragmas,
  and `storm import -dialect sqlite -dsn app.db` prints the model a database
  implies. A storm-made database round-trips exactly.
- **Migrations.** `migrate.AutoSQLite`, `migrate.AutoSQLiteDB`,
  `migrate.ForSQLite` and `storm diff`/`storm verify -dialect sqlite`. Every
  change SQLite has no `ALTER` for is a table rebuild. A table's changes are
  merged into one rebuild, the destructive guard sees each step, and
  `PRAGMA foreign_key_check` runs before the commit, which is rolled back if
  any key points at nothing.
- **What does not port** is refused by `storm portable sqlite`: arrays,
  intervals, network addresses, ranges, numerics wider than 15 digits, and
  index methods other than B-tree.
- **Fixed for every value-shaped target:** a nullable `storm.JSON` field
  generated a call to a decoder that did not exist.
- **CI.** A `sqlite` job runs `internal/sqlitecheck`, the live suite, under
  `-race`.

## v2.0.0 — 2026-11-27

### Breaking: caduceus replaces pgx as the PostgreSQL driver

storm's PostgreSQL adapter now runs on
[caduceus](https://github.com/gsoultan/caduceus), a PostgreSQL driver with no
dependencies, and pgx is no longer a dependency of storm. This is a major
release, so the module path is now `github.com/gsoultan/storm/v2`.

To move a v1 application:

- Change the imports from `github.com/gsoultan/storm/...` to
  `github.com/gsoultan/storm/v2/...` and regenerate. Model declarations, the
  generated call surface and emitted SQL are unchanged.
- `runtime/pgxdrv` is gone. Use `runtime/caduceusdrv`:
  - `pgxdrv.NewPool(ctx, dsn)` plus `pgxdrv.Pool{P: pool}` becomes
    `caduceusdrv.NewPool(ctx, dsn)`, and the `*caduceusdrv.Pool` is the
    Executor and the `storm.DB`. `NewPool` reads pgxpool's `pool_max_conns`,
    `pool_max_conn_lifetime` and `pool_max_conn_idle_time` from the URL, so a
    URL written for pgxpool works.
  - `pgxdrv.NewPoolConfig` takes a `caduceusdrv.PoolConfig` (DSN, MaxConns,
    AcquireTimeout, MaxConnLifetime, MaxConnIdleTime, Database, RuntimeParams,
    StatementCacheCapacity, Tracer) in place of a `*pgxpool.Config`.
  - `pgxdrv.Tx{T: tx}` over `pool.Begin` becomes `pool.StartTx(ctx)`, or
    `pool.BeginTx(ctx, caduceus.TxOptions{…})` for an isolation level.
  - `pgxdrv.Conn{C: c}` over `pool.Acquire` becomes
    `pool.Acquire(ctx, func(c *caduceus.Conn) error { … })` with
    `caduceusdrv.Conn{C: c}` inside. A connection given back with a
    transaction open is rolled back, and one left mid-result or found dead is
    closed.
  - `caduceusdrv.Connect(ctx, dsn)` opens one `*caduceus.Conn` that storm can
    read from; `caduceusdrv.Options()` is the caduceus option set it uses.
  - A tracer is a caduceus `QueryTracer` (plus `BatchTracer` and
    `CopyFromTracer`), set as `PoolConfig.Tracer`.
  - `RegisterFastArrays` and the pgx exec-mode guard are gone: caduceus has
    one protocol, and caduceusdrv asks it for every column storm decodes in
    binary (`caduceusdrv.ResultFormat`), so the generated scanners read the
    same bytes they read over pgx.
  - storm's `Decimal`, `Interval`, `TimeOfDay`, `TstzRange` and `[]Decimal`
    arguments are sent in binary; `JSON` is sent as its bytes.
  - PgBouncer in transaction pooling mode: set
    `PoolConfig{StatementCacheCapacity: -1}`.
- `migrate.Auto` takes a `*caduceus.Conn` and `migrate.AutoPool` a
  `*caduceusdrv.Pool`. Schema introspection (`schema/pg`) reads through
  caduceus.
- MySQL/MariaDB, SQL Server, MongoDB and Redis are unchanged: their adapters
  were already storm's own wire code.

The benchmarks that compare storm with GORM, Bun, Ent, sqlc and raw pgx moved
into `bench/`, now a module of its own, so those rivals and pgx are never in
an adopter's dependency graph.

### Migrations: every schema change, in an order the server accepts

The differ now compares, and the plan now carries, changes it used to miss
entirely — each one a migration that looked complete and left the database
different from the model:

- **Primary keys** added, dropped or changed. The drop reads the key's name
  from the catalogue on PostgreSQL and SQL Server, which name an inline key
  themselves; Oracle has `DROP PRIMARY KEY`.
- **Renames**: `t.RenamedFrom("old")` and `t.Col(&f).RenamedFrom("old")`
  rename a table or column in place, keeping its rows, instead of a drop and
  an empty add. The keys and indexes naming it follow it, `Reverse` renames
  back, and a rename the database already has renders nothing.
- **Exclusion constraints** added, dropped or changed (PostgreSQL).
- **Comments** on tables and columns, including a new column's
  (PostgreSQL, the one back end whose introspection reads them back).
- **Generated columns**: a new expression is a drop and an add, with the
  column's indexes and constraints rebuilt around it; a column that stops
  being generated keeps its values with `DROP EXPRESSION` on PostgreSQL.
- **Identity and serial** added or dropped on an existing column, with the
  sequence moved past the rows the column already holds. SQL Server cannot
  alter IDENTITY, nor Oracle add one, and the plan says so as a destructive
  step.
- **Foreign keys** now compare `DEFERRABLE`.
- **Enum labels** are added where the model puts them (`BEFORE`/`AFTER`), not
  always at the end, and a reorder is reported rather than ignored.

And orders the steps so each one can run:

- An index or constraint on a column being dropped is dropped **before** the
  column. Every server drops them with the column, so the old order failed
  on the `DROP INDEX` that followed — and under `Concurrently` the index drop
  now stays in the transaction rather than running after the column is gone.
- Foreign keys go first and come back last, including one that did not
  change but references a key being replaced, and a new key on an existing
  table waits for the table it references to be created.
- Two dropped tables where one references the other drop the reference
  first.
- A view over a column being dropped or retyped is dropped before and
  recreated after (PostgreSQL refuses the ALTER under it), and views over
  views are created in dependency order, here and in `storm ddl`.
- SQL Server: `DROP COLUMN` drops the column's DEFAULT constraint first
  (error 5074), and an `ALTER COLUMN` takes the indexes, keys, CHECKs and
  DEFAULT bound to the column off and puts them back around it.

`migrate/converge_test.go` applies each kind of change to a live PostgreSQL,
plainly and online, and then its reverse, and requires that the next plan be
empty.

### Fixed: a primary key column named `key`

`Delete` took the key as a parameter called `key` and built the Row it hands
the delete hooks in a variable of the same name, so a table whose primary key
column is `key` generated a package that did not compile. The Row's variable
now takes a name no parameter has. MongoDB's generator had the same fault.

### Full-text search on MySQL and MariaDB

A `FULLTEXT` index could be declared and migrated, but nothing in the
generated API could query it. A text column covered by a single-column
`FULLTEXT` index now gets its own handle type, `FullTextCol`, with every text
predicate plus `Matches`, lowered to `MATCH (col) AGAINST (… IN NATURAL
LANGUAGE MODE)` and answered by the index (`type: fulltext` in the plan). No
other column gets it, so a `Matches` the server would refuse with error 1191
is a compile error. The term is bound. A `*` with no word beside it was error
1064 on MySQL 8.4 and MariaDB 11.4 even in natural-language mode, found by
fuzzing every one- and two-character mix of the operator characters; the
lowering turns `*` into a space on the server, which changes no match. Tested
by executing the generated package against both servers.
`WebSearch` is not offered, and boolean mode is not exposed: it ORs terms where
PostgreSQL's ANDs them, and one method should not mean two things.

## v1.12.2 — 2026-11-08

**This release should have been v1.13.0.** It adds API (hooks, `storm.sum`,
`storm diff -down`, `-replay`, `-dry-run`, online constraints), and
[docs/STABILITY.md](docs/STABILITY.md) keeps a patch release for bug fixes.
Nothing is re-tagged, because a published tag is never moved; the next
release that adds anything is v1.13.0.

### Hardening: wrong literals, a cancelled write that looked done, panics a server could cause

An audit against live PostgreSQL 16, MySQL 8.4, MariaDB 11.4, Redis,
MongoDB 7 and SQL Server 2022, with new fuzzers over every decoder family and
wire reader a server's bytes reach. Four fuzzers found panics on their first
run. Ranked by what a user would see:

- **`Lit(time.Time)` rendered as `NULL`** in every dialect, so a filter such as
  `Gte(&at, Lit(t))` was never true and a filtered count counted nothing. On
  MySQL, SQL Server and Oracle, `Lit(Decimal)` and `Lit(bool)` came out in
  PostgreSQL's spelling, a syntax error there. Each back end now renders
  literals in its own spelling.
- **SQL Server: a cancelled `Exec` returned success** with a partial row count,
  and a late cancel could kill the connection's next statement. Exec now reads
  the attention reply and returns the caller's context error; a cancelled
  Batch retires its connection.
- **MySQL and SQL Server scanners read schema drift as 0.** A NULL in a NOT
  NULL column, or an INT where the model says BIGINT, now returns
  `runtime.ErrShape`. A wider integer is still accepted, because MySQL widens
  computed integers to BIGINT.
- **PostgreSQL arrays:** an `int4[]` where the model says `int8[]` panicked, and
  a short `uuid[]` element was zero-padded. Both return `ErrShape`.
- **A hostile or corrupt server could crash or exhaust the client:** a MySQL
  length past MaxInt64, a SQL Server declared length that sized the
  allocation, a 14-byte Redis array header that allocated 1 GiB, and two
  MongoDB/BSON bounds errors. Each is bounded now and covered by a fuzzer
  (`FuzzBinaryRow`, `FuzzReadPLP`, `FuzzReadReply`, `FuzzReply`), and CI fuzzes
  every decoder on every push.
- **PostgreSQL index names** that collide across tables, or pass 63 bytes, are
  refused by `pgddl.Check` at build time instead of failing a migration
  partway.
- **MySQL:** a backslash in a declared text literal or enum label is refused at
  build time, because its meaning depends on the server's `sql_mode`.

Cost: the MySQL and SQL Server cancel watchers use `context.AfterFunc` instead
of a goroutine per statement (MySQL point query with a deadline: ~67 µs,
4 allocs → ~56 µs, 3 allocs), and redisdrv `Set` no longer copies the value.
The PostgreSQL hot path did not change.

### Migrations: integrity, rollbacks, a reproducible base, online constraints

Four additions to `storm diff` and one fix to what drift can see. Nothing
changes for a project that passes none of the new flags, except that `storm
diff` now writes `storm.sum` beside the files.

- **`storm.sum`.** `storm diff` records a hash of every migration file and one
  over all of them, the way Atlas's `atlas.sum` does. `storm verify -sum`
  (no database, no model) fails when a summed migration was edited, added or
  removed, and when two up migrations share a version — what two branches that
  each ran `storm diff` leave behind, and which file names alone do not
  conflict on. Both branches rewrite the sum's first line, so their merge
  conflicts in git. `storm diff` and `storm verify -pending` refuse a directory
  that disagrees with its sum; `storm sum` records a deliberate edit. A
  directory without one is not an error. The checker is
  `github.com/gsoultan/storm/migrate/sum`, stdlib-only, for a runner that wants
  to check at startup.
- **`storm diff -down`** writes a `.down.sql` beside every `.up.sql`, under the
  same version, for golang-migrate and every runner with its convention. The
  down is the differ run backwards (`migrate.Plan.Reverse`), not an inversion
  of each statement, so it is marked as carefully as an up: dropping a table
  the up created is `storm:destructive`. A concurrent index's down is
  concurrent and alone in its file too. PostgreSQL and SQL Server, tested by
  applying up then down on a live server and diffing empty.
- **`storm diff -replay`** builds the next migration on what the migrations
  directory produces, replayed into a scratch namespace, instead of on the
  live schema at `-dsn` — Atlas's dev database, Prisma's shadow database. A
  teammate's migration you have not applied, or a table made by hand while
  experimenting, no longer leaks into your file. PostgreSQL and SQL Server.
- **`storm diff -dry-run`** prints the files, up and down, and writes nothing.
- **Online constraints.** Under `-concurrently` (and `AutoOptions.Concurrently`)
  a foreign key or check added to a table that already exists is written
  `ADD ... NOT VALID`, and validated by `VALIDATE CONSTRAINT` in a file of its
  own (`_validate`) — the scan blocks no reader or writer there, where inside
  the ADD's transaction it would run under the ADD's lock. `migrate.Auto` runs
  each validation in a transaction of its own after the main one.
- **Fix: drift could not see a broken index or an unvalidated constraint.**
  A failed `CREATE INDEX CONCURRENTLY` leaves an index PostgreSQL marks
  invalid and never uses, and its definition matched the model, so `storm
  verify` passed over it. A foreign key added `NOT VALID` looked like the
  model's, and a check added that way was dropped and re-added under a full
  lock. Introspection now reads `indisvalid` and `convalidated`
  (`schema.Index.Invalid`, `ForeignKey.NotValid`, `Check.NotValid`): an
  invalid index is rebuilt, concurrently under `-concurrently`, and an
  unvalidated constraint the model declares is validated.

### Hooks: statement callbacks and lifecycle hooks

`runtime/hooks` (experimental) adds two kinds of callback. `hooks.Wrap`,
`WrapDB` and `WrapTx` decorate an Executor and call `Before` and `After`
around every statement it sends, for logging, tracing and metrics; `After`
gets the duration, the rows read or affected and the error, and `Before` can
refuse a statement. Every generated table package with a primary key, SQL and
MongoDB alike, now declares `var Hooks hooks.Lifecycle[Ins, Mut, Row]`, whose
`BeforeCreate`, `AfterCreate`, `BeforeUpdate`, `AfterUpdate`, `BeforeDelete`,
`AfterDelete` and `AfterFind` run around `Insert`, `Update`, `Delete` and the
full-row reads, with the caller's Executor so a hook writes in the caller's
transaction. See docs/API.md § 8d.

What it cost: about 70 generated lines per SQL table (3% of a typical
package) and 46 per MongoDB collection. An unset hook is a nil
check: `bench/ALLOCS` is unchanged, and against a fake driver `Delete` is
about 2 ns slower (33 → 35 ns, benchstat n=12) and `Update` is unchanged.

### Generated table packages are 7% smaller again

The predicate builder's per-column code moved into small runtime helpers. The
operator ids are `runtime.OpEq` and the rest instead of a 38-line constant
block in every package; `leaf`, `cursor` and `bindPreds` store and bind each
value through `runtime.Stash` and `runtime.Bind` (one line per column or arena
instead of six or three) and test operator classes with `runtime.ListOp` and
`runtime.ArglessOp`; `After` reads its ordering through `runtime.Keyset`; the
two After errors are `runtime.ErrAfterUnordered` and `runtime.ErrMixedOrder`;
the lowering's ident and row-comparison closures are `runtime.Pick` and
`runtime.RowCmpOps`; the four ORDER BY methods on a handle call one `ord`
helper and fit on a line. Internal comments that restated docs/GENERATED.md
are one line now. Committed SQL table packages: 54,037 → 50,014 lines (−7.4%,
about 180 lines per table). The SQL every package emits is unchanged, the
generated API is unchanged, and the allocation budgets in bench/ALLOCS hold.

### List reads size their result once

A generated `All`/`List`/`AllInto` — and the projection, aggregation, join,
`AllDistinctOn`, turns and `RETURNING` readers built the same way — now
pre-sizes its result slice from the row count the statement's last read
returned, as it already did for the string arena. Both are scaled down to the
call's `Limit`, because a statement is shared by every limit: a 20-row page of
a filter that was last read as a 1,000-row export no longer reserves the
export's arena. Measured on PostgreSQL 16 over loopback, median of six:

| | before | after |
|---|---:|---:|
| `List` of 1,000 rows (no slice passed) | 531 KB · 18 allocs | **181 KB · 7 allocs** |
| 20-row page after a 1,000-row read of the same filter | 50.7 KB · 12 allocs | **4.2 KB · 7 allocs** |
| `AllInto` of 1,000 rows into a reused slice | 41 KB · 6 allocs | 41 KB · 6 allocs |

`runtime.Stmt` gains `ObserveRead`, `ReadHint` and `runtime.Grow`; `SlabHint`
and `ObserveSlab` keep working, so a package generated before this release
behaves as it did. Regenerate to get the change.

### Other

- `docs/WHY-STORM.md`, a comparison page for teams deciding whether to adopt.
- Every Go source file carries a copyright and SPDX header.

## v1.12.1 — 2026-11-06

### Docs: getting started, and moving from GORM or sqlc

`docs/GETTING-STARTED.md` takes a new project from an empty module to a
generated, migrated, tested table. `docs/MIGRATING-FROM-GORM.md` is new, and
`docs/MIGRATING-FROM-SQLC.md` was brought up to date. No code changed.

### Go 1.27.3 is the minimum

`go.mod` now says `go 1.27.3`, and CI builds with it. On 1.27.0 and 1.27.1,
`govulncheck ./...` finds two standard-library vulnerabilities that storm's
own TLS handshakes reach — mydrv, mgdrv and msdrv: GO-2026-6607 (malformed
ECH outer extensions in crypto/tls, fixed in 1.27.2) and GO-2026-6809
(compromised intermediates in crypto/x509, fixed in 1.27.3). On 1.27.3 the
scan reports none. A module that requires storm on an older 1.27 patch is
asked to move to 1.27.3.

## v1.12.0 — 2026-11-02

### MongoDB: joins and unions

A declared join generates `<Name>Row` and `All<Name>` on the MongoDB query
as one aggregation: the call-site filter, then a `$lookup` and `$unwind` per
joined table, the declared `WHERE`, the declared order and the page. Each
lookup is an equality guarded against a NULL key, so a NULL joins nothing as
in SQL, and a soft-deleted table joins only its live documents. A declared
union is one aggregation too — the first branch's collection, the rest
`$unionWith`, `DISTINCT` a `$group` — generated as a function in the context
package, with its parameters and the cap on the merged rows. Equality joins
and predicates of a column against a literal or parameter are the subset;
CTEs, non-equality joins, expressions and `NOT` are refused by name.

### MongoDB: aggregations

A declared aggregation generates `<Name>Row` and `All<Name>` on the MongoDB
query, as one `$group` over the call-site filter: grouping by columns, and
`Count`, `CountOf`, `CountDistinct`, `Sum`, `Avg`, `Min` and `Max` over
columns, ordered as declared. Each answers as SQL does — a sum or average
over no values is NULL, an `int8` sum is a decimal, an integer or numeric
average is a decimal rounded half away from zero to six places, NULL groups
together and sorts last ascending, and with no grouping columns there is one
row even over no documents. Grouping sets, `HAVING`, `FILTER`, windows,
expressions, joins, a declared `WHERE`, parameters, and `min`/`max` of text
or an enum are refused by name.

### MongoDB: projections

A declared projection generates `<Name>Row` and `All<Name>`/`One<Name>` on
the MongoDB query, as on SQL: the same filter, sort and paging, with a
projection document of the declared fields only.

### MongoDB: storm.Embed

`t.Col(&line.Order).OnDelete(storm.Cascade).OnDocument(storm.Embed())`
stores a child's rows as an array in each parent document, with no
collection of its own. The child's generated package is parent-scoped —
`Of`, `Load`, `Add` (which reads the element back, server clock included),
`Replace` and `Remove`, each one command — and returns the errors SQL's
constraints would: `ErrForeignKeyViolation` for a missing parent,
`ErrUniqueViolation` for a key the parent holds. The parent's validator
checks the elements, an index on a child column becomes a multikey index on
the parent, and plans load embedded relations with one `$in`. What an array
cannot be — a nullable or non-cascading reference, uniqueness, CHECK, soft
delete, versions, nested embedding — is refused.

### MongoDB: relation loading

`codegenmongo.Options.Package` renders the context package the SQL
generator does: a plan per relation (`BookWithAuthor`) and per declared plan
(`AuthorShelf`, nested through `storm.Into`), each loading its relations with
one `$in` per relation — the same round-trip count as on SQL. A to-one
relation loads into a pointer, nil when the reference dangles, since MongoDB
enforces none. `storm generate -dialect mongo` passes it.

### MongoDB: CHECK constraints, partial indexes and defaults from SQL text

The new `compile/mgexpr` reads a small subset of SQL expressions and writes
it with SQL's answer: a `CHECK` becomes the validator's `$expr`, carrying
NULL through as UNKNOWN so a check fails only on FALSE, and a partial index's
`WHERE` becomes its `partialFilterExpression`. Comparisons, `AND`/`OR`/`NOT`,
`IS [NOT] NULL`, `IN`, `BETWEEN`, `LIKE`, `+ - *`, `length`, `abs` and
`coalesce` are in it; anything else is still refused, naming the construct.
Defaults may be parenthesised or cast to their own type, as PostgreSQL's
catalogue prints them. `runtime/mgdrv` no longer panics on a command nested
more than sixteen documents deep.

### MongoDB: ON DELETE CASCADE, SET NULL, SET DEFAULT and RESTRICT

A MongoDB server has no foreign keys, so these were refused. The generated
package now performs them, through the new `runtime/mgcascade`: the whole
reference graph below a collection is written into its package at generate
time, and `Delete`, `HardDelete` and `DeleteAll` check every `RESTRICT`,
act on the children — recursively — and then delete, in a transaction the
pool opens or the caller's `Tx`. A violation is
`runtime.ErrForeignKeyViolation`. `NO ACTION` stays unenforced, as does the
insert side; `ON UPDATE` actions are accepted only on a reference to the
parent's key, which cannot change. The cost is one read of the parent's
referenced values plus one command per child collection per thousand values.

### MongoDB: composite keys, arrays and json, versions, soft delete

The first of the constructs `storm portable mongo` refused, now generated —
each with SQL's answer, and each where MongoDB's own differs said in
`docs/DIALECTS.md`.

- **Composite primary keys** are the `_id` subdocument, in key order, with a
  `<table>_pkey` index for leading-column lookups. **Composite foreign keys**
  say how they are stored with the new `FKBuilder.OnDocument`.
- **Arrays** are BSON arrays (`Contains`, `ContainedBy`, `Overlaps`); **json**
  is the BSON value its text denotes (`Contains`, `HasAnyKey`, `HasAllKeys`,
  `IsEmpty`), with containment translated path by path so an array that holds
  a scalar does not contain it. GIN becomes a multikey or a wildcard index.
- **Version columns**, **`Inc`/`Add`** and **`IncWhen`**: every update is now an
  aggregation-pipeline update, so a value read and a value written are one
  command, a NULL counter stays NULL, and a bound string starting with `$` is
  a string.
- **Soft delete**: `Delete` marks, `HardDelete`, `Restore`, `WithDeleted`, and
  live-scoped UNIQUE as `partialFilterExpression: {"deleted_at": null}`.
- An `int8` literal default is written as a 64-bit integer and a float's as a
  double, which the validator requires; `runtime/mgdrv` reads canonical
  extended JSON's `$numberLong` in a command for it.

### MongoDB, as a back end (ADR-0004)

```go
func (b *Book) Schema(t *storm.Table) {
    t.Col(&b.Author).OnDocument(storm.Reference()) // required on MongoDB, inert on SQL
}
```

```sh
storm portable mongo            # every construct that does not port, with its line
storm ddl -dialect mongo        # the collections: $jsonSchema validators and indexes
storm generate -dialect mongo   # one package per model, the same API
```

- **The same generated surface** as the SQL targets' core: typed predicates,
  `Order`, `Limit`/`Offset`, `All`/`List`/`Each`/`Rows`/`One`/`Count`/`Exists`,
  `Create().Insert`, `Insert`, `Mutate().Update`, `Delete`, `UpdateAll`,
  `DeleteAll`, `InsertAll`, `runtime.InTx`. The statements are MongoDB command
  documents written at generate time by `compile/mongo`, keyed on the same
  token stream, so a shape compiles once whatever its values.
- **SQL's answers, not MongoDB's.** `NotEq` and `NotIn` do not match a null
  field, as `<>` does not; a nullable UNIQUE admits many documents without the
  key, as PostgreSQL's does; the text matches bind escaped literals; `Insert`
  is an insert that fails on a duplicate key and reads the stored row back,
  `now()` from the server's clock. `Not` is not generated: `$nor` disagrees
  with SQL's `NOT` over a null, and no lowering makes them agree.
- **`runtime/mgdrv`**, a stdlib-only client: OP_MSG, SCRAM-SHA-256, TLS, a
  bounded pool, cursors with `getMore`/`killCursors`, transactions on a pinned
  session, cancellation. `runtime/bsondec` decodes its rows. A duplicate key is
  `runtime.ErrUniqueViolation` with the index's name; a validator failure is
  `runtime.ErrCheckViolation`; a write conflict is `runtime.Retryable`.
- **Refused at generate time, by name**: a reference without `OnDocument`,
  cascading actions nothing would perform, composite keys, SQL-text defaults,
  checks and partial indexes, arrays and json (next), soft delete, plans,
  projections, aggregations, joins, unions and the rest — the list is in
  `docs/DIALECTS.md`.
- **What it costs.** Timestamps are milliseconds. Ascending order puts NULLs
  first. `Batch` is a round trip per statement and `InsertAll` one per
  thousand documents. The client talks to one server — a primary or a mongos —
  and refuses a URI asking for topology discovery. The Mongo path holds no
  allocation budget yet: predicate values are boxed.
- `examples/library` is a model generated for MongoDB, run end to end in CI
  against MongoDB 7 by `scripts/check/mongo.sh`, a new `mongo` job.
- `runtime.NewUUIDv4`, for `gen_random_uuid()` on a target with no generator.

### Redis: a query result cache (experimental)

```go
cached := qcache.New(pool, redisdrv.Open(redisdrv.Options{Addr: "cache:6379"}), qcache.Options{})
list, err := product.New().List(qcache.For(qcache.Scoped(ctx, tenant), time.Minute, "products"), cached)
err = cached.Invalidate(ctx, "products")
```

- **`runtime/qcache`** decorates the `Executor` port with a read-through
  cache. A read is cached only when its context is marked with `For` (TTL and
  tags), keys include the caller's scope and are refused without one, a
  result is stored only when read to the end, and `Invalidate` bumps a tag's
  generation rather than deleting entries. A Store failure is a miss, never a
  failed query. Generated packages are unchanged.
- **`runtime/redisdrv`** is a stdlib-only RESP2 client (TLS, AUTH, SELECT,
  bounded pool, per-command deadlines) that satisfies `qcache.Store`. Any
  other client can satisfy the three-method interface instead.
- An unmarked read through the cache allocates nothing. CI runs the client
  against Redis 7.4. [docs/CACHING.md](docs/CACHING.md) has the contract.

## v1.11.0 — 2026-10-31

### `storm watch`: no lost saves, and no regenerate for a handler edit

- **A save made while generation ran was lost.** After generating, the
  watcher re-read the tree and took that as its baseline, so an edit saved
  during the seconds a `go run` takes was never generated. The baseline is
  now the tree as it was before generating.
- **Only edits that can change the output regenerate.** That is a file in a
  package with a model, query or union, a module package one of those
  imports (where a mixin lives), `go.mod`/`go.sum`, or a file that newly
  imports storm. Editing an HTTP handler or a test no longer costs a full
  generate.
- **`go.mod` and `go.sum` are watched**, so bumping storm regenerates.
- **`storm generate` leaves unchanged files alone** and writes changed ones
  through a temporary file and a rename. Identical output no longer moves
  every mtime (which made gopls reload every table package and restarted
  live-reload tools on each save), and a run that dies part way leaves no
  half-written file. The summary line counts what was unchanged.

### `Rows`: a read you can range over, and `List`

```go
for r, err := range user.New().Where(user.Status.Eq("active")).Rows(ctx, ex) {
    if err != nil {
        return err
    }
    ...
}
```

`Rows` is `Each` as an iterator: the same constant memory and the same
allocations (6 for 50 rows against PostgreSQL 16). Breaking out of the loop
closes the result; a query error is yielded once with a zero row. `List(ctx,
ex)` is `All(ctx, ex, nil)`. Regenerate to get both.

### Generated comments state the contract; the reasoning moved to docs

Each table package repeated the same design rationale once per table. Doc
comments now say what a method does, refuses and returns, and
[docs/GENERATED.md](docs/GENERATED.md) carries the reasoning once. Committed
generated packages went from 65,896 lines to 61,636 (6.5%), with no change to
any statement, signature or warm path.

### Allocation budgets are a CI gate

`scripts/check/allocs.sh` runs storm's own benchmarks and compares allocs/op
exactly against `bench/ALLOCS` (43 budgets). Before, CI only checked that the
benchmarks still ran, so an extra allocation on the warm path would have
shipped green. A budgeted benchmark that does not run (no server) fails the
gate. `make check` runs it too and needs `STORM_MYSQL_ADDR`.

## v1.8.0 – v1.10.0 — 2026-10-29 to 2026-10-30

### MySQL and MariaDB: five production bugs, found against real servers

`runtime/mydrv` was stress-tested against MySQL 8.4 and MariaDB 11.4 — values
across every protocol size boundary, non-UTC zones, server-side kills, and a
server restart under 16 concurrent goroutines. Five failures, all fixed, each
with a test that fails on the previous release on both servers:

- **A bound value of 64 KiB or more was silently truncated.** Its length was
  written with two bytes, so the server took it modulo 65,536: a
  70,000-byte document was stored as its first 4,464 bytes, with no error.
  This includes the JSON document an `In` list is bound as, so a large key
  list reached the server cut short. All four length widths are written now.
- **A value or row of 16 MiB or more broke the connection.** Packets are now
  split on write and reassembled on read, as the protocol requires. A value
  past `max_allowed_packet` reports the server's error 1153 by number instead
  of "broken pipe".
- **The pool never recovered from a server restart or failover.** An I/O
  failure did not mark its connection broken, so the pool kept handing out
  dead sockets: after a restart, the old code failed 18,943 statements in a
  minute and was still failing when the test stopped. Now any failure that
  leaves the socket unknown discards the connection, and a connection idle
  for more than a second is probed (a read that waits at most 1 ms)
  before it is reused. A connection the server killed costs no statement.
- **Times depended on two time zones.** A bound `time.Time` was written as
  the wall clock of its own zone, and `CURRENT_TIMESTAMP(6)` — what `now()`
  lowers to — in the server's. DATETIME is read back as UTC, so both were off
  by the zone's offset. Times are bound in UTC, and every session runs with
  `time_zone = '+00:00'`, set in the round trip that already sets the
  character set. **Behaviour change:** a DATE bound as a non-UTC midnight now
  stores the UTC date, which is the day before east of Greenwich. Bind dates
  as UTC midnight, which is what storm reads them back as.
- **`Pool.Close` could race a release** and leave an open connection in the
  idle set with nothing left to close it.

Also: a malformed column definition from the server is an error, not a
panic; a connection lets go of a buffer that one large value grew past
1 MiB; and the packet header no longer escapes to the heap, so a 200-row
query costs **1 allocation, not 214** (`BenchmarkQuery200x8`).
`TestQueryCostsAboutOneAllocationPerRow` now fails above 0.1 per row.

### Smaller generated packages, same code paths

Every table package is 10–25% shorter, the widest the most: the 18-column
`internal/planspike` user table went from 5,594 lines to 4,182, and the
committed packages from 74,232 lines to 65,896. Nothing an adopter calls
changed, and nothing on the warm path did either: the SQL is the same, and
re-measured, the warm builder is still 0 allocations and a read of one row or
of 1,000 still 6 (`BenchmarkGenGetOne`, `BenchmarkGenScan1000`).

- The predicate fragment tables are keyed by operator (`opEq: {A: ...}`), so
  an operator a column does not take is absent rather than a `{},` line.
  That was 34 lines per column, twice over for a table that joins.
- Switch arms with identical bodies share one `case 0, 3, 7:` — the arena
  stores in `leaf` and `bindPreds` repeat per column of a type.
- One line per column in `orderTable`, one row per target for the upsert's
  assignable columns, and one `insertArgs`/`updateArgs` per package where
  four write paths each had their own copy of the per-column switch.

What did not move, and why: the column-independent terminals (`AllInto`,
`Each`, `Count`, ...) are still emitted per table. Routing their row loop
through a shared generic helper means calling the scanner through a function
value, which escape analysis cannot see into, so the caller's `Slab` moves to
the heap and every read gains an allocation.

### `HasPrefix`, `HasSuffix` and `Contains`: text matches that take text

`Like` takes a pattern, so a search box wired to `Title.Like(q + "%")` lets
whoever types `%` read every row, and every caller had to remember to escape
`%` and `_` themselves. Text columns now have three operators whose argument
is the literal text: the wildcards (and SQL Server's `[`) are escaped on the
server, around the one bound value, under `ESCAPE '!'` on every back end.
Nothing is built in Go, so the warm path still allocates nothing. Each back
end's lowering is evaluated by a real server against a subject holding every
wildcard: PostgreSQL in `internal/planspike`, MySQL and MariaDB in
`internal/myquerycheck`, SQL Server and Oracle in their spikes.

### `Each`: a read in constant memory

`All` holds the whole result until it returns. `Each(ctx, ex, fn)` decodes one
row at a time into a value it hands to `fn`, and retires its string arena
every 64 KiB rather than resetting it, so a row `fn` keeps stays intact and a
read of any length holds one row and about 64 KiB of text. An error from `fn`
stops the read and is returned unwrapped. Over the bench's 1,000 rows it is 6
allocations and 40 KiB, the same as `AllInto` into a buffer the caller already
owns (`BenchmarkGenEach1000` beside `BenchmarkGenScan1000`), without the
caller having to own one.

### A nil value of a NOT NULL JSON column writes JSON null

A NOT NULL json column's Go value is a byte slice, and a nil one bound as SQL
NULL, which the column refused. It now writes the JSON document `null`
(`runtime.JSON.OrNull`), which unmarshals as nil did. Nullable JSON columns
are unchanged: nil is still SQL NULL.

### `FillNulls`: tightening a column that holds NULLs

`t.Col(&m.F).FillNulls(expr)` says what the rows already NULL become when a
migration makes the column NOT NULL. The plan sets it on them and then adds
the constraint, in one transaction, so the step is no longer destructive.
Declaring it on a nullable column is a build error.

### `ForNoKeyUpdate`: a row lock that leaves a child insert alone

`FOR UPDATE` on a parent row blocks every insert of a child that names it,
because the child's foreign key takes `FOR KEY SHARE` on the parent. A
transaction that locks a parent to change it while another adds a child
deadlocks the moment either then waits on the other. `ForNoKeyUpdate()` takes
the lock PostgreSQL's own `UPDATE` takes when no key changes: writers still
queue, the child insert does not. MySQL, SQL Server and Oracle have no such
lock and take their update lock.

### `pglock`: advisory locks, one statement each

`pglock.TryLock`, `Lock`, `Unlock`, `UnlockAll` and `TryLockXact` run
PostgreSQL's advisory lock functions through any `Executor`. A session lock is
the session's, so run them on a connection held for the life of the lock
(`pgxdrv.Conn`), not on a pool: on a pool, `Unlock` lands on another session,
answers false and lets go of nothing. PostgreSQL only.

### `pgstat`: which session waits behind which

`pgstat.Backend` names the session an `Executor` runs on and the schema it
works in, `pgstat.Sessions` lists the database's other sessions with what each
waits for, who it waits behind and the relation locks it holds or waits for,
and `pgstat.Terminate` ends one. For tests and diagnostics about concurrency.
`pgstat.DatabaseSize` and `pgstat.TableSizes` read what the database and each
table of a schema take on disk, indexes and TOAST included. PostgreSQL only.

### Automigrate leaves other tables alone on request

`AutoOptions.DeclaredOnly` (and `Options.DeclaredOnly` for `ForWith`) leaves
every table the model does not declare out of the plan: not dropped, not
compared. For a model that shares its schema with tables it does not own,
which without it were a DROP that refused the whole plan.

### Aggregations over a joined table and a JSON array's elements

An aggregation can `Join(&model, &m.Relation)` the table a foreign key
references, range over a JSON array column with `Elements(alias, &m.Col)`, read
an element's field with `Field(alias, key)`, and filter on all of them with a
declared `Where`, ANDed with the call site's predicates. One statement, as
before. PostgreSQL only; the other back ends refuse the declaration.

### Joins: narrowed CTEs, composite keys, self-joins

`WithWhere(alias, model, aggregate)` declares a CTE the call site narrows. A
join with one is run by a composer in the context package,
`store.<Model><Join>(q, ctes...)`, with `All` and `Count`: one statement, each
CTE's predicates bound in its own WHERE and the join's own predicates and
paging after them. PostgreSQL only.

`JoinOn.And` joins on several columns, `InnerAs` and `LeftAs` attach a table
under an alias (a table joined to itself), and a join's `Where` takes
`ColOf(alias, column)` and scalar functions such as `Coalesce`.

Fixed: a CTE over a soft-delete table aggregated its marked rows too. It now
leaves them out, as the aggregation's own read does, unless the aggregation is
`AcrossDeleted`. A table joined under an alias was rendered as the alias twice;
no declaration could reach that before `InnerAs`.

### `FirstOf`: a group's first value in a declared order

An aggregation can take `FirstOf(&f, "As", a.Over().OrderByAsc(...))`: the
group's value of `f` from its first row in that order, nullable, and filterable
like any aggregate. PostgreSQL spells it `(array_agg(f ORDER BY …))[1]`; the
other back ends refuse it. Windows and first values gain
`OrderByAscNullsFirst` and `OrderByDescNullsLast`.

### `AllTurns`: a read that takes turns by group

A table declared `t.TakesTurns(&f)` gets `Query.AllTurns(ctx, ex, groups, from,
n, dst)`: each group's first rows, numbered in the query's order, every group's
first turn ahead of anyone's second, in one statement. The groups are chosen by
`groups`' predicates and found a seek at a time along the column from `from`,
wrapping, at most `n`; a nullable column's rows with none are one more group.
The fair queue claim, which was a recursive CTE written by hand. PostgreSQL
only.

### Fixed: a list predicate with no values

`In`, `NotIn`, `Contains`, `ContainedBy`, `Overlaps` and `TextLikeAny` called
with no values bound a nil slice, which the driver sends as NULL. `NotIn()` then
matched no rows instead of every row, and `Contains()` none instead of all, as
its doc comment says. The generated predicate now binds the empty array
(`runtime.List`). Every package regenerates; no allocation is added.

### `UpsertWhere`: an upsert whose update is guarded

A table declared `t.GuardsUpsert()` gets `Ins.UpsertWhere(ctx, ex, q)`: the
`ON CONFLICT … DO UPDATE` carries a `WHERE` from `q`, read from the row already
there with every column qualified by the table, so a heartbeat that rewrites a
row only when it is stale is one statement. PostgreSQL only.

### `LockTables` and `LockTimeout`

A table declared `t.Lockable()` gets a `Table<Name>` in its context package,
and `LockTables(ctx, ex, mode, tables...)` is `LOCK TABLE a, b IN <mode> MODE`:
a sweep that must not race the writers of two tables waits for them and holds
new ones off until it commits. `LockTimeout(ctx, ex, d)` bounds every later
lock wait of the transaction, and ends with it. PostgreSQL only; every
PostgreSQL context package gains `LockTimeout`.

### `AllDistinctOn`: the first row of each key

`q.Order(a.Asc(), b.Asc(), at.Desc()).AllDistinctOn(ctx, ex, 2, nil)` is
`SELECT DISTINCT ON ("a", "b") …`: one row for each value of the order's first
two terms, the newest. A terminal rather than a modifier, so no count, probe or
write has to refuse a state it cannot honour. The keys are read from the order,
so PostgreSQL's rule that they lead the ORDER BY holds by construction.
PostgreSQL only; every PostgreSQL package regenerates.

### A guarded increment: `IncWhen`

`t.Col(&j.Retries).IncWhen(&j.Status)` gives the generated `Mut` an
`IncRetriesWhenStatus(v)`: `retries = retries + CASE WHEN status = $n THEN 1
ELSE 0 END`, which counts only when the row, as it stands before the write,
holds `v`. A claim that counts taking over a running job as an attempt is then
one `UPDATE`, rather than raw SQL or a read and a write. Every back end spells
it; `Update`, `UpdateOp`, `UpdateAll`, `Take` and the composed writes bind it.

Each guard takes an expression bit above the columns' in the statement key, so
a table without one generates byte-for-byte what it did, and a table's
updatable columns plus its guards must fit the 64-bit mask.

### A JSON document read as its text

A jsonb column gains `TextLikeAny(patterns...)` and `IsEmpty()`. The first
matches the document's text against any of a list of `LIKE` patterns, with a
missing document read as the empty string; the list is one bound value, so
the number of patterns never changes the statement
(`COALESCE("col"::text, '') LIKE ANY($1)` on PostgreSQL, `JSON_TABLE` on MySQL
and MariaDB, `OPENJSON` on SQL Server). The second holds when the document is
missing, the JSON null, or an empty array or object, and binds nothing. They
are what a list of names kept as a JSON array is asked ("does it name this
person", "does it name nobody") without raw SQL. Refused on Oracle, where the
empty string is NULL.

A nullable text column gains `IsNullOrEmpty()`: `COALESCE("col", '') = ''`,
one predicate where `Any(IsNull(), Eq(""))` was two, so it fits inside an
`And` group (which takes no disjunction). On Oracle, where the empty string is
NULL, it is `IS NULL`.

Three new operator ids shift the generated `op…` constants, so committed
packages regenerate. The bind loop now skips every argument-less operator by
reading the operator table, rather than naming `IsNull` and `IsNotNull`.

### A bounded purge: `DeleteBatch`

On a table that asks for `t.Takes()`, `Query.DeleteBatch(ctx, ex)` removes
exactly the rows the query would read (its predicates, order, `Limit` and row
lock) in one statement, and reports how many: `DELETE FROM "t" WHERE ctid =
ANY(ARRAY(SELECT ctid FROM "t" WHERE … LIMIT $n))`. On a soft-delete table it
is `HardDeleteBatch`, which, like `HardDeleteAll`, purges marked rows and live
ones alike. A sweep repeats it until a run removes fewer than its limit, so no
one statement holds a large table's locks for the whole purge. No predicate is
`runtime.ErrUnfilteredWrite` and an `Offset` is `runtime.ErrPagedWrite`.
The semi-join composer of such a table has it too
(`store.JobNotHavingIncidents(q, incident.Status.NotEq("resolved")).HardDeleteBatch(ctx, ex)`),
purging the parent rows the probes select; there a row lock is refused as
well. PostgreSQL only for now.

### A probe through a to-one reference, and `Take` over a probe

`t.Probes(&d.Webhook)` gives an owned to-one reference the semi-join
composers a to-many relation has without asking:
`store.DeliveryHavingWebhook(q, webhook.Active.Eq(true))` and its
`NotHaving` twin, correlated on the referenced table's key, with that table's
soft delete applied. A to-many, link or unowned field named there is a
generation error.

Every semi-join composer of a table with `t.Takes()` gains `Take(ctx, ex, m,
dst)`: the table package's claim, bounded by the composed read, so "the oldest
pending delivery whose webhook is active, skipping locked rows" is one
`UPDATE … WHERE id IN (SELECT … FOR UPDATE SKIP LOCKED) RETURNING …`. An
`Offset` is `runtime.ErrPagedWrite`. The table package gains the seam
`Mut.TakeHead(q)`. PostgreSQL only.

### Probes on matching columns, and `UpdateAll` over a probe

`t.ProbesOn(name, &target, &own, &theirs, ...)` declares a semi-join no
foreign key describes, correlated on every pair of columns, with the target's
soft delete applied; the context package gains `<Model>Having<Name>` and
`<Model>NotHaving<Name>` with every composer method. Every semi-join composer
gains `UpdateAll(ctx, ex, m)`, the parent's set-based write bounded by the
composed read. The table package gains the seams `Mut.UpdateHead()` and
`Query.Shaped()`, and `UpdateAll`, `Take` and the composers now share one
cached `UPDATE … SET` head per assignment mask. `ProbesOn` is PostgreSQL only.

### Reading the marked rows, where the model says so

`t.ReadsDeleted()` on a soft-delete table generates `Query.WithDeleted()`:
`All`, `One`, `Count`, `Exists`, `Take` and the declared projections then read the marked rows as well,
so a restore by key is one `Take` that clears the mark. Every other terminal
refuses a widened query. A table that does not declare it is unchanged, and
declaring it on a table without `SoftDelete` is a build error. Every package's
`All`, `Count` and `Exists` now pick their statement through an unexported
method, so committed packages regenerate.

### A declared aggregation over a probe

Every semi-join composer gains `All<Aggregate>(ctx, ex)` for each of the
parent's declared aggregations that takes no parameter: the predicates and
probes filter the rows that go into the groups, in one statement. An `Order`,
`Offset` or row lock on the composed query is the new
`runtime.ErrGroupedRead`. The table package gains the seams
`<Aggregate>Pieces()`, `Scan<Aggregate>` and `Query.Ordered()`.

## v1.7.0 — 2026-10-28

### A write after a step, in one statement

`Query.UpdateAllStep(m)` and `Query.ExistsStep()` make a `runtime.Step`: a
write, or an existence probe, that runs ahead of another table's
`Query.UpdateAllAfter(ctx, ex, step, m, t)` in one statement
(`WITH "_storm_step" AS (…) UPDATE …`). The new per-table `Tally` says what
the step's rows move (on a table whose `Schema` calls `t.Tallies()`): `Add…()`/`Subtract…()` by how many there were,
`Set…IfNone(v)` only when there were none, and `OnlyIfAny()` to write nothing
otherwise. It is how a child write and its parent's counters move together
without a transaction around two round trips. PostgreSQL only;
`runtime.SpliceSectionsFrom` and `runtime.HashString` support it, and `Tally`
joins the reserved package names.

### `INSERT … SELECT` from a query or a semi-join

The context package gains `Insert<Table>Per<Field>(ctx, ex, ins, q)` for each
owned to-one reference a table names with `t.InsertsPer(&field)`: one row per row
`q` selects, the reference filled from its key and the other assigned columns
of `ins` carried alike, in one statement that reads nothing into Go. Each
semi-join composer of the target gains the same as a method. The table
package's seams gain `Ins.SelectHead`, `Query.Locked` and `Query.Paged`.
PostgreSQL only.

### `Take`: an `UPDATE` of the rows a read selects

`Query.Take(ctx, ex, m, dst)` writes `m` to the rows the query would return —
predicates, order, `Limit` and row lock — and returns them as written, in one
statement: `UPDATE … WHERE key IN (SELECT key … LIMIT n FOR UPDATE SKIP
LOCKED) RETURNING …`. It is the queue claim without a transaction around a
read and a write. A table asks for it with `t.Takes()`. PostgreSQL, one-column
keys; `Offset` is refused.

### `Add…(n)` on a counter

A `NOT NULL` integer column's `Mut` gains `Add<Col>(n)`, which writes
`col = col + $n` and so lands every concurrent writer's amount, as `Inc<Col>`
does for one. It works in `Update`, `UpdateOp` and `UpdateAll`, and `Update`
reads the new value back where the back end can return rows. The column is
marked with both its dirty and its expression bit, a pair no other setter
produces, so the statement cache key is unchanged. A table with no such column
generates byte-for-byte as before.

### A semi-join leaves the parent's deleted rows out

`XHavingY` and `XNotHavingY` on a soft-delete parent returned and counted its
marked rows: the composer is built in the context package, which spliced the
parent's statement without the predicate every read in the parent's own
package carries. The child's predicate was already in the `EXISTS`. A fix to
the generated SQL only; the API is unchanged.

### A plan over a reference with no foreign key loads a missing target as nil

A reference declared `AcknowledgeNoFK` can name a row that is not there: it was
deleted, or it lives in another database. Its plans — `XWith<Field>` and a named
plan's member — now load it into a pointer and leave it nil when the row is
missing. Before, the read failed with "references a missing row", an error
that is right only where a foreign key makes the missing row impossible.

Breaking for code that reads such a plan's field: it changes from `child.Row` to
`*child.Row`. A reference with its foreign key generates as before.

## v1.6.0 — 2026-10-26

### An aggregation can read the soft-deleted rows, where the model declares it

`a.Named(...).AcrossDeleted()` makes one declared aggregation read every row of
a soft-delete table, marked or not, the way `UniqueAcrossDeleted` makes a
constraint cover them. Call sites still cannot widen any read; the exception is
written once, in the model. It is for figures such as the highest version a
unique key has handed out. On a table without `SoftDelete` the build refuses
it. Additive; every existing aggregation is generated as before.

## v1.5.0 — 2026-10-26

### A reference to a model can leave its foreign key out

`t.Col(&h.Instance).AcknowledgeNoFK("<why>")` on an ordinary reference keeps the
field typed (`Instance ProcessInstance`), keeps the column, its type and its
index, and keeps the relation for loading and joins, but declares no foreign
key. Until now a model that deliberately left a key off had to hold a bare
`storm.UUID` instead. The reason is recorded on `schema.Relation.NoFK`.
Combining it with `OnDelete`, `OnUpdate` or `ConstraintName` on one column fails
the build. Additive; nothing that built before builds differently.

### A set-based purge for soft-delete tables

A soft-delete table's package gains `Query.HardDeleteAll`: one `DELETE` over
every row the query matches, marked deleted or not, the set-based form of the
per-row `HardDelete`. `DeleteAll` still only marks. It refuses what `DeleteAll`
refuses: no predicate (`runtime.ErrUnfilteredWrite`), and `Limit`, `Offset` or a
row lock (`runtime.ErrPagedWrite`). Until now that purge had to be written as
`storm.SQLExec`. Additive; tables without soft delete are unchanged.

### Array parameters leave room for the parameters after them

The fast `uuid[]`, `int8[]` and `text[]` encoders grew pgx's parameter buffer to
the array's exact size, so the next scalar parameter (a `LIMIT`, a key) made
append double the buffer and copy the whole array again. They now leave 256
bytes of room. For 2,000 ids followed by one `LIMIT`: 38.1 µs to 13.8 µs,
96 KiB to 40 KiB and 3 to 2 allocations per encode. No change on the wire.

## v1.4.0 — 2026-10-21

### Type changes PostgreSQL has no cast for, and reviewed index replacements

A model that once kept lists and documents as JSON in text can now move them to
arrays and jsonb through automigrate and `storm diff`, with no hand-written
migration:

```go
t.Col(&m.Labels).Default("'{}'").ConvertFrom(storm.JSONText)
```

- **`ColBuilder.ConvertFrom(storm.JSONText)`** reads the old text through
  `USING`: an array becomes the array, element by element, and `''` or `null`
  becomes the new default. The old default is dropped first and the new one set
  after, because PostgreSQL refuses a type change whose default does not cast.
  Arrays go through a `pg_temp` function the plan creates and drops beside the
  change, since `USING` refuses a subquery. A value that is not JSON fails the
  migration, which applies nothing; so the step is not destructive. It renders
  nothing while the type stays the same, and is PostgreSQL-only.
- **`migrate.Change.Object`** says what a step works on (`ObjectIndex`,
  `ObjectCheck`, `ObjectColumn`, ...), and **`AutoOptions.Accept`** lets through
  the destructive steps it returns true for. A server whose reviewed plan
  replaces indexes accepts `ObjectIndex` and still has a dropped column refused.
- **`pgxdrv.Pool.DatabaseSize`** reports `pg_database_size`, for a usage page
  that would otherwise need a raw statement.

## v1.3.0 — 2026-10-19

### Transactions you write once, for every database

`runtime.Tx` and `runtime.DB` name the two things a caller holds when they own
a transaction, and `storm.InTx` runs one:

```go
err := storm.InTx(ctx, pool, func(ex storm.Executor) error {
    // every generated call takes ex
})
```

It commits when `fn` returns nil and rolls back when it returns an error or
panics; `fn`'s error wins over the rollback's. Every adapter starts one the same
way, `pool.StartTx(ctx)`, so a repository method that takes a `storm.DB` runs on
PostgreSQL, MySQL, MariaDB, SQL Server and anything behind database/sql. The
`Executor` port is untouched: still four methods, and a decorator still
implements four. [ADR-0011](docs/adr/0011-a-transaction-contract-beside-the-port.md)
has the reasoning.

- **`runtime/sqldrv`** gains `Pool` (`NewPool(db)`), a database/sql pool that
  can start transactions, and `Tx` (`NewTx(tx)`) for a caller who began one
  with their own `*sql.TxOptions`.
- **A second commit is `runtime.ErrTxDone`** on every adapter, and a rollback
  after a commit is nil, so `defer tx.Rollback(ctx)` beside a commit is safe.

**For anyone upgrading:** mydrv's and msdrv's `Begin` are unchanged and still
return their own `*Tx`; `StartTx` is new beside them. Their `ErrTxDone` is now
`runtime.ErrTxDone`, so comparing against it and `errors.Is` work as before, but
its message reads "storm: the transaction has already finished" instead of
naming the adapter.

### Sharding, with the key in the type system

`t.ShardKey(&o.TenantID)`, and `runtime/shard`. A sharded
model's generated calls take `shard.Bound`, an executor already resolved to one
shard, so

```go
os, err := order.New().StatusEq("open").All(ctx, pool, nil)
```

**does not compile**. That is the only place the check can live. Every other
storm rule has a server behind it as a backstop — a bad index fails at
`CREATE`, a bad predicate at `PREPARE`, a violated constraint at `INSERT`. A
query sent to the wrong shard fails at nothing: each shard holds an ordinary
table whose constraints are all satisfied, the read returns rows, and the write
lands somewhere the row will never be found again.

Three locators: `Jump` (jump consistent hash — growing 4 shards to 5 moves
about 1/5 of the keys, asserted over 20,000 of them, where modulo moves 4/5),
`Modulo`, and `NewTable` for multi-tenant lookup, where a typo is `ErrNoShard`
rather than a real shard and a silently empty result.

**Routing costs about 16 ns and allocates nothing** — `Set.For` on a uuid key,
median of six runs re-measured on 2026-09-27, against a query that costs
hundreds of microseconds. It
did not start that way. The benchmark found 24 B and 1 alloc per call, on a
path taken by every query against every sharded table, *after* the package
documentation had already claimed routing allocated nothing: returning a
`Bound` boxes a struct, and a struct wider than a word cannot live in an
interface without escaping. A `Set` now builds one `Bound` per shard at `New`
— a bound is immutable once the Set holds the executor — which took `For` from
48.9 ns to 25.7 ns as measured then, and `TestRoutingDoesNotAllocate` keeps
it there. The key
itself never allocated: it is a comparable struct rather than an `any`, and
the FNV-1a is written out rather than taken from `hash/fnv`, whose
`Write([]byte)` would make hashing a string allocate.

**Migrating a shard set is a loop you write, and there is no `Set.Migrate`.**
`migrate.AutoPool` takes a `*pgxpool.Pool` and a `Set` holds `runtime.DB`, so
migration happens before a `Set` exists, while the caller still holds the
pools they are about to hand over. `Auto` takes an advisory lock per
*database*, so several instances racing to migrate one shard is safe; nothing
makes four shards atomic with each other, and a rollout that dies after shard
1 leaves shards 2 and 3 on the old schema serving reads that succeed. Proven
against two real databases, including that a second pass applies nothing.

**A sharded example, and the codegen bug it found immediately.**
`examples/tenants` is the first in-tree model with a shard key AND a relation
— and a relation is what makes the context package emit a plan type. Plans
took a plain `runtime.Executor` while calling into methods that require a
`shard.Bound`, so the generated package **did not compile**. The cause: the
context file has no single driving table, so `execType` had nothing to read
there. It now scopes to the plan's parent for the whole emission, including
every member loader it recurses into — one executor is threaded through the
chain, and a sharded parent's `Bound` satisfies an unsharded child's
`Executor` while the reverse is already refused at build time. The codegen
fixture gained a relation so it can see this class at all.

The example is also the only place the **generated** sharded API is exercised
against real databases: everything else tests routing through raw SQL on a
`Bound`. It covers the query builder, the writes, `ShardKeyOf` agreeing with a
hand-built key, a reference table read from the parent's shard, and the
generated unit refusing a second one.

The sharding suite now runs against **two real PostgreSQL databases** as well
as stubs, because a stub can only catch a wrong call and the failure sharding
exists to prevent is a wrong answer. It asserts that a row written through
`For(key)` is in the database the locator names and in no other, that `For`
agrees with the locator computed independently, and — stated directly, because
it is the whole argument for `shard.Bound` being a compile-time requirement —
that reading a tenant from the wrong shard returns no rows and no error.
It runs on **MySQL** as well, because "routing is dialect-independent" is a
claim about executors that one adapter cannot evidence; `mydrv` and `msdrv`
now assert they satisfy `runtime.DB` and `runtime.Tx` at compile time, as
`pgxdrv` and `sqldrv` already did.

What it deliberately refuses: **a cross-shard write**, named at `Add` while the
code that chose the keys is still on the stack (`shard.Unit`); **fan-out**,
because a correct merge has to re-apply `ORDER BY`, `LIMIT` and keyset
pagination across streams and has no correct answer at all for `AVG` or a
window function — `Set.Each` hands you each shard instead; **two-phase
commit**, which needs a durable coordinator and a recovery process, and storm
is imported, not deployed.

**The escape hatch carries a shard too.** `storm.SQL` takes a
`runtime.Executor`; a `shard.Bound` is one, and so is a pool — so raw SQL was
the single door out of a check the type system made everywhere else.
`storm.ShardedSQL[T]` and `storm.ShardedSQLExec` are the same declaration,
PREPAREd and pinned identically, with a `Bound` at the call, and a plain
statement whose text names a sharded table is refused at generate time. The
check is a whole-identifier scan rather than a parse — `orders` does not match
inside `work_orders` — and errs toward refusing, because a false positive is a
build error whose fix is right anyway and a false negative is a raw query
reporting one shard's rows as all of them. What it still cannot check is your
own `WHERE`: storm routes the statement, it does not read the predicate.

**An implicit many-to-many that touches a sharded table is refused.** The join
table storm synthesizes for `Books []Book` holds exactly two columns —
`author_id` and `book_id` — so there is no third one to carry a shard key. It
was therefore unsharded, its generated package took a `runtime.Executor`, and
a link row could be written to any database in the set while both of the rows
it joins lived on one: the feature's own failure mode, on the table whose only
job is to join two sharded tables. storm will not invent the column, because a
shard key is a statement about which value decides where a row lives and
synthesizing one would mean choosing that value from a row nobody declared.
Declare the join table with `t.Through` and it gets the ordinary checks.

Five rules are enforced at generate time: an unsharded table may not declare a
relation into a sharded one, two sharded tables in a relation must share a
shard key, a declared **join** obeys both of those (it reaches tables the
relation graph does not), an implicit **many-to-many** may not touch a sharded
table, and a **union** may not read a sharded table at all
— a union has no driving table, so there is no shard to run it on and its
reader would answer for one database as if it were all of them.

A context holding a sharded table now generates `NewUnit() *shard.Unit`, so
the cross-shard refusal fires where the writes actually are, and every sharded
package generates `ShardKeyOf(Row) shard.Key`, so the shard key's name is
written once — in the model — rather than at every call site, where naming the
wrong column routes every row consistently to the wrong shard. A sharded table pointing at an *unsharded* one is allowed — that is
the replicated reference table, and keeping it on every shard is the adopter's
half of the arrangement.

**Landed with more evidence than it was written with.** A compile-fail suite
proves the headline: `examples/tenants/testdata/compilefail` holds a query on a
pool and a hand-made `Bound`, and neither builds. Routing now runs live on SQL
Server as well as PostgreSQL and MySQL, in CI's `sqlserver` job. There is a
live `Unit` flush that succeeds, not just the refusals. Discovery is tested for
every declaration form of `storm.ShardedSQL`, and `storm generate` is tested end
to end refusing a plain statement on a sharded table. `Set.Begin` is
`Set.StartTx`, to match `runtime.DB`. The design is in
[ADR-0012](docs/adr/0012-a-shard-key-in-the-type-system.md). Sharding is
**experimental** in v1.3, except that a sharded model's calls will never widen
back to `runtime.Executor`.

### Set-based `UPDATE … WHERE` and `DELETE … WHERE`

A query's predicates can now be the `WHERE` of one write:

```go
var m session.Mut
m.SetRevokedAtNow()
n, err := session.New().Where(session.UserID.Eq(uid)).UpdateAll(ctx, ex, m)
n, err  = session.New().Where(session.ExpiresAt.Lt(cutoff)).DeleteAll(ctx, ex)
```

`UpdateAll` takes the `Mut` `Update` already takes, so bound values and the
server-side forms (`Set…Now`, `Inc…`) both work; both return the rows affected.
Each statement compiles once per shape and is cached like a read. Refused
rather than guessed at: a query with **no predicate**
(`runtime.ErrUnfilteredWrite`), and one carrying **`Limit`, `Offset` or a row
lock** (`runtime.ErrPagedWrite`), which an `UPDATE`/`DELETE` has no clause for —
honouring the call would write every match while the line said a hundred. On a
soft-delete table they behave as the per-row functions do: `UpdateAll` writes
only live rows, `DeleteAll` *marks* them. A versioned table's version is bumped
on every row written. Generated for every target with a write API; the live
test is PostgreSQL's.

This was listed under "not built" with no reason beyond "writes are per row",
and an adopter's bulk state transitions were all `storm.SQLExec` — untyped
predicates for the one statement where a wrong predicate destroys data.

### Upserts that accumulate: `Add…OnConflict`

NOT NULL numeric columns get a setter beside `Set…` that, on conflict, adds to
the row already there instead of overwriting it:

```go
n.AddHitsOnConflict(1)   // "hits" = "samples"."hits" + EXCLUDED."hits"
row, err := n.OnConflictHost().Insert(ctx, ex)
```

The sum is the database's, in the same statement, so concurrent upserts all
land (the live test runs 32 at once and counts 32). It rides `Op()` batches too,
and joins the insert's statement key, so the plain and accumulating forms are
two cached statements, not one wrong one. PostgreSQL's `ON CONFLICT` only:
SQL Server's upsert is a `MERGE` spliced at run time and does not have it yet,
and MySQL has no targeted upsert at all — on both the method is absent, a
compile error naming what is missing. Nullable columns get none, since
`NULL + n` is `NULL`.

### Raw row types match acronym fields

A `storm.SQL[T]` row type with a field `CPUPercent` was refused for a
`cpu_percent` column — "add `CpuPercent float64`" — while a model maps
`CPUPercent` to `cpu_percent` without complaint. The two sides had two name
rules. Both are now `schema.ColumnName`, so a raw row matches the field the
model would: GoName's spelling first, as before, then the field whose column
name is the column. Two fields mapping to one column is an error naming both,
and the hint for an unfed field now names the alias the model would use
(`cpu_percent`, not `c_p_u_percent`).

### A column named `query` works

A column whose exported name the generated package already declares — `query`
against the `Query` type; also `table`, `scan`, `lowering` and the other
composition seams, which the reserved list had missed and which produced
packages that did not compile — was refused, and the refusal told the adopter
to rename the Go field (generated names come from the column, so that changes
nothing) or to call `t.Col(&m.X).As(...)`, which does not exist.

The handle is now `QueryCol`; nothing else moves — the `Row` field is still
`Query`, the setter `SetQuery`, the shorthand `QueryEq`. Names a package
declares only for some table shapes (`Table`, `MutateKey`, `Restore`,
`ShardKeyOf`, `Descend`) are reserved only where they are declared, so no
handle that compiled before is renamed. What a suffix cannot settle — two
columns landing on one handle — is refused naming `t.Col(&m.Field).Named(...)`.

### Docs that described what v1.2.0 does not have

`docs/DEPLOYMENT.md` said `pgxdrv.Pool` satisfies `storm.DB` through a `Begin`
method; the method is `StartTx`. And `storm.InTx`, `storm.Executor`,
`storm.DB` and `storm.Tx` are on main but not in v1.2.0 — an adopter on the
release reading main's docs found API their storm did not have. Both pages now
say what is new after v1.2.0 and what to write on it instead.

### A foreign key follows its target's `t.Name`

Foreign keys are built before any `Schema` method runs, so a key pointing at a
model that renames its table — `Person` with `t.Name("people")` — referenced
the derived name, `persons`. The DDL named a table that does not exist, and a
has-many back from the renamed model found no key and failed the build with
"has no field of type Person to carry the foreign key". The key and its
relation now take the name the target's `Schema` settled on. Found by the
first adopter whose imported model was then given singular type names.

### A join's call-site predicates name their table

A predicate added at a join's call site — `staff.New().IDEq(id).AllWithTenant`
— was lowered exactly as for a single-table read, as a bare `"id"`. Every
joined table has an id, so the server refused the statement as ambiguous, and
any column the joined tables share failed the same way. A join now lowers its
call-site predicates through a table of fragments qualified with the declaring
table, `"staff"."id"`; single-table reads are unchanged.
`TestJoinPredicateOnSharedColumnName` in the orders example covers it.

### CI reports every failure, not the first one

- **`vet`, `boundaries` and `api compatibility` run in a job of their own,
  `gates`.** They were the first steps of `test`, and a failure in one skipped
  every step after it: for six commits a boundaries failure meant main ran no
  live test, no coverage floor, no fuzzing and no govulncheck, and it looked
  like one red check.
- **Every step runs even when an earlier one failed**, in `ci` and in the
  Oracle gate. The steps are independent scripts, and a step that never ran
  reports nothing.
- **AGENTS.md says how to work here:** one worktree per session, stage by
  explicit path, and nothing on main except through a pull request whose
  checks are green.
- **docs/STABILITY.md says when Oracle stops being experimental:** two
  consecutive minors with its gate green on every push, and `storm.SQL`
  validated against an Oracle server rather than refused.

### A missing driver gets the right `go get`

`storm generate -dialect oracle`, in a module without the go-ora driver,
printed go's correct line naming the driver. Under it came storm's own hint,
telling the adopter to `go get github.com/gsoultan/storm/tool`, which they
already had and which fixes nothing. The hint now names the package go could
not find. It was found by generating from the published v1.2.0 in a module
that was not storm, the one check no release had been given before.

## v1.2.0 — 2026-09-25

storm stops being a PostgreSQL ORM with plans for other engines, and the
stability promise gets a check behind it.

- **SQL Server gets the migration half:** `storm diff`, `storm verify`
  (`-pending` and `-stale` included) and automigrate, `migrate.AutoMSSQL`.
- **Oracle is a target, and experimental.** `generate`, `import`, `diff`,
  `verify` and the upsert run against Oracle 23.26 in CI on every push. What an
  Oracle package emits may still change in a minor; see
  [docs/STABILITY.md](docs/STABILITY.md).
- **Any `database/sql` driver fits the port**, through `runtime/sqldrv` and a
  second row shape, `runtime.ValueRows`.
- **The v1 promise is checked:** `apidiff` against the last v1 tag on every
  push, and AGENTS.md's structural rules enforced by `internal/archcheck`.

### Upgrading from v1.1.0

- **Regenerate**, as on every upgrade.
- **Nothing docs/STABILITY.md covers changed incompatibly.** `apidiff` against
  v1.1.0 reports no incompatible change in `storm`, `runtime`, the three
  adapters or `migrate` — which, for one stretch of main, it did not. The
  `runtime.Rows` interface is exactly v1.1.0's.
- **Three package names changed, not their paths:** `schema/pg`,
  `schema/mssql` and `schema/oracle` are now `schemapg`, `schemamssql` and
  `schemaoracle`. Only code that imports those compiler internals without an
  alias notices. apidiff does not see a package name, so this one is stated
  here rather than caught there.
- **The performance numbers were re-measured** for this release, on Go 1.27.1;
  see [bench/RESULTS.md](bench/RESULTS.md).

### The stability promise is checked, not just stated

- **`scripts/check/apicompat.sh`**, on every push: `apidiff` compares the
  packages [docs/STABILITY.md](docs/STABILITY.md) covers against the last v1
  tag and fails on an incompatible change. STABILITY.md now names those
  packages — `storm`, `runtime`, `runtime/pgxdrv`, `runtime/mydrv`,
  `runtime/msdrv`, `migrate` — where before it named only the port.
- **The Oracle gate runs on every push to main and every pull request.** It
  used to run only when a listed package changed, and `codegen/` was not on the
  list, so a fix to Oracle's idempotent insert sat on main unverified. Its
  server is pinned by digest (23.26.3, 26ai Free), because `slim` floats across
  majors.
- **The server table lists SQL Server 2022**, tested since v1.1.0 and missing
  from it, and **Oracle as experimental**: what an Oracle package emits,
  `runtime/sqldrv` and `runtime/valdec` may change in a minor while it is.
- **AGENTS.md says what holds each rule.** It called six of them CI-enforced
  and nothing enforced them; the tree had drifted from four. `internal/archcheck`
  now holds the rules about declarations — one type per file, ten files per
  folder, fifteen methods per interface, unique package clauses, no aliases of
  storm's own packages — as a ratchet where the tree had drifted. The
  stdlib-only check derives its package list from the tree, which is how
  `compile/oracle` and `compile/oraddl` had been left off it, and two new
  checks pin that `runtime/` reaches nothing of storm's outside itself and the
  core reaches nothing of the tool's.

**For anyone importing the introspection packages:** `schema/pg`,
`schema/mssql` and `schema/oracle` now declare `package schemapg`,
`schemamssql` and `schemaoracle`, so their names no longer collide with
`compile/mssql` and `compile/oracle`. The import paths are unchanged. They are
compiler internals that [docs/STABILITY.md](docs/STABILITY.md) does not cover.

### Three generated packages that did not build, found by compiling one

Nothing had compiled a bounded context with an arc anywhere but PostgreSQL.
Doing it for every dialect found three packages that did not build:

- An arc-only context imported its decoder family and never called it, which
  Go rejects, so it did not build on MySQL, MariaDB or SQL Server. A
  regression since v1.1.0 that never shipped: the family import became
  unconditional in the commit that added the second row shape. The context
  now imports what its body turned out to call.
- On Oracle, a nullable uuid — every optional reference, and every arc
  column — was decoded with `runtime.Nullable`, which is generic over the byte
  decoders. `runtime/valdec` has its own, and now gets it.
- On Oracle, the arc loader read `RawValues` itself instead of asking the
  dialect, and handed `[][]byte` to a scanner that takes `[]any`.

`TestAContextWithAnArcCompilesOnEveryDialect` builds and vets that context for
all five dialects. On the commit before this one it fails four of them.

### `storm diff` and `storm verify` for Oracle, and a third kind of scratch namespace

migrate's Oracle half. The DDL seam was already there, so this is the renderers
plus a normaliser — and the normaliser is where the interesting part is.

PostgreSQL normalises through a scratch SCHEMA and a `search_path`; SQL Server
through a scratch DATABASE, because it has no `search_path`. Oracle has neither
problem and a different one: **a schema IS a user**, so a scratch namespace
would mean `CREATE USER` — a server-wide object needing DBA rights an
application's account will not have. So it is a per-process **name prefix** in
the connected user's own schema: the cheapest of the three and the only one
needing no privilege the application lacks.

That surfaced the first target where **a constraint name is schema-scoped rather
than table-scoped**. Prefixing the table is not enough — a scratch
`sn_123_mig_orgs` still carries a unique called `uq_mig_orgs_name`, which is the
live table's, and that is ORA-02264. PostgreSQL and SQL Server both scope these
to the table.

Four statements are spelled differently and three fail in a way no text
assertion sees. `MODIFY` restates only what CHANGED — the opposite of SQL
Server's `ALTER COLUMN`, and repeating a `NOT NULL` a column already has is
ORA-01442. A DEFAULT is a property of the COLUMN as on PostgreSQL, so dropping
one needs no catalogue search. `DROP INDEX` takes no `ON`, because an index name
is unique per schema. And there is no terminating semicolon.

`storm verify -pending` refuses, and the reason is the scratch mechanism rather
than a missing feature: replaying arbitrary migration files into a name prefix
would apply them under their real names, which is not a scratch at all.

One more thing the gate found: Oracle stores a DROPPED default as the four
characters `NULL`, because `MODIFY (c DEFAULT NULL)` is how you drop one.
Reading that as a default VALUE made `storm diff` propose to drop a default that
was already gone, forever.

### Oracle runs, and any `database/sql` driver now fits the port

`storm generate -dialect oracle` works. The whole stack is gated against Oracle
Free from `internal/oraclespike` — model → generator → generated package →
`runtime/sqldrv` → go-ora → Oracle — and the generated package inserts, selects,
pages and enforces its soft-delete unique against a real server.

**A second row shape, beside the port rather than in it.**
`runtime.ValueRows` is `runtime.Rows` plus `Values() []any`, and a package
generated for a value-shaped target asks for it once per query, through
`runtime.AsValueRows` — chosen at generate time by the dialect, so nothing
branches at run time. A `database/sql` driver decodes before storm can see the
wire, so an adapter over one cannot supply raw bytes without re-encoding what
it just decoded. Oracle forced the question; the answer is wider than Oracle.

`runtime.Rows` itself is exactly v1.1.0's. On main it briefly carried `Values`
as a fifth method, and `apidiff` against v1.1.0 called that what it is: every
`Rows` an adopter wrote — a test fake, a decorator — would have stopped
compiling, which [docs/STABILITY.md](docs/STABILITY.md) allows only in a major.
An Executor that hands a value-shaped package byte rows now gets
`runtime.ErrByteRows`, where it used to get a scan of nil.

`runtime/valdec` is the fourth decoder family and the first that reads no bytes.
`runtime/sqldrv` adapts any `database/sql` handle and states what it does not
do: `CopyFrom` is emulated one INSERT per row, `Batch` is N round trips.

It is the slow path and says so — 26.3 allocations per row against 0.09 for
storm's own SQL Server client. What makes it lossless is a measurement: every
Oracle NUMBER arrives as an exact decimal string, so a money column survives
where a float64 would have rounded it.

**The empty-string rule is the capability decision made real.** A nullable text
column is refused, and that single refusal is what makes a comparison against
`""` — which can never be a declare-time error — correctly match nothing.

Six things running it taught that reading could not, and two reversed a
decision: an unquoted identifier may not start with an underscore; a JSON path
must be a literal, so the key-presence operators are refused where SQL Server
manages one; the row constructor **works** for inequality, so keyset pagination
needs no expansion; `CYCLE` means recursion needs no path column; a `[16]byte`
argument reads as a bulk-insert request to go-ora; and a fixed-text insert must
number its own placeholders, which is ORA-01745 and the same defect M10 hit with
a bare `@`.

**`storm import -dialect oracle` works.** `schema/oracle` is the only
introspector that reads the port's value side — which is what let its loaders be
tested against a FAKE catalogue, because a row is a `[]any` and a canned one is a
literal. That is where the awkward rows can be handed over on purpose: a
system-generated NOT NULL check, an index that backs a constraint, a VIRTUAL
column whose expression is stored where a default is. Those are the rows that
get imported wrong, and a round trip against a real server cannot ask for them.

It is also the only one that **folds case**: Oracle folds an unquoted identifier
UP, so a database storm did not create says `USERS`. Expressions are not folded,
because `'PAID'` is not `'paid'`.

`storm explain` and `watch` are still refused: there is no Oracle plan reader.
`diff` and `verify` arrived with migrate's Oracle half, above.

Found on the way, in code that was already shipping: the root package file
emitted a HAVING counter's decoder call without importing the decoder family, so
a generated **SQL Server** package with a HAVING count had been uncompilable
too.

### The Oracle estimate, measured

`internal/oraclespike` asks M11's three questions before M11 starts, the rule
`docs/PLAN.md` has applied at every target since M9. Not shipped code — a
separate module with a workflow of its own.

The headline is a **reprieve for M12**. PLAN.md made the capability model's
ability to carry Oracle the kill criterion for MongoDB, and measured, it carries
it — though half the mechanism `docs/DIALECTS.md` described turns out to be
impossible. storm has two DSLs that carry a value: the expression DSL folds a Go
literal into the schema at build time, and the generated query DSL binds a
runtime one. So `Eq("")` in a query can never be a declare-time error. It does
not need to be: an empty string reaching a `NOT NULL` column is ORA-01400, so
the difference is silent in exactly one place — a nullable text column — and
refusing that makes `Eq("")` correctly match nothing, because nothing can be
`''`.

The driver answer is the same as M9's and M10's by a wider margin: **26.3
allocations per row** through `driver.Rows`, against go-mssqldb's 11.3 and
`runtime/msdrv`'s 0.09. Through `database/sql` it is 26.5, so the cost is the
driver's.

Two things the engine does that nothing else storm targets does: `FETCH FIRST …
FOR UPDATE SKIP LOCKED` — the work-queue shape — is ORA-02014, and unquoted
identifiers fold UP. Both are in `docs/DIALECTS.md` now.

### A DDL seam inside `migrate/`, and `storm diff` / `storm verify` for SQL Server

Three of the four shipped dialects could generate and run but could not diff,
check drift, or automigrate: every statement `migrate/` wrote was spelled in
PostgreSQL, at 39 call sites.

- **`migrate.DiffFor(from, to, dialect)`** is `Diff` for one named target. The
  renderers behind it are a struct of function values chosen once per dialect —
  `codegen.lowering`'s shape, for `codegen.lowering`'s reason — so a back end
  with no such statement says so by leaving the field nil rather than by failing
  at the bottom of a call stack. `Diff` is unchanged and still returns no error:
  every PostgreSQL renderer returns a literal `nil`, and a test holds that in
  place so the next renderer that *can* fail has to say so.

- **`migrate.NormalizeMSSQL` and `migrate.ForMSSQL`**, the SQL Server halves of
  `Normalize` and `For`. Normalisation runs through a scratch **database**
  rather than a scratch schema, because there is no `search_path` here and a
  scratch schema would need an `ALTER USER` that outlives the run. That costs a
  second connection: a SQL Server session is bound to its database at login, so
  these take a dialer rather than a connection.

- **`storm diff` and `storm verify` accept `-dialect mssql`.** `verify -pending`
  and `-stale` still do not: they replay migration files through a scratch
  PostgreSQL schema, and they say so by name instead of failing somewhere deep.

Five statements are spelled differently and four of the five fail in a way no
text assertion can see — `ADD COLUMN` parses as a column named `COLUMN`, an
`ALTER COLUMN` that omits `NULL`/`NOT NULL` takes a session setting's answer,
a second `DEFAULT` constraint is error 1781, and `DROP INDEX` without `ON` does
not parse. So `scripts/check/mssql.sh` now **applies** a plan and demands the
next plan be empty, nine alters deep, and counts the subtests rather than
trusting the word `ok`. See docs/DIALECTS.md for the table.

Found while building it, in code that was already shipping: a new table's
**indexes were dropped on the floor** by any back end whose `CreateTable` does
not append them itself. PostgreSQL's does, SQL Server's does not, and a diff
builds one table at a time — so the property is now pinned for both.

### Automigrate for SQL Server, and the last two PostgreSQL-only commands

**`migrate.AutoMSSQL`** is `Auto` for SQL Server: same promises, three kept by a
different mechanism, and one kept more easily.

- The lock is `sp_getapplock` with `@LockOwner = 'Session'`, polled at
  `@LockTimeout = 0` for the reason `Auto` polls `pg_try_advisory_lock`.
- The step bound is `SET LOCK_TIMEOUT`, on the session, because there is no
  `SET LOCAL` here — which costs nothing, since the session is storm's own and
  closes with the call.
- There is no namespace to point at. Unqualified DDL lands in the login's
  DEFAULT schema, so `AutoMSSQL` REFUSES to start when that is not the schema it
  was asked to migrate, naming both. Writing tables into one schema while
  diffing another produces a plan that never empties.
- And it is ONE transaction, always. PostgreSQL's plan splits three ways — enum
  labels first and alone, then the transaction, then the steps that cannot be in
  one — and every split is a place a failure can leave the schema half moved.
  Neither split exists here, and SQL Server's DDL is transactional, so a failure
  anywhere leaves the schema exactly where it began. There is a live test that
  makes a real plan fail half way and checks the first step did not survive.

**`storm verify -pending` and `-stale`** work for SQL Server. `-stale` needed
nothing but the gate lifted — it was already dialect-generic. `-pending` replays
into a scratch DATABASE, one `Exec` per file, and its live test writes the
migration the tool would write, replays it, and demands the model have nothing
left to ask for.

The lock and the schema guard both had to change how they report, and the
reason is a decision `runtime/msdrv` made on purpose: a SQL Server error message
embeds row DATA — "The duplicate key value is (alice@example.com)" — so `Error()`
drops the text and keeps the number, the class and the state. Every ad-hoc
`RAISERROR` is error 50000, so a message sentinel says nothing. The schema guard
reads `SELECT SCHEMA_NAME()` and writes its own refusal, naming both schemas;
the lock raises a distinctive RAISERROR **state** and asserts on
`interface{ ServerState() uint8 }`, so `migrate` still links no driver.

Three things found on the way. `NormalizeMSSQL` now holds a process-wide mutex
around its scratch database: the name is per-pid so a crashed run cleans itself
up, which left two goroutines in one process sharing it. And the CI step for the
`storm.SQL` validator had been pointing at `./tool/` since the package split —
`go test -run` with no matches is a success, so it had stopped gating. It is
counted in `scripts/check/mssql.sh` now, like everything else there.

**`tool/mstool`** is new, and is a package because of a coverage floor. `tool`
was one package split across two CI jobs — PostgreSQL and no SQL Server in one,
SQL Server and no PostgreSQL in the other — so no floor either job could measure
meant anything, and the one in `scripts/check/coverage.sh` had been nudged down
twice chasing it, with a note saying to move the code next time instead. It
drifted again; the code moved. `storm import`, the `storm.SQL` validator and the
dialer live there now, floored in `scripts/check/mssql.sh` where they run, and
`tool`'s own floor went back up.

Not in this release: `migrate.Auto` for SQL Server. The plan engine speaks this
catalogue; the applier does not, and it needs `sp_getapplock` and an answer for
what `NoTransaction` means where there is no concurrent index build.

## v1.1.0 — 2026-09-20

A fourth target: **SQL Server**, through a TDS client storm wrote, because the
library that already exists costs 11.3 allocations per row and this costs 0.09.

- **`compile/mssql` and `compile/msddl`.** Every construct lowered, and
  `scripts/check/mssql.sh` applies the DDL and then PREPAREs *and* EXECUTEs all
  39 statements the lowering can produce — base reads in every shape, all seven
  lock modes, the IN list, the expanded keyset comparison, both semi-joins,
  both top-N forms, both recursion directions, the write path, and the declared
  reads. Written before the driver, deliberately: the SQL is the half a
  borrowed client can prove, and proving it afterwards is the expensive order.

  Three things this engine has that MySQL does not, each undoing a refusal M9
  had to make: **filtered indexes**, so a soft-delete table's live-scoped unique
  ports; **covering indexes**; and **`GROUPING SETS`, `CUBE` and `GROUPING()`**.
  One inversion is translated rather than refused: `UNIQUE` treats NULLs as
  EQUAL here and accepts exactly one, where PostgreSQL accepts many — that
  changes ANSWERS, so a nullable unique becomes a filtered index constraining
  exactly the rows PostgreSQL's would.

- **`runtime/msdrv`: a TDS client, stdlib only.** PRELOGIN with the TLS
  handshake *inside* it, the protocol's default of encrypting the login packet
  only, LOGIN7, `sp_executesql` for named parameters, ATTENTION for
  cancellation, and the whole token stream. It reads 200 rows of 8 columns in
  **18 allocations for the result** — 0.09 per row, against
  `microsoft/go-mssqldb`'s 11.3 and `runtime/mydrv`'s 1.07.

  `Batch` is ONE round trip: an RPC request may carry several calls, which the
  MySQL wire cannot do. `CopyFrom` is TDS's own bulk path — `INSERT BULK` and a
  packet of type 7 — so a thousand rows go to the storage engine rather than
  through the statement path.

- **`runtime/msdec`, the third decoder family.** Four families of value cannot
  be handed over as the wire carries them, because what a decoder needs lives
  in the column metadata it never sees: a uniqueidentifier is mixed-endian,
  and decimal, time, datetime2 and datetimeoffset carry their SCALE in the
  metadata. msdrv normalises those; msdec decodes one canonical form.

- **`MERGE` for upsert**, with the two parts of it that are not optional:
  `WITH (HOLDLOCK)`, without which two concurrent merges of one key both insert
  and one fails — it works in every test and breaks under load — and the
  terminating semicolon, whose absence is reported against the NEXT statement.
  The UNTARGETED `DoNothing()` is refused by name: a bare `ON CONFLICT DO
  NOTHING` fires on any unique index and a match condition names columns.

- **The CLI, the escape hatch and the on-ramp.** `storm ddl`, `generate` and
  `portable` take `-dialect mssql`; `storm.SQL` is validated by
  `sp_describe_first_result_set` against a scratch DATABASE built from the
  model; and `storm import -dialect mssql` turns a live database into a Go
  model, filtered indexes and cascades included.

### Three defects this found in dialects that were already shipping

- **Enum columns rendered no DDL on MySQL or MariaDB either.** `Check` accepted
  a model with one and `Create` refused it, because `TypeSQL` has no schema and
  so no labels. Both packages take the enum map as a parameter now.
- **Every raw query returning a UUID was refused, on PostgreSQL.**
  `goTypeName` normalised `[]uint8` to `[]byte` and did not normalise
  `[16]uint8`.
- **The splicer decided a fragment took an argument by testing its last byte
  against the set `{$, ?}`** — the two back ends that existed. Wrong in both
  directions once there is a third.

### Two notes for anyone upgrading

- `compile/myddl.CreateTable` and `ColumnDef` gained a parameter. `compile/*`
  is outside the promised surface (`docs/STABILITY.md`) — it is the compiler's
  internals, exported for the generated context — but it is a source change if
  you were calling them.
- `storm.SQL`'s arity scan now counts `@pN` as well as `$n`, so one declaration
  can be checked without knowing which back end it will be generated for. A
  PostgreSQL statement containing a literal `@p1` inside a string now reports
  one parameter where it reported none.

### What is NOT in this release

`storm diff`, `storm verify` and `migrate.Auto` are still PostgreSQL-only, on
every other target. `migrate/` builds its SQL inline — 39 calls into `pgddl`
across four files — and wants the same kind of seam `codegen` has. That is the
next piece of work, and it is named rather than implied because three of four
shipped dialects can generate and run but cannot yet diff or check drift.

## v1.0.0 — 2026-09-20

**The API is stable now.** Nothing in this release changes what storm does:
v1.0.0 is v0.16.0's surface, promised. What changes is that breaking it costs a
major version, and `docs/STABILITY.md` says exactly which surface that is —
the declaration API, the generated call surface, the `Executor` port, emitted
SQL *semantics*, and the CLI's verbs and exit codes. `codegen`, `compile/*` and
`schema` are explicitly outside it: they are the compiler's internals, exported
for the generated context. Pin storm; do not build on them.

### Why now

v1's definition was seven falsifiable sentences, and all seven hold — each with
a gate that fails when the claim stops being true:

| | Claim | Gate |
|---|---|---|
| 1 | A warm dynamic query allocates nothing to build its SQL | `bench/gen_test.go` |
| 2 | Reading an unloaded relation does not compile | `internal/planspike/compilefail_test.go` |
| 3 | Any relation load is a bounded, asserted number of round trips | `CountingExecutor` |
| 4 | Any SQL PostgreSQL can run is expressible, typed, with a generated scanner | `docs/COMPLEX-QUERIES.md` + `SQL[T]` |
| 5 | CI fails on a query that regressed its plan | `scripts/check/explain.sh` |
| 6 | storm emits migrations and never applies one | ADR-0001; `migrate.Auto` is opt-in |
| 7 | An unsupported construct fails generation, naming the target and the source line | `scripts/check/outsider.sh` |

### The criterion this waited on, and what was accepted instead

M8 said v1.0 waited on a SECOND adopter, for a stated reason: every
wrong-answer bug so far was found by exercising a path no test reached. The
criterion was about whether anything other than storm's own tests had pushed
hard enough — not about the number two.

The first adopter went from one bounded context to **nine**, removed sqlc, and
moved some 300 queries onto storm. That found composite foreign keys,
partitioned tables, functions/views/triggers, a pinned-connection adapter, five
things `storm import` was losing in silence, a cache that could answer a warm
hit with another mask's UPDATE, three assignments that had to be written as
SQL, and one silent wrong answer where a null check consumed the arena slot the
next predicate read. Depth was accepted for breadth, and the argument is in
`docs/PLAN.md` rather than implied here.

**What that does not cover.** One adopter is one schema and one set of idioms;
a second would push on shapes this one never writes. That stays an open risk.
And **MySQL and MariaDB have no adopter at all** — supported, tested against
both engines on every commit, exercised end to end from a module outside this
repository, and running in nobody's production. The API promise covers them
exactly as it covers PostgreSQL; the evidence behind them does not.

### Since v0.16.0

Nothing user-facing. Four classes of defect that had already shipped became
gates: cross-module dependency drift (minimal version selection gives an
adopter the root's version, so a module asking for less tests something nobody
builds), the pair `-race` cannot see (two atomics are two things a reader can
observe out of step, and every access being synchronised is what makes the
detector blind), an exclusion list nobody read (a switch has no opinion about
what is missing from it), and a hand-built constructor that had forgotten a
field twice. CI now runs PostgreSQL 16 and 18 rather than 17 alone.

## v0.16.0 — 2026-09-19

Three things an adopter had to write as SQL, and a cache that could answer with
the wrong statement.

- **A warm `MaskCache` hit could return another mask's UPDATE.** The mask and
  the statement were published as two separate atomics, written in sequence.
  Two goroutines warming different masks interleave those writes and leave the
  mask from one beside the statement from the other; the next hit on that mask
  returns an UPDATE compiled for a different column set, and the caller binds
  its arguments against those placeholders. Wrong columns written, or a bind
  error, depending on the two masks.

  Every access was atomic, so this was never a data race and `-race` could not
  see it — only the *pairing* was unsynchronised. `TreeCache` already had the
  shape right: one atomic pointer carrying key and value together. `MaskCache`
  does the same now, interning the pair in `Put` so `Get` stays
  allocation-free. The test fails on round 0 before the fix.

- **`bytea` is a builder predicate.** It was excluded from `Eq` alongside jsonb
  and arrays, whose equality genuinely surprises. bytea's does not: it is byte
  for byte, which is exactly what a hash lookup means. Excluding it made every
  digest-keyed table unreachable from a builder — refresh tokens, one-time
  tokens and session cookies are all looked up by hash and by nothing else.

- **Assignments the database computes.** A timestamp bound from `time.Now()`
  records when *that server* thought it was, and servers skew; a counter
  incremented in Go is a read-modify-write, so two concurrent writers both read
  N, both write N+1, and one increment vanishes with nothing to show it
  happened. Timestamp columns now get `Set…Now`, integer columns `Inc…`, and
  the expression is chosen by storm from the column's TYPE — there is no way to
  pass SQL text, which keeps fragments out of Go and the statement cache
  bounded.

  `Update` reads the row back in the same statement when an expression was
  used, so `Row()` is the row that now exists rather than the one that used to;
  a second SELECT would race every other writer. `MutateKey` addresses an
  update by primary key alone, for the caller who has nothing to read first —
  `last_seen_at = now()` needs no prior value, and fetching one would be a
  round trip that changes nothing. It is not generated for a table with a
  version column: an optimistic lock needs the version that was READ.

- **`EqLower` reaches an expression index.** `storm.Lower(&u.Email)` could
  declare a unique index on `lower(email)`, but no predicate could match it:
  the planner compares expression trees, so `"email" = $1` reads the whole
  table. `EqLower` lowers to `lower("email") = lower($1)`. It is its own
  operator rather than a flag on `Eq` because the two produce different SQL,
  and a call site should say which one it asked for. Proven with EXPLAIN, with
  `Eq` as the control: if both reached the index the test would prove nothing.

Also: `tool`'s CLI tests wrote their scratch package into the module as
`internal/clistale<pid>`, so a shuffled `go test ./...` could list it mid-life
and fail with "no required module provides package" — a red suite naming a
package nobody wrote. The directory is now `_`-prefixed, which the go tool
ignores.

## v0.15.0 — 2026-09-17

Two things an adopter could not express, both found by the same migration.

- **`pgxdrv.Conn` adapts ONE pinned connection.** Pool and Tx cover statements
  and transactions; this covers state that lives on a SESSION. A session-scoped
  advisory lock is the case: `pg_advisory_lock` is held by the connection that
  took it, so taking it through a pool means releasing it on whichever
  connection the pool hands out next — which releases nothing and leaks the
  lock until that connection is recycled.

- **A context of only raw declarations can generate.** `buildModel` refused
  zero models outright, but a context whose statements belong to no table is a
  real shape — advisory locks again — and it still needs its scanners emitted
  and its statements registered. The refusal now fires only when there are no
  models AND no raw declarations, which is the template case the message
  actually describes.

## v0.14.2 — 2026-09-17

**A wrong answer, silently.** `IS NULL` and `IS NOT NULL` bind no argument, but
recording one still consumed a slot in its column's value arena — while the
bind loop skipped it without advancing its cursor. The two desynchronised, and
every predicate after the null check read one slot early.

It needs three things to fire, which is why it survived: a null check, another
predicate after it, and both columns in the SAME arena. Then the second
predicate is bound to whatever the null check left behind — the zero value. On
a real schema, `tenant = ? AND uri IS NOT NULL AND status = ?` matched nothing,
while every PAIR of those three predicates matched correctly. No error, no
warning, just the wrong rows.

Anything relying on a query of that shape should be re-checked against this
release. The fix is in codegen, so **regenerate**.

## v0.14.1 — 2026-09-17

Two codegen refusals, both found by the second context of the first adopter
moving onto storm, and both of the same kind: generated code that did not
compile, or a refusal asking for the declaration it had just been handed.

- **A plan loader did not compile when the key field was shadowed.** storm
  derives a relation's column as `snake(field)+"_id"`, so `CreatedBy` normally
  becomes `created_by_id` and the Row's key field is `CreatedByID`. A schema
  that spells the column `created_by` exports it as `CreatedBy` too — and the
  plan row embeds Row and adds a field per loaded relation, so the relation
  SHADOWS the key. The loader read the loaded `*Row` where it meant the key.
  It now qualifies through the embedded `Row`, which is correct either way.

- **No raw query could return a bytea column.** `reflect` spells `[]byte` as
  `[]uint8` and the type tables spell bytea as `[]byte`; compared as strings
  they differ, so every such query was refused with
  `is []uint8 → change the field to []byte`. Normalised at the one place that
  also renders the message.

## v0.14.0 — 2026-09-17

A schema storm could not describe was a schema it could not own. This release
is the set of things anubis's schema had that storm had no way to say:
functions, views, triggers, composite foreign keys and partitioned tables —
plus the five things `storm import` was losing in silence while its header
promised it had not. The gate is that the first adopter's whole live schema now
imports to a model that diffs empty against the database it came from.

### Functions, views and triggers are part of the model

storm generated DDL for tables, columns, indexes and constraints, and had no
representation for anything with a SQL body. An adopter whose schema contained a
function could not let storm own its DDL: `storm diff` did not see the function,
so it neither created it nor preserved it, and the schema storm emitted was one
the application could not run against.

Declare them beside the models:

```go
storm.Build(&Grant{}, &Role{},
    storm.Function("authorize", "p_identity uuid, p_permission text", "boolean").
        Language("sql").Stable().Body(`SELECT ...`),
    storm.View("active_grant", "SELECT id, role_id FROM grants WHERE revoked_at IS NULL"),
    storm.Trigger("grants_bump", "grants",
        `CREATE TRIGGER grants_bump AFTER INSERT ON grants
         REFERENCING NEW TABLE AS newtab FOR EACH STATEMENT
         EXECUTE FUNCTION bump_catalog()`))
```

The body is text because a PL/pgSQL body is a language storm does not parse, and
inventing a DSL that covered a third of it would be worse than saying so. What
storm owns is the lifecycle: creation order (tables, foreign keys, functions,
views, triggers), whether a body has changed, and what must be dropped before it
can be replaced. Bodies are compared as PostgreSQL stores them, through the same
scratch-schema normalisation that CHECK expressions already use — so a body that
does not compile fails `generate`, naming the column, rather than the first
request that calls it.

A trigger is replaced by DROP then CREATE, never `CREATE OR REPLACE TRIGGER`:
that form inherits the existing trigger's enabled state, so a trigger somebody
had disabled comes back disabled while the migration reports success.

Objects owned by an extension are excluded from introspection. Without that,
installing `pg_trgm` — which storm's own DDL does, for trigram indexes — put
dozens of functions in the namespace that no model declared, and the next diff
proposed dropping them.

### Partitioned tables, and the partitions storm must not touch

`relkind = 'r'` excluded partitioned tables from introspection, so a schema
using them imported as its PARTITIONS and not as the table they partition —
five monthly tables, no `audit_log`. The diff was empty, which proved nothing:
both sides were blind to the same object. Applying that DDL to a fresh database
produced five standalone tables and nothing for the application to write to.

`t.PartitionBy(storm.RangePartition, &a.OccurredAt)` declares it, and
introspection reads `relkind IN ('r','p')` for columns, constraints and indexes
as well as for the table itself.

The rule that matters more than the syntax: **a partition storm did not create
is one storm does not delete.** Partitions are usually made by a scheduled job,
so they exist in the database and in no model — indistinguishable, to a naive
diff, from a table whose declaration somebody removed. storm recognises them
and leaves them alone; the parent is the declared thing and its partitions are
data. A test inserts a row into a partition no model mentions and asserts both
the plan and the row are untouched.

Partitioning itself cannot be ALTERed, so a model that disagrees with the
database says so and stops, rather than emitting a statement that would appear
to succeed while every row kept routing to the old shape.

### Composite foreign keys

A foreign key could only be expressed as a relation field, which is
single-column. The keys that carry a tenant are not:

```go
func (g *Grant) Schema(t *storm.Table) {
    var i Identity
    t.ForeignKey(&g.IdentityID, &g.TenantID).
        References(&i, &i.ID, &i.TenantID).
        OnDelete(storm.Cascade)
}
```

This is not a stylistic gap. A single-column key to `identities(id)` lets a row
in tenant A reference a parent in tenant B; the database holds that line only if
the tenant travels IN the key. Referencing columns that are neither a primary key
nor a unique constraint is refused at Build, naming the model to change, rather
than by PostgreSQL when the DDL is applied.

### `storm import` stopped losing things it said it had kept

The header promises that anything which did not survive the round trip is listed.
Five things were dropped in silence, each found by diffing an imported model back
against the database it came from:

- **Composite primary keys were never emitted** — an import of a fifty-table
  schema wrote not one `t.PrimaryKey`, so every table keyed on anything but `id`
  came back keyed on nothing, and the foreign keys pointing at it stopped
  resolving too.
- **`UNIQUE` over a foreign-key column named a field that does not exist.** The
  struct emitter turns a single-column FK into a relation field — `user_id`
  becomes `User` — and `indexDecl` was taught that while `uniqueDecl` was not.
  Every `(tenant_id, slug)` constraint in a multi-tenant schema hit it, and the
  output did not compile.
- **`NOT NULL` on a `bytea` column.** Nullability rides on the Go type
  everywhere else, but `[]byte` has no non-pointer form, and storm reads every
  `[]byte` as nullable. The columns this hit were the hash columns whose whole
  purpose is being present.
- **Foreign-key columns not spelled `<field>_id`.** Build derives a relation's
  column as `snake(field)+"_id"`, so `grant_scopes.axis_code` came back as
  `axis_code_id` — a column that does not exist, carrying a constraint that was
  therefore not a foreign key. `.Named()` now pins it, and a rename carries the
  key, the primary key, the indexes and the uniques with it instead of stranding
  them.
- **`storm.Model` brought defaults the table did not have.** The embed was
  detected from column types alone, so a table whose `id` has no default gained
  `gen_random_uuid()`. A differing default is overridden; an absent one now
  declines the embed.

`storm import` also emits `.NoIndex()` where the source database has no index on
a foreign key. storm indexes every foreign key by default — without one, deleting
a parent scans the child — but a model that cannot say "not here" cannot describe
a database that made the other choice, and every diff proposed the index again.

### Build resolves foreign keys after the Schema methods have run

A primary key that is not the inferred `id` is declared in a `Schema` method,
and those ran *after* relations were resolved. Any foreign key pointing at a
table keyed on anything else was refused with "0-column primary key" — for a
table whose key was one column. Foreign keys are now created in the earlier pass
so `OnDelete` and `ConstraintName` have something to attach to, and their
referenced column is filled in once every key is known.

### The benchmark fixture no longer drops your `users` table

`bench/schema.sql` opened with an unqualified `DROP TABLE IF EXISTS users`, so it
resolved against whatever `STORM_DSN` pointed at. `users` is not a rare table
name. The fixture lives in its own `storm_bench` schema, and the pool sets
`search_path` rather than one connection running `SET` for eight.

### A refusal names the line that declared what it refuses

v1's definition says an unsupported construct "fails generation, naming the
target **and the source line**". It named the target, the table and the column
and never a line — which in a module with forty models is a grep rather than a
jump. That is the last of v1's seven falsifiable claims that was not true.

`tool/discover` already located every model while parsing the module for the
bootstrap. It locates every FIELD now, and the tool hands both to the schema, so
a portability refusal reads:

```
storm: this model does not port to MySQL:
  model/model.go:9:2: docs.tags is text[]: MySQL has no array type — store it
  as JSON, or normalise it into its own table
```

An index problem names its first column's line, because an index is declared in
a `Schema` method and the column is the nearest thing a reader can act on.

Best effort throughout, and never fatal. `storm.Build` works from reflection and
reflection has no source positions; a schema from introspection, a model in a
package discovery does not reach, or a column whose name does not invert to its
field each simply has no position, and every message reads exactly as it did
before. A portability refusal is the wrong place to learn that a directory could
not be read.

Only `scripts/check/outsider.sh` can see this — the position comes from parsing
the ADOPTER'S module, so a schema built inside storm's own tests has none.

## v0.13.0 — 2026-09-13

**Full support on PostgreSQL, MySQL 8 and MariaDB.** Every construct storm
generates now RUNS on all three with real data — plans, batch loaders, joins,
aggregates, unions, semi-joins, recursive traversal, projections, the unit of
work, many-to-many both implicit and through a payload model, polymorphic arcs,
`storm.AnyRef`, row locking, soft delete across every cross-table read, and
every scalar type that ports.

**Regenerate, and expect one migration.** Generated output changes on every
dialect, and `storm.AnyRef`'s discriminator column becomes `varchar(64)`.

#### Upgrading from v0.12.0 on PostgreSQL

Exactly four lines change per generated table package, and only one of them
changes behaviour:

- `InsertOp` uses `stmtForInsertNoReturn`, so a **queued** insert no longer asks
  for `RETURNING`. The affected count is unchanged — pgx reads it from the
  command tag either way — and the server stops materialising rows nobody
  reads. `Insert` is untouched and still returns the row.
- `insPlaceholder` becomes a `runtime.Placeholder` and the splicer call becomes
  `SpliceInsertWith`. Both emit the same `$1, $2`; the string form remains, so a
  package generated before this still builds.

Outside the generated code: `TimeOfDay.String()` renders one leading sign for a
negative value, which PostgreSQL's `time` cannot be — so no existing value's
rendering changes. And if your model uses `storm.AnyRef`, its discriminator
column moves from `text` to `varchar(64)` and `storm diff` will propose the
`ALTER`. Nothing a table name can be is rejected by the new bound.

Getting there found twelve defects. Each passed unit tests, golden tests and
both shell gates, and failed the first time a real server saw it — including
two on PostgreSQL, which is the point: **a test that does not EXECUTE against
the target proves the generator is consistent with itself and nothing more.**
The fixture is part of the coverage too. A one-table model cannot exercise a
relation; a fixture with no date column cannot catch a missing date decoder.
Both of those shipped.

### `storm.AnyRef`'s discriminator is bounded — a SCHEMA CHANGE

**If you use `storm.AnyRef`, your next `storm diff` proposes an ALTER.**

Its type column held an unbounded `text`, and storm indexes it together with
the id. MySQL cannot index a LONGTEXT without a key length; PostgreSQL refuses
a prefix index. There is no index spelling that serves both, so the column is
`varchar(64)` now — one more than PostgreSQL's identifier limit and equal to
MySQL's, so every table name either engine can have fits and nothing a table
name can be is rejected.

### Every remaining construct now runs on both engines

Many-to-many through a payload model, the self-referential many-to-many whose
join table cannot tell its two columns apart by type, and `storm.AnyRef`
including the orphan it exists to allow. With these, every construct storm
generates has executed against MySQL 8 and MariaDB 11.4 with real data.

`TestMySQLGeneratedPackageCompiles` — the cheap gate that needs no server —
carries every portable type now, nullable and not. It passed through three
missing decoder mappings because its fixture was a handful of strings and
decimals. A type added to storm belongs in that struct.

### A date, a time or a JSON column did not COMPILE for MySQL

Three holes in the decoder mapping, each of which refused the whole package or
produced code that would not build:

- `mydec.Date` returns a value AND an error; the emitter used PostgreSQL's
  single-value form, which cannot fail because its date is a fixed width.
- `mydec.Duration` returns a `time.Duration` and the field is a
  `runtime.TimeOfDay`, so the assignment did not compile.
- `mydec.JSON` and `mydec.JSONB` did not exist at all.

And a fourth that WOULD have compiled and been wrong: `runtime.TimeOfDay`
counts MICROSECONDS while a `time.Duration` counts nanoseconds, so the
conversion is a division and not a cast. A thousand-times-too-large value
stores and renders without complaint.

Two more found while testing it. Binding a `TimeOfDay` fell through to its
`String()`, which renders PostgreSQL's `time` — a type with no negatives — and
produced `-30336:-15:00` for one; MySQL's TIME is a signed duration spanning
-838:59:59 to 838:59:59, so a negative is an ordinary value there. The binder
handles it directly now, and `TimeOfDay.String()` renders one leading sign
instead of one per component.

`HasAnyKey` and `HasAllKeys` had no MySQL lowering, so a model with a JSON
column was refused outright. PostgreSQL spells them `?|` and `?&`; here the
keys come back from `JSON_KEYS` and the question becomes set overlap
(`JSON_OVERLAPS`) or set containment (`JSON_CONTAINS`) — one bound value each
way, so the statement's shape does not depend on how many keys were asked for.
The bound value is not cast, because MariaDB has no `CAST(… AS JSON)` and both
engines read a string as a document.

Every scalar type that ports now round-trips through the GENERATED scanner
against both servers, not just through the decoders.

### A NULL in a bulk insert HUNG the process

`InsertAll` passes each column as a POINTER into the row — `Null[T].Ptr()` for
a nullable one, which is nil when the column is unset — and the binder's type
loop dereferenced every argument, including the null ones. `isNil` already
reported them as NULL and the VALUE loop skipped them; the TYPE loop did not.

It did not panic. On darwin/arm64 dereferencing a nil `*time.Time` faulted
inside the runtime's own signal path and the goroutine came back "stack
unavailable", so the failure presented as a query that never returned rather
than as a crash. **Any bulk insert with a NULL in it stopped the process.**
`deref` returns nil for a nil pointer now, which is what it means.

The pool no longer waits forever either. A result set holds its connection
until Close, so one missing Close removes a connection permanently and
`MaxConns` of those makes every later query block on a context that may have no
deadline. `Config.AcquireTimeout` bounds the wait and `ErrPoolExhausted` names
the likely cause; a service that stops answering is worse than one that reports
an error. It is also what turned the hang above from a mystery into a stack.

### Update, bulk insert, AnyOf, offset and unordered, run for the first time

`TestInsertSelectUpdateDelete` in the single-table end-to-end never updated —
the name claimed a path nothing exercised. Now covered on both engines: a
masked update writes only what was set and leaves a concurrent writer's column
alone; a row that is not there reports it rather than succeeding silently; a
soft-deleted row is not updatable; `AnyOf` brackets its conjunctions, with the
crossed rows seeded so mis-bracketing changes the count; `Offset` starts where
it says; `Unordered` loses no rows.

### A declared union returned DELETED rows — on every dialect, PostgreSQL included

The context package's generator is built by hand rather than per table, and it
went without the SCHEMA entirely. So `liveIn` was asked for each union branch's
soft-delete predicate against a nil schema and returned `""` for all of them: a
declared union over a soft-delete table returned the rows it had deleted.

This is a **v0.10.0 defect on PostgreSQL**, whose headline was "soft delete
reaches every read, including the cross-table ones". It did not reach this one.
Found on MySQL only because that is where the cross-table reads were finally
run with data; the same generator serves both.

It is the same shape as the two before it — that generator was also missing its
LOWERING, which is what made the semi-join emit PostgreSQL SQL. A hand-built
constructor does not gain a field when the type does. The new gate builds a
context package for a model with one soft-delete branch and one without, on all
three dialects, and asserts each carries exactly what it should.

### Every partial and queued INSERT was broken on MySQL

`SpliceInsert` appended an ordinal to the placeholder unconditionally —
PostgreSQL's `$1` with the sigil swapped, which on a bare back end is `?1` and
MySQL rejects. A full-row `Insert` escaped it because its SQL is a constant
fixed at generate time; `Create()`, `Ins`, `InsertOp` and the whole unit of work
go through the splicer, and no test had run one. It takes the placeholder
CARRIER now.

And `InsertOp` used the RETURNING form. `stmtForInsertNoReturn` already existed
next to it, with a comment explaining exactly why the batch path needs it, and
`Op` already used it — `InsertOp` had simply never been switched over. On
MariaDB, whose insert returns the row, that made the server answer a queued
insert with a RESULT SET where the batch asked for a count, so every one
reported zero rows affected and a caller checking that believed nothing was
written. Queued PostgreSQL inserts stop asking for rows nobody reads, which is
what the comment always said they did.

**Regenerate.** Generated output changes on every dialect.

### Recursive traversal was broken on MySQL and MariaDB, and had no gate at all

The construct with the least coverage of anything storm generates for these
targets: the shell gates never PREPAREd it, so before this it had none of any
kind. Running it found it broken on both.

MySQL and MariaDB infer a recursive CTE column's type from the **anchor** term
alone. The cycle guard accumulates visited keys as a HEX string — PostgreSQL
uses an array and neither of these has one — and the anchor emitted a bare
`HEX(key)`, which makes the path column exactly ONE KEY WIDE. The first append
overflows it: error 1406 in strict mode, and a **silently truncated path**
without it, which is a cycle guard that stops guarding and a connection that
does not come back. The anchor now casts to a fixed width.

A fixed width means a bound, so there is one: `ErrDepthTooDeep` refuses a
traversal deeper than the guard can hold (121 levels for a uuid key, 235 for a
bigint) rather than trusting the server's `sql_mode` to turn the overflow into
an error. PostgreSQL's array has no width and so no bound.

Both shell gates now build a four-level chain and a two-node cycle and assert
the ANSWERS — four rows and two — because a guard that returns the depth
bound's worth of rows is accepted by the server and wrong. Removing the guard
reports 200. The end-to-end traverses a real tree on both engines: depth
bounds, ancestors, and a cycle that must terminate.

Also covered live for the first time, on both engines: declared PROJECTIONS,
the unit-of-work flush in foreign-key order, and soft delete across every
cross-table read — the plan, the batch loader, the join, the aggregate, the
union and the semi-join, asserted as a delta of exactly one row each rather
than against absolute counts.

One test-harness bug worth recording: the first version of the gate anchored
its assertion on a `-- label` comment, which the client strips. It read an
empty string and passed — for exactly the reason it was written to catch. The
probe is labelled in the RESULT SET now.

## v0.12.0 — 2026-09-12

**If you generate for MySQL or MariaDB, regenerate.** v0.11.0 shipped with
every fetch plan on a default storm model broken on those targets: a bound key
list carried storm's own type name into the JSON_TABLE clause that unpacks it,
and `storm.Model` gives every table the key that triggers it. The end-to-end
had one table, so nothing had ever loaded a relation. It has two now, and the
afternoon that took found four defects.

Generated PostgreSQL output changes by one comment and nothing else.

### The semi-join in a MySQL package was PostgreSQL SQL

`havingSpecs` called `pgsql.ExistsOpen` unconditionally, so
`AuthorHavingPosts` in a MySQL package came out with double-quoted identifiers
— SQL that parses nowhere. It survived every unit test, both golden suites and
both shell gates, because the context file is generated ONCE PER PACKAGE rather
than per table, and so kept a hard-coded dialect while everything generated per
table went through the seam.

The existing seam gate checks that the lowering is ASSIGNED in one place; it
cannot see a call that skips it. There is now a second AST gate that accounts
for **every** direct reference to a dialect package from `codegen/`, with the
reason each is dialect-independent — a conflict target, a lock's Go method
name, a column-case convention, a traversal direction. Two more leaks turned up
while writing the table: a join's CTE embedded PostgreSQL's aggregate SQL
(unreachable today, because MySQL refuses a join with a CTE first, but a leak
waiting for the refusal to be lifted), and the row-lock methods were generated
from PostgreSQL's mode list rather than the target's.

Generated PostgreSQL output changes by one COMMENT and nothing else.

### Joins, aggregates, semi-joins, unions and row locks, run against both servers

The end-to-end had one table, so nothing had ever loaded a relation, joined,
grouped, merged or locked through generated code on MySQL. It now has two
tables, a foreign key, a named plan, a declared join, a declared aggregate and
a declared union, and it runs all of them against MySQL 8 and MariaDB 11.4 with
real rows — asserting the ANSWERS, not the SQL: which parent each child was
attached to, that a semi-join does not multiply the parent by its children,
that the union's ordering applies to the merge rather than within each branch,
and that a plan still costs exactly two round trips.

### Every fetch plan on a default model was broken on MySQL

Three defects, all found by the same test: a generated package with TWO tables,
a foreign key and a named plan, run against both servers with real data. The
existing end-to-end had one table, so nothing had ever loaded a relation.

**The generator emitted storm's type name into MySQL's SQL.** A bound key list
crosses as one JSON document and is unpacked by `JSON_TABLE(?, '$[*]' COLUMNS
(k <type> PATH '$'))`, and codegen filled `<type>` with `c.Type.SQL()` — which
is `uuid`, PostgreSQL's word for `BINARY(16)`. MySQL cannot parse it. Every
storm model has a uuid primary key, so that was every fetch plan and every
`In` predicate on an id. The spelling now comes from the lowering
(`Lowering.KeyType`), like every other piece of SQL text, and delegates to
`compile/myddl` rather than restating the type map — two maps for one question
drift, and the direction they drift in is a key declared `BINARY(16)` by the
DDL and something else by the loader that joins against it.

**And a binary key cannot travel inside a JSON document at all.** JSON is text;
arbitrary bytes are not valid UTF-8. It goes as hex and comes back through
`UNHEX`, which keeps the comparison in the column's own type and therefore on
its index — wrapping the indexed column in `HEX()` instead would read the same
rows and lose the index doing it. The driver encodes a Go slice into that
document, which is the same job pgx does turning one into a PostgreSQL array.

**The connection collation was wrong, and it made every string list fail.**
The handshake sent `utf8mb4_general_ci`, which is not MySQL 8's default, so
comparing a table column against a `JSON_TABLE` column was error 1267,
"illegal mix of collations" — on every `In` over a text column. `SET NAMES
utf8mb4` at connect takes the server's OWN default rather than naming one, so
it is right on both engines.

The document is built by hand rather than by `encoding/json`, and its escaping
is a security property, not a formatting one: the values ARE the document, so
an unescaped quote ends the string early and the rest of a caller's value
becomes JSON syntax. Asserted against both servers with values that try
exactly that.

### Unix sockets, and the MySQL path held to the readiness gates

`Config.Addr` takes a unix socket path when it begins with `/`. Told apart by
the separator rather than by a second field, because a host:port cannot begin
with one and a second field could contradict the first. `TLSPreferred` does not
upgrade a socket — it is a file guarded by filesystem permissions and there is
no host name for a certificate to attest to — but `TLSRequired` still means what
it says, and over a socket it needs a `TLSConfig` naming who to expect rather
than silently skipping the check.

`docs/PRODUCTION-READINESS.md` gains §P6, which asks every P0–P2 question again
of `runtime/mydrv`, because a second engine does not inherit the first's
assessment: a different code path, a different decoder family, different error
codes. Two of them needed checking rather than assuming.

**Errors must not carry values, and this one was a character away from doing so.**
MySQL puts the offending value in its own diagnostic — `Duplicate entry 'x' for
key 'y'` — and mydrv recovers the constraint NAME from that message, because the
server does not send it as a field. A test now asserts on both servers that
neither storm's error text nor its metadata carries the value, that the server's
message stays reachable through `Unwrap`, and that a value containing an
apostrophe does not shift the parse. Removing the fix reports the constraint as
`"o"`.

Also recorded, at the call sites, why the two emulations stay emulations: `LOAD
DATA LOCAL INFILE` inverts who asks for what — the server names a file for the
client to send, so a compromised server can request anything the process can
read — and `CLIENT_MULTI_STATEMENTS` is the text protocol, with nowhere to put a
bound parameter.

## v0.11.0 — 2026-09-12

**MySQL 8 and MariaDB are runtime targets.** storm generates for them, emits
their DDL, and executes against them through an adapter that imports nothing
outside the standard library. An adopter who targets only PostgreSQL links
none of it, and PostgreSQL output is byte-identical to v0.10.0.

### MySQL and MariaDB are shippable

`runtime/mydrv` named four gaps in its own package documentation — no TLS,
`mysql_native_password` only, no pooling, cancellation that was a deadline
rather than a kill. All four are closed, each proved by a test that fails when
the feature is removed, and both engines are now runtime targets you can point
a production service at.

- **TLS.** `Config.TLS` is `TLSPreferred` (upgrade where offered, do not
  verify), `TLSRequired` (refuse a server without it, and VERIFY — a nil
  `TLSConfig` there is not `InsecureSkipVerify`) or `TLSDisabled`. The default
  does not verify deliberately: stock MySQL and MariaDB both ship a self-signed
  certificate, so a verifying default could not connect to either and would
  push callers to `TLSDisabled`, which is strictly less. The tunnel is asserted
  by the SERVER's `Ssl_cipher`, not by the client's own flag.
- **`caching_sha2_password`**, including the full-auth exchange MySQL 8
  requires the first time an account connects, plus `mysql_native_password` and
  the auth-switch request. Full auth puts the password on the wire in a
  recoverable form, so on a plaintext socket it is REFUSED
  (`ErrCleartextRefused`) unless the caller sets
  `AllowCleartextPasswordOverPlaintext`. The RSA branch is OAEP with **SHA-1**,
  not SHA-256 — the digest is OAEP's mask function and has nothing to do with
  the plugin's name. SHA-256 encrypts something the server cannot read and
  fails as "Access denied", indistinguishable from a wrong password, which is
  what it did until a test created a fresh account to force the exchange.
- **Pooling.** `mydrv.Pool` is a bounded pool and a `runtime.Executor`;
  `Pool.Begin` returns a `Tx` pinned to one connection. Pinning is a
  correctness requirement, not an optimisation: `BEGIN` is session state, so an
  unpinned transaction would open on one socket and commit on another.
- **Cancellation is real.** A cancelled context sends `KILL QUERY` from a
  second connection, so the statement stops on the SERVER and the connection
  survives to be reused. A socket deadline only stopped this process waiting
  and left the query holding its locks. The test reads
  `information_schema.processlist`; with the kill removed, it finds the
  statement still running.

**Rows stream, and the adapter reaches 1.07 allocations per row.** The reason
storm has a hand-written MySQL adapter is that number — go-sql-driver costs
8.07 on the same shape. Measured on the code that actually shipped, it was
**10.1**: every column was copied into a fresh slice and every row into a fresh
header. Materialising had a real reason (a result set holds the connection, and
a generated plan loading a relation would deadlock) that the pool made obsolete
and nobody revisited. Now `BenchmarkQuery200x8` reports 1.07 allocs/row and 6
B/row, decoding included, and `TestQueryCostsAboutOneAllocationPerRow` fails if
it regresses. The cost is stated: a result set holds its connection until
`Close`, and a second statement before then is `ErrRowsOpen` — a named error,
because the first version panicked several statements later with nothing to
connect the crash to the missing `Close`.

**Errors speak storm's vocabulary.** Constraint violations arrive as the same
`runtime.ConstraintError` and the same sentinels PostgreSQL produces, so a
handler is written once. Proved against both servers, because the codes differ
(3819 vs 4025 for a failed CHECK) and each quotes the constraint's name with
different punctuation. Nothing is invented where the engine makes no
distinction: MySQL has no exclusion constraint and surfaces a serialization
conflict AS a deadlock.

**And the dialect is reachable.** `storm generate -dialect mysql|mariadb` and
`storm ddl -dialect ...`; every engine-specific piece existed and none of it
could be asked for from the command line. Commands that read a live PostgreSQL
catalogue refuse a non-PostgreSQL dialect and say what to do instead.

Two defects found on the way, both by tests that put a real server between the
two halves of a contract:

- **A `FLOAT` column panicked the row decoder.** `fixedWidth` had no entry for
  it, so four bytes were read as a length-encoded value: the first byte became
  a length and every subsequent column in the row decoded from the wrong
  offset. `MEDIUMINT` and `YEAR` were missing too. Neither side's unit tests
  could see it — `mydec` hand-writes the bytes it expects and the binder's
  tests check what it produced — so the fix ships with a round trip of every
  type storm supports, against both servers. The row decoder is bounds-checked
  now: a packet that does not add up is an error, not a panic.
- **MariaDB rejects `GENERATED ALWAYS AS (...) STORED NOT NULL`**, which MySQL
  requires and enforces. Its grammar allows no nullability clause after
  `STORED`. `myddl.CreateFor(s, myddl.MariaDB)` drops it, and both forms are
  applied to both servers — a golden test proves the strings differ but cannot
  say which engine would have refused which.

### Upsert on a soft-delete table: audited, no defect

v0.10.0's notes flagged this as unaudited. It has been audited now, and the
answer is that it already worked — so this adds tests rather than a fix.

`t.Unique` on a soft-delete table produces a PARTIAL unique index, and
PostgreSQL infers an `ON CONFLICT` target from the keys **and** the predicate
together. Omit the predicate and it is SQLSTATE 42P10, "there is no unique or
exclusion constraint matching the ON CONFLICT specification" — at run time, on
the first row that actually CONFLICTS, which a test inserting distinct rows
never reaches. That is why it was worth checking rather than assuming.

storm already propagated the index predicate into the conflict target
(`ON CONFLICT ("email") WHERE deleted_at IS NULL`), because the code that
collects conflict targets reads it off the index and the soft-delete rewrite
produces a real index rather than a special case. Two live tests now hold that:
an upsert that genuinely conflicts, and one over a *deleted* row's address —
which inserts rather than resurrecting it, since a deleted row does not take
part in a partial index. Both are confirmed to fail with 42P10 when the
predicate is dropped from the conflict target.

No production code changed.

### `compile/mysql` — the query lowering, proven against a real server

The seam's second query implementation now exists, and every form it lowers has
been PREPAREd and EXECUTEd against MySQL 8.4.11 rather than asserted:

- **Backtick identifiers.** Not a style choice: default `sql_mode` has no
  `ANSI_QUOTES`, so `SELECT "id" FROM "users"` does not fail — it selects the
  *constant* `"id"`. A library cannot assume someone else's `sql_mode`.
- **The bare `?`**, through `runtime.Placeholder` — the carrier ADR-0010 decided
  and deliberately left unbuilt for want of a server to run the result against.
  The zero value is PostgreSQL's `$n`, so generated PostgreSQL output is
  byte-identical.
- **The list lowering**, which is the one that could have sunk M9. PostgreSQL
  lowers `In` to `= ANY($1)`: one placeholder for a whole list, so the statement
  text does not depend on the caller's data. MySQL's `IN (?,?,?)` has
  value-dependent arity — a shape key that is a function of *request data*
  rather than of the program. ADR-0010's `JSON_TABLE` form crosses it, and the
  `COLUMNS` declaration must be **typed to the column it matches**: declared
  `JSON` it compares a JSON scalar to a native value, which is both wrong and
  unindexable. Verified: one statement text across list lengths 0, 1, 3 and 5,
  and an index lookup still in the plan.
- **No output clause on insert.** MySQL 8 cannot return the row it wrote.

`scripts/check/mysql.sh` gained the gate that was missing, and it is the one
that would have caught the original defect: it PREPAREs and EXECUTEs every form
against a real server — through the container's own client, so storm still gains
no MySQL driver dependency for a check about SQL text. PREPARE is also the
stronger assertion, since it type-checks against the real schema, placeholders
included. Verified to fail with Error 1064 when the quoting regresses.

**One blocker is not syntax.** `compile/pgsql` says of `RETURNING` that it "is
not an optimisation here, it is the only correct way to learn a generated id or
a DEFAULT the database computed. Reading them back with a second SELECT races
every other writer." MySQL 8 has no `RETURNING`, and `LAST_INSERT_ID()` reports
an `AUTO_INCREMENT` and nothing else — not a uuid default, not a server
timestamp, not a generated column, which is most of what `storm.Model` asks for.
So `mysql.InsertStmt` **refuses** a non-empty returning list rather than dropping
it and handing back a zero id. It is a model constraint on a MySQL target, not a
lowering to write; MariaDB has the clause and would not need it.

Also measured: row comparison crosses, so keyset pagination is unchanged; all
six lock modes cross, and a test pins their numbering to PostgreSQL's, because a
mode is an *index* into the generated statement-cache array and a divergence
would take a different lock than the caller asked for — silently, both being
valid SQL. `NULLS FIRST/LAST` does not exist, and MySQL's own null ordering is
exactly the two placements storm can ask for, so the plain form is correct.

The server gate now PREPAREs and EXECUTEs **24 statement forms**, every ordering
direction and every lock mode among them.

`codegen` still refuses `DialectMySQL`: it calls `compile/pgsql` for every
statement it emits, whichever dialect was asked for. Wiring that is mechanical
but wide — 68 functions across 13 files — and the driver is unchanged and still
the long pole.

### M9 re-estimated: the MySQL dialect emits PostgreSQL SQL, and now refuses to

`docs/PLAN.md` said M9's remaining cost was "the wire-level driver, nothing
else". That was wrong, and this is the measurement that says so.

The dialect seam has two implementations of the **decode** side
(`runtime/mydec`) and two of the **DDL** side (`compile/myddl`). It has one of
the **query** side: `compile/pgsql` serves both dialects, and `codegen.Dialect`
only selects a decoder family. So a MySQL-dialect package came out carrying
PostgreSQL SQL. Against MySQL 8.4.11:

| Emitted | MySQL says |
|---|---|
| `SELECT "id" … FROM "my_users"` | **Error 1064** — default `sql_mode` has no `ANSI_QUOTES`, so a double-quoted name is a string *literal*, not an identifier |
| the insert's output clause | **Error 1064** — MySQL 8 has no such clause |
| `$1` placeholders | `?` is the placeholder |

`compile/myddl` is fine and applies cleanly; `scripts/check/mysql.sh` has been
proving that all along and is honestly scoped — it checks DDL and says so.

**`codegen.TestMySQLGeneratedPackageCompiles` passed throughout.** Compiling and
executing are different claims, and that is R9's own lesson one level up: a seam
whose second implementation does not build is a bad hypothesis, and one that
builds while emitting the other dialect's SQL is worse, because the gate reads
as though it works.

**So generation refused, for a while.** This is the state partway through the
release — by the end of it `codegen` speaks MySQL and the refusal is gone; it is
recorded because the refusal is what made the gap visible. `codegen.Package` and
`codegen.File` returned `ErrMySQLQueryLoweringMissing` for `DialectMySQL` rather
than emit a package no server will accept — a construct the target cannot express is a generation
error, and silence is not an option this codebase allows. storm's own seam tests
opt out through `AllowUnexecutableMySQLForTest`, because the decode property
they assert is real and worth keeping.

Nothing about PostgreSQL changes, and generated PostgreSQL output is
byte-identical.

**M9's real scope**, for whoever starts it: `compile/mysql` (backtick
identifiers, the `?` placeholder carrier ADR-0010 decided and did not build, no
output clause on insert, and the `JSON_TABLE` `IN`-list lowering) **and** the
driver, which is unchanged and still real. The 4-week estimate counted the
driver only.

### codegen speaks MySQL

`DialectMySQL` generates a package that compiles, and every statement it emits
PREPAREs and EXECUTEs against MySQL 8.4.11 — backticked identifiers, bare `?`
placeholders, no output clause. That had never happened: the dialect had one
query implementation, PostgreSQL's, serving both targets.

Three blockers, each decided rather than worked around:

- **A Go raw string literal cannot contain a backtick**, and Go has no escape
  for one. codegen emitted every statement as one, which is exact for
  PostgreSQL and impossible for MySQL, whose identifiers *are* backticks. The
  delimiter is now chosen by content. PostgreSQL output is byte-identical,
  because none of it contains a backtick — which is what makes this a fix and
  not a reformatting of every generated file.
- **The insert differs in shape, not text.** `Insert(ctx, ex, r *Row)` scans the
  returned row back into `*r`; with no returning clause there is nothing to
  scan. It keeps the signature — so a model moving between targets does not
  change shape at the call site — and the generated doc comment says `r` is
  unchanged, because that is the only place it can be acted on.
- **Upsert is skipped, not approximated.** `ON DUPLICATE KEY UPDATE` names no
  conflict target; it fires on any unique key. Every generated method is named
  after the index it watches, so a caller who wanted one gets an
  undefined-method compile error instead of the wrong row being updated.

`codegen.lowering` is the Dialect generalisation `compile/pgsql` said was
waiting for a second implementation — a struct of function values, so the
PostgreSQL side is the pgsql functions themselves and cannot drift.

`TestMySQLGeneratedPackageCarriesMySQLSQL` is the gate that was missing: it
fails if a PostgreSQL identifier, placeholder or output clause reaches MySQL
SQL. Verified both ways.

**The original defect is closed everywhere it existed.** Joins, aggregates,
unions, top-N and recursive reads still went through `compile/pgsql` whichever
dialect was asked for — the same bug, unfixed for exactly the constructs nobody
had generated yet. They refuse now, naming the construct and the target, rather
than emitting another dialect's SQL. Correlated semi-joins were *lowered*
instead of refused: they are standard SQL in shape, and any model with relations
needs them.

**The batch loader crossed** — the construct M9's exit gate names, and where the
dialects genuinely part company. PostgreSQL binds a whole parent-key list as one
array and unnests it; MySQL has neither an array type nor `unnest`, so the list
arrives as a bound JSON document that `JSON_TABLE` turns back into rows. Both
the lateral and window forms PREPARE and EXECUTE on 8.4.11, return correct
greatest-n-per-group, and the plan shows `Index lookup … (org_id=_storm_p._storm_k)`
— ADR-0010's claim, now measured through storm's own lowering. Two placeholders
whatever the list length.

The `COLUMNS` declaration is typed to the key it joins against; declared `JSON`
it compares a JSON scalar to a native value, which is wrong *and* unindexable.
`scripts/check/mysql.sh` asserts two index plans now, and fails if either
regresses.

**Unions cross**, with the expression renderer they need. It is a second
implementation rather than compile/pgsql's parameterised, because four of that
one's decisions are PostgreSQL facts its own comments say so: the division cast
("MySQL's `/` already yields a decimal, and its back end must not inherit a cast
it does not need"), `FILTER (WHERE …)`, `::numeric`, and `arithOp` falling
through to `" ? "` — an operator in PostgreSQL and a *bound parameter* here, so
an unknown one would silently add to the statement's arity. Each is refused
rather than approximated; each changes the result, not the spelling.

**A generator could carry half a dialect.** The decoder family and the query
lowering were assigned separately at five call sites, and four set only the
decoders — so a context file's unions rendered through a zero lowering. They are
resolved together now (`setDialect`) or copied together (`inheritDialect`), and
a test fails if anything else touches either half. It found the fifth site
itself.

**Joins cross**, with the placement that would have been silently wrong. A
joined table's soft-delete predicate goes in its `ON` clause, never the `WHERE`.
Verified against 8.4.11:

| org | members | in the result |
|---|---|---|
| alpha | one live | its email |
| beta | **only a deleted one** | **NULL-extended, still present** |
| gamma | none | NULL-extended |

In the `WHERE`, `beta` vanishes and the `LEFT JOIN` has quietly become an inner
join. A join that materialises a declared aggregation as a CTE is refused —
MySQL *has* `WITH`, but not the `FILTER` and `GROUPING SETS` forms an
aggregation may carry, and aggregates have no MySQL lowering yet.

**Recursive reads cross.** MySQL 8 has `WITH RECURSIVE`, so the shape carried
over; the cycle guard did not. PostgreSQL accumulates visited keys in an
*array* — `ARRAY[k]`, `path || k`, `NOT k = ANY(path)` — and MySQL has no array
type. The path is a HEX string joined by commas, tested with `FIND_IN_SET`.

HEX rather than `CAST(… AS CHAR)` because the key may be a `BINARY(16)` uuid —
which is what `storm.Model` uses — and a raw binary cast can contain the comma
that separates the list, which would make the guard read one visited key as two
and stop guarding. HEX output is `[0-9A-F]` for every input type, so the
separator cannot occur inside an element.

Verified on 8.4.11: a subtree traverses to the right depths, ancestors walk
upward, and a 6↔7 cycle terminates at depth 2 rather than running to
`cte_max_recursion_depth`.

**Aggregates cross, and with them the whole query side.** Every declared read
storm generates now has a MySQL lowering — base reads, projections, writes,
batch loads, semi-joins, unions, joins, recursive reads and grouped reads. The
blanket "this construct has no lowering" mechanism is gone, because nothing is
left in it: what a dialect cannot express is refused by the lowering that would
have emitted it, naming the part rather than the whole.

Aggregates are where MySQL is genuinely *weaker*, not differently spelled:

- **`GROUPING SETS` and `CUBE` do not exist** — Error 1064, measured. MySQL has
  only `WITH ROLLUP`, which produces subtotals along one *prefix* of the
  grouping columns rather than arbitrary combinations, so emitting it for a cube
  would return fewer rows than the declaration asked for. Refused.
- **`ROLLUP` is a suffix**, not a function wrapping the list.
- **`NULLS FIRST`**, which keeps subtotals above the detail they summarise, is
  free ascending (MySQL already sorts NULLs first) and costs an
  `ISNULL(x) DESC` sort descending.

M9 now needs the driver, and only the driver — which is where the milestone
started. The query side turned out to be the part nobody had counted.

**MariaDB is a target, and it is not "MySQL plus RETURNING".** Measured against
11.4.13: it gains `INSERT … RETURNING` and loses `LATERAL`, `GROUPING()`,
ordered `WITH ROLLUP` (Error 1221) and `FOR SHARE` (`LOCK IN SHARE MODE`
instead). Everything else crosses.

What it buys is real: a model using `storm.Model` generates for MariaDB and its
insert **returns the row it wrote** — verified on the server, id and both
timestamps came back — which MySQL 8 cannot do at all. That removes the
insert-shape divergence between dialects entirely.

`compile/mariadb` holds exactly those five differences and shares the rest with
`compile/mysql`; `codegen`'s `mariadbLowering` starts from MySQL's and overrides
five fields, which is what a struct of function values is for. A second full
implementation would be four fifths duplicate, and that four fifths is where the
drift would happen.

**And the driver question is now measured** rather than inherited
(`internal/mysqlspike`, a separate module so storm's `go.mod` gains no MySQL
dependency). Against 8.4.11, 200 rows × 8 columns: **8.07 allocations per row**
through `driver.Rows` directly, 10.1 through `database/sql` — one per column per
row at the floor, exactly what ADR-0007 refuses.

The shape is the real blocker, not the count. `driver.Value` carries *decoded*
values (`int64`, `[]uint8`), not wire bytes, so `RawValues() [][]byte` cannot be
satisfied without re-encoding — and the driver has already done the decoding
`runtime/mydec` exists to do. The fork is not an optimisation over the wrapper;
the wrapper cannot satisfy the port at all. Divergences to expect: MySQL
has `WITH ROLLUP` but no `GROUPING SETS` or `CUBE`, and no `FILTER (WHERE …)`.

## v0.10.0 — 2026-09-08

### Soft delete reaches every read, including the cross-table ones

v0.8.0 and v0.9.0 guarded the single-table reads and **refused** a declared
join, aggregate, fetch plan or union that touched a soft-delete table, because
storm could not attach the predicate to the right alias. It can now, so the
refusal is gone and those reads carry it.

Two placements are the whole point, and both would look fine in review:

- **A joined table's predicate goes in its `ON` clause, not the `WHERE`.** For
  an inner join the two are equivalent. For a `LEFT JOIN` they are not: filtered
  in the `WHERE`, a parent whose only child is deleted is *dropped*, and the
  outer join silently becomes an inner one. In `ON`, the parent survives with a
  NULL-extended child — which is exactly what it gets when it has no child at
  all. The driving table's predicate does belong in the `WHERE`; it has no `ON`
  of its own.
- **A recursive read is guarded in both halves.** A recursive CTE reads the
  table twice. Guarding only the anchor lets a deleted row re-enter on the
  second iteration and bring its whole subtree with it.

Also now carrying it: unions (per *branch*, since branches read different tables
and only some soft-delete), per-parent top-N batch loads (*before* the limit, so
a parent whose most recent N children are deleted still gets its live ones),
`EXISTS` semi-joins (qualified to the inner alias, so "has a related row" is not
satisfied by a row the child's own package would refuse to return), and declared
aggregates.

Fetch plans needed nothing: they load through the child's own generated package
and inherit its predicate. The refusal was over-cautious about that one — what
it needed was a test, which it now has.

**How this is kept honest.** `pgsql.Live` is a distinct type, and every read
builder that names a table takes one. A `string` parameter can be forgotten by
passing `""` out of habit; a named type made the compiler list all eleven call
sites when it was introduced, and will list the next one too.

Generated output for tables that do not opt in is byte-identical.

## v0.9.0 — 2026-09-08

### Soft delete: uniqueness now means "among the rows that are alive"

v0.8.0 shipped soft delete and *refused* `t.Unique(&u.Email)` on a soft-delete
table, telling you to write `t.Index(&u.Email).Unique().Where("deleted_at IS
NULL")` by hand. The refusal was right about the hazard — a marked row keeps its
key, so a plain UNIQUE promises the address can never be used again, including
to the person coming back — and wrong about whose problem it was. Everyone
declaring a soft-delete table and a unique key on it means the same thing, and
making each of them spell out the predicate hands back the one job a compiler is
for.

A uniqueness declaration on a soft-delete table is now emitted as a partial
unique index over the live rows:

```go
t.SoftDelete(&u.DeletedAt)
t.Unique(&u.Email)
```
```sql
CREATE UNIQUE INDEX uq_users_email ON users (email) WHERE deleted_at IS NULL
```

| Rows | Allowed? |
|---|---|
| one live + any number of deleted, same email | **yes** — this is the point |
| two live, same email | no |
| two deleted, same email | yes |

Composite keys are scoped the same way, and the index keeps the name the
constraint would have had — so a table that gains soft delete later does not
also rename its keys. An index you declared with your own `.Where(...)` is left
exactly as written.

Where the *other* reading is meant — an external identifier that must never be
reissued, a slug reserved permanently on first use —
`t.UniqueAcrossDeleted(...)` and `t.Index(...).Unique().AcrossDeleted()` keep a
real constraint covering every row, deleted or not.

This is storm rewriting what the model said, which it does not do lightly. It is
justified because the alternative reading is not what anyone means by declaring
both of those things, and because the rewrite is visible: in the emitted DDL, in
`storm diff`, and in the index name.

**The round trip is part of the feature, not a hope.** A partial unique index
that does not read back is a migration that never converges — `storm diff`
proposes the same index on every run and an adopter learns to ignore it. Tested
model → DDL → introspect → diff, and the diff is empty.

Nothing else changes from v0.8.0. A model that already wrote the partial index
by hand keeps working and generates the same DDL.

Verified against PostgreSQL: a live row takes a deleted row's email, three
deleted rows share one address, two live rows are still refused, and
`UniqueAcrossDeleted` still blocks reuse of a deleted row's identifier.

## v0.8.0 — 2026-09-08

### Soft delete — opt-in, per table, and the predicate cannot be forgotten

```go
func (u *User) Schema(t *storm.Table) {
        t.SoftDelete(&u.DeletedAt)
        t.Index(&u.Email).Unique().Where("deleted_at IS NULL")
}
```

`Delete` marks the row, `HardDelete` removes it, `Restore` brings it back, and
each has a queueable `...Op` form. `Update` will not match a deleted row.

Soft delete has been on the rejected list since the beginning, and the entry is
worth reading before this one: *"every query that forgets the predicate returns
wrong rows, and unique indexes stop meaning what they say"*. That entry also
ended `Available as an explicit, opt-in, per-table decision` — which was true as
a design position and false as a description of the code. It is now the code.

**Why a compiler may offer what a runtime ORM should not.** The GORM failure is
not that soft delete exists, it is that the predicate is applied by a callback
that any query can escape, so correctness becomes a thing every call site has to
remember. storm compiles its statements: the predicate goes in as a *declared*
one, ANDed ahead of the caller's, using the same `SpliceTreeWhere` a declared
join filter already used. A call site can narrow what it sees and has no way to
widen it. There is no query to forget it in — and one place in the generator
decides, so a new read path cannot quietly opt out.

**The second hazard is a build error, not a footnote.** A marked row keeps its
key, so `t.Unique(&u.Email)` on a soft-delete table promises the address can
never be used again — by anyone, including the person coming back. Nothing fails
at declaration time, nothing fails at migration time, and it fails the first
time somebody re-registers. PostgreSQL can only express "unique among live rows"
as a partial index, so that declaration is refused and told what to write. It is
NOT silently rewritten: "unique across deleted rows too" is a real thing to
want, and quietly changing what a declaration means is the implicitness this
feature exists to avoid.

**What is refused rather than shipped half-working.** A declared join,
aggregate, fetch plan or union that reads a soft-delete table fails the build.
Those name several tables under aliases and storm does not yet attach the
predicate to the right one; shipping them unguarded would put the exact failure
the feature prevents *inside* the feature. Read such a table through its own
generated package, or write the query with `storm.SQL`. Lifting this is
follow-up work, and the refusal names both workarounds.

**Two defects the tests found.** `DeleteOp` — the queueable, unit-of-work form —
still pointed at the hard delete, so a queued delete would have destroyed a row
the caller believed was recoverable, with nothing at the call site to say which
of the two it got. It also meant the generated package did not compile, which is
the only reason it was noticed at all. And the live test could pass having run
nothing: the generated package is exercised in a subprocess, and a `STORM_DSN`
that did not survive the exec would have skipped and reported success for an
untested feature. It now fails loudly, and the caller asserts each test ran.

Verified against PostgreSQL: a deleted row leaves every read and stays in the
table, deleting twice reports `ErrNoRow`, the address of a deleted row can be
claimed again, restore round-trips, and only `HardDelete` actually removes.

## v0.7.0 — 2026-09-07

### `migrate.Auto` — automigrate, and the ADR that had to be amended for it

storm can now apply its own DDL: `migrate.Auto(ctx, conn, s, opts)` and
`migrate.AutoPool(ctx, pool, s, opts)` diff the live schema against the model
and apply the result. ADR-0001 forbade exactly this, and the amendment is in the
ADR rather than in a commit message, because the reasoning is the interesting
part: the ban said "silent production schema change", and the load-bearing word
was **silent**. Applying DDL is not the danger; applying it implicitly,
unserialised, in part, and without a gate on data loss is. So each of those is
answered instead of the whole thing being refused:

- **Never implicit.** No `init`, no hook, no path a query reaches. A function
  you call, in a package you import on purpose.
- **Never destructive by accident.** A plan containing a drop, a narrowing, or
  a NOT NULL with no default returns `*DestructiveError` and applies **nothing**
  — not the destructive steps minus the rest, nothing. `AllowDestructive` opts
  in after you have read them off the error.
- **Never twice.** A session advisory lock, and the plan is computed *after*
  taking it, so replicas that queued re-diff against the winner's work and find
  nothing to do. Four processes starting together apply one migration.
- **Never in part.** Every transactional step shares one transaction, which
  PostgreSQL supports for DDL.
- **Never a lock queue.** `lock_timeout` defaults to 3s on every step, because
  the outage an `ALTER TABLE` causes is the *wait*: while it queues for its
  ACCESS EXCLUSIVE lock, every query arriving behind it queues too. There is
  deliberately no default `statement_timeout` — waiting blocks other sessions,
  running long only costs the migration.
- **Never observable afterwards.** `search_path` and `lock_timeout` are restored
  before returning, on a context detached from the caller's so a cancellation
  cannot skip it. `AutoPool` pins one connection for the whole migration —
  the advisory lock is session-scoped, so a migration spread across pooled
  connections would not hold it at all — and that connection goes back to the
  pool as it came.

`storm diff` is unchanged and is still the recommended path for a production
database with data in it. No CLI command applies DDL.

**Two defects the tests found, both in the concurrency the feature exists for.**
`CREATE SCHEMA IF NOT EXISTS` is not atomic — it reads the catalog and then
inserts, so four processes arriving together all found the namespace missing and
three failed on `pg_namespace_nspname_index`. It had been placed *before* the
lock on the reasoning that it was idempotent, which it is; "idempotent" and
"safe to race" are different properties and `IF NOT EXISTS` only claims the
first. And the concurrent-index path set `lock_timeout` on the *session*,
because a `CREATE INDEX CONCURRENTLY` has no transaction to scope a `SET LOCAL`
to — through `AutoPool` that setting rode the connection back into the pool and
stayed there.

**A third defect, found by an enum.** PostgreSQL runs `ALTER TYPE ... ADD VALUE`
inside a transaction quite happily but refuses to let anything *use* the new
label until that transaction commits (SQLSTATE 55P04, "unsafe use of new
value"). A model change as ordinary as adding a status and defaulting a column
to it therefore could not be one transaction, and failed every time. Auto now
commits enum-label additions first, on their own, then everything else as one
transaction, then the concurrent index builds. Committing the labels separately
costs nothing that was ever available: PostgreSQL has no `DROP VALUE`, so there
was no rollback to give up.

**`storm diff` had the same defect, and it is fixed too — this is a behaviour
change.** It wrote the `ADD VALUE` and the step using it into one `.up.sql`, and
a runner that wraps a file in a transaction (golang-migrate does) could not
apply it: storm was generating migrations no runner could run. Each label now
gets a file of its own, numbered first, exactly as `CREATE INDEX CONCURRENTLY`
steps already did — so **a diff that adds an enum label now writes one more file
than it used to**. `Change.AddsEnumValue()` exposes the fact for anything else
applying a `Plan`. The test applies every generated file the way golang-migrate
would — alone, in a transaction — because a file storm wrote that cannot survive
that is not a migration.

**Verified against two schemas storm did not write.** argus's ten hand-written
SQL migrations were applied to a scratch database, introspected into the IR, and
`Auto` rebuilt the whole ten-table schema from nothing — round trip clean, and
idempotent on a second call. anubis's real model (the one shipping on v0.6.3)
applies, verifies clean and is idempotent. That is the exercise that found the
defects in v0.6.4 and v0.6.5, and it is the only evidence worth much.

**A boundary rewritten rather than quietly widened.** `migrate/` was exempt from
the "pgx lives in `runtime/pgxdrv`" rule because it was build-time code, and it
is not any more. The narrower property that replaced it is now machine-checked:
`scripts/check/boundaries.sh` fails the build if pgx reaches the *root* package's
dependency closure, so `import "github.com/gsoultan/storm"` still links no
driver and automigrate stays something an adopter opts into. Verified to trip
both ways.

## v0.6.7 — 2026-09-07

### `storm.ParseUUID`

`UUID` could print itself and not read itself, which is half a type — and the
missing half is the one an adopter needs, because an HTTP API takes a uuid as a
path segment and every adopter was writing this function. The first to try was
argus, migrating a `Session(ctx, id string)` read.

Case-insensitive, per RFC 4122: a uuid arriving uppercase from a .NET or SQL
Server caller is the same sixteen bytes, and `String` canonicalises the text on
the way out. That is normalising the spelling, not the identity.

The braced, URN and unhyphenated forms are refused. Those are different
syntaxes rather than different spellings, and accepting them would mean storm
quietly deciding which of several forms an application's ids are in.

## v0.6.6 — 2026-09-07

### `int4[]` — and the second adopter's schema is fully expressible

`integer[]` is one of the commonest array types in PostgreSQL and storm had no
Go type for it. `int8[]`, `text[]`, `uuid[]` and `numeric[]` were supported;
this one was omitted from any model that met it, and the first `storm diff`
then proposed dropping the column.

It decodes as `[]int32`, not as a widened `[]int64`: that is what the column
holds, and widening would double the allocation on every row to spare the
caller a conversion nobody asked for.

**On argus, the second adopter, `storm verify` is now at one pending change.**
The header that says "Nothing was dropped: every construct in this schema is
expressible" is finally true of an eleven-table database storm had never seen.
The remaining item is `CREATE INDEX` on a foreign key — storm indexes every
one, argus does not, and that is an opinion rather than a defect.

The progression across three releases, all measured against the same live
database: `verify` failed outright → **26** pending changes → **5** → **2** →
**1**.

**The test is a compile, then a decode.** A kind reaches nine per-kind maps in
`codegen`, and that file's own comment records three of them having been missed
once each while adding a type — so the generated package is built, not just
inspected. And the decoder is run against bytes PostgreSQL actually sent on a
binary connection, including the boundary values and a NULL element, because
this release's own predecessor twice shipped code that compiled and did not
work.

`[]int32` binds through pgx's generic encode path rather than a fast codec like
`int8[]`'s, which is a measurement to take before claiming otherwise.

## v0.6.5 — 2026-09-07

### An imported model can now be verified

v0.6.4 got `storm import` to produce a model that compiles. This gets that
model to *agree with the database it came from*. Measured on argus, the second
adopter: `storm verify` went from failing outright, to **26 pending changes**,
to **2** — and neither of those two is a defect.

**`BIGSERIAL` is a type, not a default.** It came back as
`.Default("nextval('audit_events_seq_seq'::regclass)")`, which names a sequence
that exists in exactly one database in the world, so `verify` failed on the
scratch apply and an imported model could never be checked at all.
`schema.Column` gains `Serial`, `pgddl` renders smallserial/serial/bigserial,
introspection recognises an integer that owns its sequence, and `.Serial()`
declares one. Round-trips through a live server as a fixpoint.

`Identity` is kept a separate fact rather than folded into it. Postgres backs
both with an owned sequence, so a reader that only asked "does this column own
a sequence?" would call an identity column a serial and propose an ALTER on an
adopter's first diff. `.Identity()` also exists now — the IR and the DDL for it
had been there since the schema package was written, and no model could say it.

**Constraint names are carried.** storm derives `fk_`/`uq_`/`ck_` names;
PostgreSQL's own defaults are `_fkey`, `_key`, `_check`. An imported model that
could not say the existing name proposed to DROP and re-ADD every foreign key,
unique and check in the database — a lock on every large table, and a rename of
constraint names an application may be matching on, to gain nothing.
`.ConstraintName(...)`, `t.UniqueNamed(...)` and `t.CheckNamed(...)` pin them,
and import emits them only where storm's derived name would differ.

**Uniques and checks are emitted, not listed as lost.** They were in the NOT
CARRIED OVER header with "re-declare with t.Unique(...)" — but the schema holds
the exact columns and the exact expression, so this was never a guess. Every
imported model needed hand-editing before its first verify could pass, for
facts storm could already state.

**Every default is emitted.** A filter skipped `gen_random_uuid()` and `now()`
on the grounds that `storm.Model` supplies them — but a column the embed
supplies never reaches that code, so the filter only ever fired where it was
wrong. A table with an `id` and a `created_at` but no `updated_at` does not
embed Model and lost both; a table that does embed it lost the default on any
other `now()` column. Eleven columns in argus.

**The header lied.** It printed "Nothing was dropped: every construct in this
schema is expressible" over a model that had silently omitted an `int4[]`
column — visible only as a comment forty lines down inside the struct. The
first `storm diff` then proposed `DROP COLUMN` on live data. Omitted columns
are listed where the promise says they are.

**Corrected from v0.6.4.** That release stopped pointerising nullable slices,
reasoning that a slice already carries nil. storm does not read it that way:
`isNullable` treats `[]byte` as nullable and `T[]` as not, so `storm.JSON` and
`[]string` both mean NOT NULL. Dropping the pointer did not simplify a
declaration, it changed one — a nullable jsonb came back NOT NULL, and the
first verify against the source database proposed `SET NOT NULL` on live data.
What `*storm.JSON` actually needed was for `inferType` to know the type, which
was the other half of v0.6.4. Caught by running verify against argus.

**The two remaining items are not defects.** `int4[]` has no Go type in storm
(`int8[]`, `text[]`, `uuid[]` and `numeric[]` do), and it is now disclosed
rather than silently dropped. And storm indexes every foreign key, which argus
does not — an addition, and the one storm is opinionated about.

## v0.6.4 — 2026-09-07

### Fixed: `storm import` could not import

Eight defects in the on-ramp, found by pointing it at a database it had never
seen — `argus`, a session-recording gateway with eleven tables — as the first
step of the second-adopter exercise M8 waits on. None of them needed a line of
migration to surface. They are listed in the order an adopter meets them.

**The command refused to run.** `storm import` prints the model implied by an
existing database, and it required a model first. In a module with none — the
only kind it serves — it exited with "no models found". Two more layers behind
it made the same assumption: `ShimDir` returned `""` for a modelless module, so
the bootstrap failed with `can't make .storm-bootstrap-N relative to <root>`, an
error naming a file the developer never created; and `tool.Main` built the model
eagerly before dispatch, refusing `import` for want of the very thing it
produces.

**Then it emitted a model that did not parse.** A referential action's value is
SQL text, and the emitter ran it through the column-name humaniser:
`t.Col(&m.Asset).OnDelete(storm.SET NULL)`. `CASCADE` and `RESTRICT` parsed and
then failed to compile as undefined identifiers, which is the same defect
wearing a better disguise.

**Then one that did not compile.** Two causes, both from one type table serving
two audiences: generated code imports `runtime` and `net/netip`, a model file
imports `storm` and stdlib. So an imported model named `runtime.JSON` and
`netip.Prefix` with no import for either. And an index over a foreign key
emitted `t.Index(&m.UserID)` against a struct whose field is `User`, because the
struct emitter turns a resolvable FK into a relation field and nothing else
knew.

**Then one `storm.Build` refused.** `storm.JSON` is a defined `[]byte`, absent
from `inferType`'s table and unreachable through the `Kind` switch, so a model
could not declare a raw jsonb column at all — only a struct or a map, both of
which impose a shape on a column whose point is not having one. It has a root
alias now, for the same reason `Decimal` and `Interval` do. Separately, nullable
slices were wrapped in pointers: a slice already carries its own null, and
`*storm.JSON` and `*[]string` are declarations storm rejects.

**Why the gate did not catch any of it.** `scripts/check/outsider.sh` did
exercise import, and checked that the output *parses*. A model that parses can
still name a package it does not import and a field that does not exist — this
one named both. The gate now compiles the imported model and hands it to
`storm.Build`, which is what an adopter does with it, and the stranger's schema
grew the shapes that broke it: a jsonb column, a nullable one, a nullable array
and an index on a foreign key. It caught a ninth defect immediately — this
release's own first attempt at the import list, which over-counted and emitted
an unused `time` import. The import list is now read off the rendered body,
because every version that reasoned about columns instead got it wrong, each
time one type along.

**Known, not fixed: `BIGSERIAL` does not round-trip.** It comes back as
`.Default("nextval('audit_events_seq_seq'::regclass)")` — faithful enough to
diff against the database it came from, and impossible to apply anywhere else,
so `storm verify` fails on the scratch apply. Expressing it needs a decision
about whether storm's IR grows a serial concept or normalises serial to
identity, and that is a design change rather than a fix.

## v0.6.3 — 2026-09-07

### Fixed: generated code did not pass `go vet`

Since v0.3.0 every generated package has carried `shape.gen.go`, whose
compile-time staleness check is an **unkeyed** struct literal of the model type.
Unkeyed is the mechanism, not an oversight: a keyed literal tolerates exactly
the changes the check exists to catch. But `go vet` reports unkeyed literals of
*imported* struct types, and an adopter runs vet across their whole module,
generated files included — so for four releases storm emitted code that failed
the adopter's build.

The check survives intact. A local defined type has the same underlying struct,
so the positional literal still fails to compile on an added, removed, renamed
or reordered field, and vet skips it because the type is declared in the file
that uses it:

```go
type shape m0.Role
_ = shape{m.Model, m.TenantID, ...}
```

**Why nothing caught it.** Every module here that would show it is one the root
`go vet ./...` cannot reach. `examples/orders` is a separate module. The codegen
fixtures declare their models in a test package, where storm correctly emits no
shape assertion at all, because that package cannot be imported — so the gate
that builds generated code was, on this file, gating nothing. And
`scripts/check/outsider.sh` — the stranger's-module check, written precisely
because an outsider sees what the repository cannot — compiled the generated
code and never vetted it.

It vets now, verified to fail before this fix and pass after, and CI vets the
orders example rather than only testing it.

Found by upgrading `anubis` off v0.2.0, whose CI runs `go vet ./...` — the same
exercise that produced v0.6.1, doing the same job.

**Regenerate to take this.** `shape.gen.go` is the only file whose contents
change.

## v0.6.2 — 2026-09-07

### Fixed: the MySQL dialect emitted code that could not compile

`codegen.PackageOptions.Dialect` has offered `DialectMySQL` since v0.3.0, and
the package it generated **had never been built by anything**. The dialect
tests assert the emitted TEXT calls `mydec`, and passed throughout while the
result referenced a decoder family it did not import, called a generic that
exists only in `runtime`, and assigned a three-value `Decimal` to one variable.

Four breaks, each fixed and each independently caught by the new gate:

- **The family import was never emitted.** A file calling `mydec.Bool` imported
  only `runtime`.
- **`Nullable` was prefixed with the family package.** It is generic over a
  decoder and returns the row's `runtime.Null[T]` — dialect-neutral, and the
  only name that is. `mydec.Nullable` does not exist and never did.
- **`mydec.Decimal` returned `(int64, int32, error)`** where the row field is a
  `runtime.Decimal`. It now returns the type the scanner assigns, with the
  digit parsing kept behind it so it can still be tested on its own.
- **Fallible decoders were called as infallible.** MySQL's temporal types read
  a leading length and can be handed one that does not match; PostgreSQL's read
  a fixed width and cannot. The emitter now asks the family instead of
  assuming, and `mydec` gained the `Null*` wrappers a fallible decoder needs,
  since `Nullable` takes one that cannot fail.

**`codegen.TestMySQLGeneratedPackageCompiles` is the gate.** It generates a
MySQL-portable model and runs `go build` on the result — verified to fail on
each of the four breaks separately. This is R9 answered as far as it can be
without a driver: a seam with one implementation is a hypothesis, and one whose
second implementation does not build is a worse one, because the tests read as
though it does.

**What this does not buy.** The generated MySQL read path builds; it has never
decoded a byte, because there is no driver to hand it one. See
[docs/PLAN.md](docs/PLAN.md) M9 for what remains, which is all of it.

**Nothing to regenerate on Postgres.** The emitter changed, so this was
measured rather than assumed: regenerating `examples/orders` against a live
server reproduces the checked-in files byte for byte. Only the version stamp in
each header moves.

## v0.6.1 — 2026-09-06

**Nothing to regenerate.** The only Go change since v0.6.0 is under `tool/` —
`codegen`, `compile`, `schema` and `runtime` are untouched — so `storm
generate` emits the same bytes and only the two verify commands behave
differently.

### Fixed: two tooling defects an adopter upgrade found

Both came out of moving `anubis` from v0.2.0 to v0.6.0 — the first time four
releases of surface met a real repository rather than a fixture.

**`verify -stale` ignored its own `-dsn` flag.** It re-read `$STORM_DSN`
directly, so a caller who passed the flag got a refusal naming `-dsn` as the
fix for something they had just done. Every other command threads the flag
through; this one had a copy of the lookup instead. `-dsn` already defaults to
the environment variable, so the fix is to use the value the dispatcher
already holds.

**`verify -pending` reported a whole model as pending when it had replayed
nothing.** storm reads `*.up.sql`; a migrations directory kept by hand or by
another tool commonly holds `0001_name.sql`, which matches nothing. The replay
then applied no migrations, the diff against an empty scratch schema wanted
every table, and the message said "model changed without a migration — run
`storm diff`" — which invites a migration that recreates tables the database
already has.

It now names what it skipped, and only in that case: an **empty** directory
still says `storm diff`, because there everything really is pending and that
really is the fix. The existing test caught the first attempt at this, which
had flattened both cases into one message.

## v0.6.0 — 2026-09-06

**Additive.** Generated code from v0.5.0 keeps compiling against this module —
nothing it calls changed shape. Regenerate to *get* the lock methods, since
they are generated; until you do, `storm verify -stale` will say so, which is
the same bargain every other regeneration makes.

### Row locking — `FOR UPDATE`, `SKIP LOCKED`, `NOWAIT`

The last gap with correctness stakes rather than convenience. A queue worker
claiming jobs, or a read-modify-write inside a transaction, had to leave the
typed path for `storm.SQL`.

```go
jobs, err := job.New().
        Where(job.Status.Eq("queued")).
        Order(job.CreatedAt.Asc()).
        Limit(10).
        ForUpdateSkipLocked().
        All(ctx, tx, nil)
```

Six methods — `ForUpdate`, `ForUpdateNoWait`, `ForUpdateSkipLocked`, and the
three `ForShare` forms — rather than one taking a mode, for the reason a column
has `Asc`/`Desc`/`AscNullsFirst`/`DescNullsLast`: there is no invalid state to
construct and the call site says what it does.

**The lock is part of the statement**, so it is part of the cache key: each
mode compiles its own statement rather than sharing one and differing by a
suffix nobody keyed on. Composing one still allocates nothing.

**`SkipLocked` returns fewer rows than `Limit` asked for**, which is the point:
two workers claiming ten each from one table get twenty different rows and
neither waits. Proven with two real concurrent transactions — removing the
clause makes the second worker block and the test hang, which is the only way
that assertion could have teeth.

**`NOWAIT` gets a classified error.** SQLSTATE 55P03 is now
`runtime.ErrLockNotAvailable`, and deliberately **not** `Retryable`: a
serialization failure means "run the transaction again", a held lock means
"someone else has the row", and an automatic retry loop on the second is a
spin.

**Locking is refused where the server would refuse it** — on `Count`, `Exists`,
declared aggregations and declared joins. PostgreSQL rejects a row lock with an
aggregate, a `GROUP BY`, a `DISTINCT` or a set operation, and on the nullable
side of an outer join; each was probed against a server rather than read from
the documentation. The refusal names the rule at the call site, where the
server would name a SQLSTATE on a query already in production.

A lock is held to the end of the **transaction**, so one taken on a pool is
released before the next statement runs and protects nothing. Said in the
generated doc comment, because it is the mistake that makes locking look like
it works.

`FOR NO KEY UPDATE` and `FOR KEY SHARE` are deliberately absent — the
parent-update/child-insert deadlock is real and rare, and a caller who has it
knows the exact SQL they want.

Every word of SQL in this feature — the clause, the method names derived from
it, the prose in the generated doc comments and the refusal messages — comes
from `compile/pgsql`. The dialect-seam test caught three attempts to keep it in
`codegen` and was right each time.

## v0.5.0 — 2026-09-05

**Upgrading requires regeneration.** `storm.SQL` statements are now pinned to
the text `storm generate` PREPAREd, and the check is fail-closed: a declaration
the generator has not seen does not run. Regenerate before you upgrade, or the
first raw query to execute will refuse. Everything else here is additive.

The headline is the escape hatch closing — that was the one place a caller's
string could reach SQL text. After it: unions, declared parameters, a much
larger aggregation surface, the anti-join, many-to-many, and seven correctness
fixes. The four reference documents were rewritten as-built and are now
compiled by tests, because all four described an API that did not exist.

**One of those fixes is a silent wrong answer** and is the reason this is
tagged rather than left on `main`: through v0.4.1 a table past 512 filterable
columns addressed the same column ids as a wrapped child in a composed
statement, and built the parent's predicate from the child package's fragment
table. Wrong rows, no error. See *a wide table mis-routed its own predicates*
below.

Two gaps in the declared surface also close here, both of the same shape —
something a real screen asks for every day that the generated API could not
say, so the query left the typed path for SQL.

### Top N by a measure: `OrderAsc` / `OrderDesc` on an aggregation

A grouped read was ordered by its grouping columns and nothing else, so an
output could never be the sort key. "The ten customers who spend the most"
meant reading every customer's total and sorting them in Go — a `LIMIT` the
database never saw, and a report that got slower with the table.

```go
top := a.Named("TopCustomers")
top.By(&o.Customer)
spend := top.Sum(&o.Total, "Spend")
top.OrderDesc(spend)
```

```sql
... GROUP BY "customer_id" ORDER BY "spend" DESC, "customer_id"
```

**The grouping columns are appended as a tiebreak**, which is the part that is
easy to leave out and expensive to debug. A measure is not unique and a top-N
report is exactly the query that pages: `LIMIT 10 OFFSET 10` over tied groups
is otherwise free to return one group on both pages and another on neither.
PostgreSQL promises nothing about the order of equal keys, and at small row
counts it looks stable — which is why the tiebreak is asserted on the emitted
SQL, where the assertion can fail, and not on a live page walk, where at
fixture size it cannot. The live test says so rather than implying otherwise.

Ordering names an OUTPUT, not an expression: PostgreSQL resolves a bare name in
`ORDER BY` against the select list first, so the alias and the aggregate are
the same plan, and a grouping set's subtotal NULLs stay visible where repeating
the expression would lose them. The handle has to come from the same
declaration — ordering by another aggregation's output is a build error naming
both, not a column the server cannot find.

### `And` and `AnyOf`: OR across whole conditions

`Any` ORs single predicates. An advanced-search panel — each row a field, an
operator and a value, rows ANDed within a group and the groups ORed — produces
`(a AND b) OR (c AND d)`, which had no expression in the generated API at all.

```go
q.AnyOf(
    order.And(order.Status.Eq("paid"), order.Total.Gte(big)),
    order.And(order.Status.Eq("trial"), order.Total.Gte(small)),
)
```

Nothing new was needed in the runtime: the predicate stream has been a postfix
token stream with arity-carrying group tokens since M2, and a `KOr` over `KAnd`
groups is what it was already able to represent. The generated builder was the
only thing that could not say it.

An empty group contributes nothing, so a screen that builds one group per
filled-in row needs no special case for the rows left blank. A group of one
predicate is that predicate — no parentheses the SQL did not need, so it caches
under the same shape as the equivalent `Where`. `NotAnyOf` negates the
disjunction, and over nothing it is not a `NOT` with no operand. Composing one
allocates nothing, asserted with `AllocsPerRun` rather than argued: a group is
a slice, and a slice is the thing that usually escapes.

### The query budgets are an option, not a source edit

A generated `Query` holds its predicate tree in fixed arrays, which is what
lets a warm call build its SQL without allocating. Past them the query returns
an error rather than dropping a predicate — but the error said "raise the
limits in codegen", and editing storm's source is not a knob an adopter has.

`codegen.Budgets{Scale: 2}` doubles every buffer: predicate tokens, sort terms,
and each per-type value arena. One factor rather than a size per buffer,
because the numbers are proportional to how often each kind of predicate
appears and scaling them together keeps the shape the measurement found. The
cost is the `Query` value every builder call copies, which `bench` pins, so it
is a trade made deliberately and not by default. The zero value generates
byte-identical output to before, and the overflow error now names the setting
and the scale it was generated with.

### Every index PostgreSQL has, and MySQL's own — declared, round-tripped, diffed

An index could name its columns, a direction, a method and a partial predicate,
and nothing else. The rest of what makes an index answer a question — the
operator class that lets a btree serve `LIKE 'abc%'`, the `INCLUDE` that makes
a read an Index Only Scan, a `gin_trgm_ops` behind `ILIKE '%abc%'`, a `brin`
over an append-only timestamp — was raw DDL outside the model, which `storm
verify` then reported as drift.

```go
t.Index(storm.Collate(&d.Slug, "C"), storm.NullsFirst(&d.Score)).
    Include(&d.Title, &d.PublishedAt).With("fillfactor", "70")
t.Index(storm.OpClass(&d.Body, "gin_trgm_ops")).Using(storm.GIN)
t.Index(&d.Ref).Unique().NullsNotDistinct()
```

Every clause round-trips. The emitter writes them in the order
`pg_get_indexdef` prints them, the introspection reader parses each back —
verified against the server's own output for every form, not the
documentation's — and the differ compares each, so a changed operator class is
a migration. The M1 fixpoint gate now runs over a fixture that uses all of it:
every access method, collation, both NULL placements, `INCLUDE`, storage
parameters, `NULLS NOT DISTINCT`, and expression keys.

**Fifteen declarations are refused at build time**, most of them ones the
database would accept. PostgreSQL records only the non-default NULL placement,
so an ascending key declared `NULLS LAST` is stored, read back without the
clause, compared against the model, and dropped and recreated on every
`storm diff` — a migration that never converges. That, an operator class on
the wrong method, `INCLUDE` on a gin, a brin parameter on a btree, two indexes
that would generate one name: each fails the build naming the fix.

**MySQL gets its own forms and its own refusals.** `storm.Prefix(&m.Body,
191)` is the only way a `TEXT` column can be indexed there at all, and a
`TEXT` key without one is refused because MySQL refuses the `CREATE`;
`storm.FullText` and `.Invisible()` render; a partial index, an `INCLUDE`, an
operator class or a gin are listed by `storm portable mysql`. The PostgreSQL
commands refuse the MySQL-only facts the same way, because a prefix index
silently widened to the whole column is a different index with a different
cost.

**Extensions are installed `WITH SCHEMA public`.** Without that an extension
lands in the first schema of the search path — the scratch namespace, when a
migration is replayed or a model normalised — and vanishes with it, leaving a
named operator class "does not exist" everywhere else while `IF NOT EXISTS` is
satisfied by the wrong copy. Found by the round-trip test's second schema. The
classes storm installs are qualified `public.…`; one the model qualifies
itself is left alone, which is how a host that keeps extensions elsewhere
declares it.

### `storm diff -concurrently`: index builds that do not block writers

`CREATE INDEX CONCURRENTLY` is the only index build a table with traffic can
afford, and it cannot run inside a transaction block — which is what every
migration runner puts a file in. So each such statement is written to a
migration file of its own, holding that one statement under a
`-- storm:no-transaction` marker, and `verify -pending` replays the directory
the way a runner would: each file alone, the search path set on the session
rather than prepended. The old replay prepended it, which made every file a
multi-statement string, which PostgreSQL runs as one implicit transaction —
and a correct concurrent migration would have been reported as broken. The
test proves the refusal as well as the fix. An index on a table the same plan
creates stays plain, inside the transaction that creates the table.

### Upsert: every unique index is a conflict target, and `DoNothing` exists

`ON CONFLICT` could only name a primary key or a declared `UNIQUE`
**constraint**. That left out the two forms storm generates for the commonest
upsert there is, because both are **indexes**: `t.Unique(storm.Lower(&u.Email))`
becomes a unique index — a PostgreSQL `UNIQUE` constraint cannot hold an
expression — and so does `t.Index(...).Unique()`. Case-insensitive email, the
canonical upsert target, had no `OnConflict` method at all and no message
saying why.

A partial unique index carries its predicate into the specification, which is
not decoration: PostgreSQL infers the index from the keys **and** the
predicate, and without it the insert fails with SQLSTATE 42P10 at run time, on
the first row that actually collides — a path a test inserting distinct rows
never reaches. Verified against the server rather than the documentation.

```go
n.OnConflictLowerEmail()              // ON CONFLICT ((lower(email))) DO UPDATE SET …
n.OnConflictTenantSlug()              // ON CONFLICT ("tenant", "slug") WHERE deleted_at IS NULL
```

**`DoNothing()`.** The idempotent insert was reachable only by accident —
`DO NOTHING` was emitted when the caller happened to assign no updatable
column. On its own it names no index, so any unique violation is the no-op;
after an `OnConflict…` it is that one index. It returns the new
`runtime.ErrConflict` when the row was already there, because `DO NOTHING`
suppresses `RETURNING` and "no row" is the SUCCESS case of an idempotent
insert: a caller that reads it as a failure retries forever.

**A key column is no longer assigned from `EXCLUDED`** — it is equal on both
sides, which is why the row conflicted. An expression key's column still is:
`lower(email)` matching does not make the emails equal, and the spelling the
caller sent is the one they meant to store.

**Bulk upsert.** `InsertOp(row)` writes every column of a `Row` and cannot
conflict, so ingesting a batch that should overwrite what is already there
could only be done one round trip at a time. `n.Op()` is the builder as a
queueable statement, mask and conflict clause intact, on its own statement
cache because the batch form has no `RETURNING`.

Generation now also refuses a table with more than 56 insertable columns: the
insert statement cache keys the column mask and the conflict byte in one
`uint64`, and past that the byte overflows and two different conflict clauses
share a cache entry — the second insert running the first's statement, which
is a wrong write with no symptom.

### Fixed: a batch with no callback hung the connection

`Executor.Batch` takes a per-statement callback, and every implementation
called it unconditionally. A caller who only wants to know whether a bulk
insert worked — which is most of them, and now every caller of `Ins.Op()` —
passes nil, and the first result took the connection down with it. The symptom
was a hung process, not an error naming the batch.

`nil` is now part of the port's promise: the results are still drained in
order, because anything else desynchronises the connection, and the first
error is returned. Found by writing the bulk-upsert test, which hung for ten
minutes before anything printed.

### `storm import` renders indexes as declarations

Every index came back as a line in the "not carried over" list — its name,
and "re-declare with t.Index(...)". An imported schema is usually a real one,
and a real one's indexes are where its performance lives. They now come back
as the declarations that produce them, modifiers composed the way they read:

```go
t.Index(storm.Collate(&m.Slug, "C"), storm.NullsFirst(&m.Score)).Include(&m.Title, &m.PublishedAt).With("fillfactor", "70").Named("ix_documents_slug_c")
```

### A column named `And` no longer emits a package that does not compile

Adding `And` to the generated surface made a column of that name collide with
it. The collision was always possible — a column named `Query` or `Row` had
the same problem — and it surfaced as a compile error against a line of
generated code rather than the model that caused it. Generation now refuses a
column whose exported name is one the package already declares, naming the
table, the column and the identifier.

### Fixed: `make check` could authenticate against another project's database

Every recipe passed `STORM_DSN='$(DSN)'`, which overrode the `STORM_DSN` the
docs, the tests and CI all name. A developer who exported it watched thirty
auth failures across the wire-format, migration and round-trip suites and read
them as storm defects. The environment now wins.

### Only a declared statement runs — closing the escape hatch's injection vector

Every ordinary storm query is structurally immune to injection: a predicate is
a stream of compiler-generated ids, the values travel as bound arguments, and
no caller string is present in the SQL text to escape. `storm.SQL` was the
exception, and one detail made it sharper than it looked — `RegisterScanner`
keys by **row type**, so a scanner declared for one query answered for *any*
query returning that type:

```go
// Before: this ran, on the strength of a scanner it never declared.
q := storm.SQL[EarnerRow](fmt.Sprintf("SELECT ... WHERE name = '%s'", userInput))
```

`storm generate` now emits a `storm.RegisterStatement` for every statement it
PREPAREd, and a declaration whose text is not one of them **does not run** —
the refusal happens at the call, before the executor is reached, naming the
fix. The check is content-addressed: a statement one byte from the one that was
validated is a different statement and is refused with it.

The generated init lists the statements as source, not as digests, because what
a reviewer needs from it is to see which statements are allowed to run.

**`storm generate` also refuses two shapes the registry cannot vouch for:** a
`storm.SQL` call that is not a package-level var — never discovered, PREPAREd or
registered, so it could never have run — and a `RegisterStatement` whose text is
computed, which would whitelist whatever that expression produces. Both fail the
build naming the line, instead of the first request that reaches the branch.

**The placeholder count is now proven against the server.** `maxPlaceholder`
scans the text for the highest `$n`, so a `$1` inside a string literal or a
`$tag$` body counted when PostgreSQL reads it as text — and every call then got
"wants 2 arguments, got 1" for a statement that takes one. The generator
PREPAREs each declaration and the server reports the real number, so the two are
compared and a disagreement fails the build naming both:

```
storm.SQLExec takes 1 parameter(s), but its text scans as 2 — a $n inside a string literal or a $tag$ body reads as a placeholder
  DELETE FROM users WHERE name = $1 AND email <> $tag$ keep $2 $tag$
```

This closes M7's exit gate as written: *the placeholder count for every shape is
known at build time, so a violation is a generation error, not a runtime check.*

Migrating: nothing changes for a codebase whose raw queries are package-level
vars — regenerate and they are registered. A test that hand-registers a scanner
must now hand-register its statement too:

```go
const q = `SELECT ...`
var Q = storm.SQL[Row](q)
func init() { storm.RegisterStatement(q) }
```
### Declared UNIONs

Several tables merged into one stream, ordered and capped as a **merge** rather
than per source — which is the read a per-table query cannot give you at all:

```go
var Activity = storm.Union("Activity", func(u *storm.UnionSpec) {
    var o Order
    orders := u.From(&o)
    orders.Take(&o.PlacedAt, "At")
    orders.Take(&o.UpdatedBy, "Actor")
    orders.Const("Kind", "order")
    orders.Where(storm.Exprs{}.Ne(&o.Status, "cancelled"))

    var b Booking
    bookings := u.From(&b)
    bookings.Take(&b.CreatedAt, "At")
    bookings.Take(&b.Guest, "Actor")
    bookings.Const("Kind", "booking")

    u.OrderDesc("At")
})

recent, err := store.Activity(ctx, ex, 20)   // the 20 most recent THINGS
```

**A union has no driving table**, which is the whole difficulty and the reason
this is the first declared read that is not a method on a model. A join hangs
off the table that declares it; a feed of orders and bookings has no such
centre, and putting it on either would place the row type in a package with no
more claim to it than the other. So it is a package-level var, found by the
same discovery pass that finds `storm.SQL`, and passed to `Build` with the
models. Full reasoning in
[ADR-0008](docs/adr/0008-union-has-no-driving-table.md).

What it refuses, all at generate time and each because the alternative is a
wrong answer rather than an error:

- branches that project different names, or different counts, in the same
  position — values would land in the wrong fields and PostgreSQL would not
  object as long as the types lined up;
- an ordering that names something a branch did not project, or **no ordering
  at all** — a merged bag of rows with a `LIMIT` over it returns an arbitrary
  subset that differs between runs;
- types that will not unify, such as an enum beside a varchar. Types that
  PostgreSQL *does* widen — text beside varchar(300) — widen here too, and the
  row carries what the server will actually send;
- fewer than two branches.

Nullability ORs across branches: a column is nullable if **any** branch can
produce NULL there, or one branch's NULL decodes as another branch's zero.
`UNION ALL` is the default, inverting SQL's, because de-duplicating means
sorting the entire result before the first row comes back.

**Declared parameters** narrow it, because a union that cannot be narrowed is a
global feed and most feeds are somebody's:

```go
actor := u.Param("Actor")
orders.Where(storm.Exprs{}.Eq(&o.UpdatedBy, actor))
bookings.Where(storm.Exprs{}.Eq(&b.Guest, actor))

recent, err := store.Activity(ctx, ex, actorID, 20)
```

A parameter used in several branches is **one argument and one placeholder** —
`$1` in each of them. Making the caller pass it per branch invites passing two
different values for the same actor. Its Go type is inferred from the column it
is first compared with, so the generated signature cannot disagree with what it
filters, and a parameter compared with two different column types is refused
rather than widened: it is one argument, so it is one type. A parameter
declared and never used is refused too — it would sit in the signature
demanding a value that reaches no statement.

Branch filters that are not parameterised stay declared constants, so a
declaration can still narrow a feed in ways no call site can widen.

The union in `examples/orders` is planned by `storm explain` (16 statements
now), and `examples/blog` asserts the merge, the ordering, the declared branch
filter and the cap against a real server.

### Declared parameters for aggregations

A `FILTER` is part of the declaration, so its condition is fixed at generate
time — which makes *"the last thirty days"* unsayable, because that is relative
to when the query runs. It was the one thing standing between storm and the
churn-risk report, and the reason that query was raw SQL.

```go
rate  := a.Named("PaidRate")
since := rate.Param("Since")
recent := rate.Count("Recent").Filter(a.Gte(&o.PlacedAt, since))
rate.Having(a.Gt(recent, 0))

rows, err := order.New().
    Where(order.Region.Eq(r)).                       // predicates still compose
    AllPaidRate(ctx, ex, time.Now().AddDate(0, 0, -30))
```

Declared parameters are `$1..$k` in the statement's **fixed prefix**, where the
`FILTER` lives, and the call-site predicates are numbered from `k+1`. The type
is inferred from the column the parameter is first compared with, so the
generated signature cannot disagree with what it filters. The same rules as
union parameters, and the same `schema.Param` behind both.

#### Fixed: the splicer renumbered dollars it did not own

Found by the first parameterised `HAVING`. The suffix scan numbered **every**
`$` it walked past, so a declared `$1` in a `HAVING` became `$31` and the server
could not type the statement.

The rule is now that a sigil already carrying an ordinal is not the splicer's.
That also fixes a latent bug nobody had hit: a declaration-time text literal
containing a dollar — `'$5.00'` is a price, not a placeholder — was being
renumbered into nonsense. 650k fuzz executions over `FuzzSpliceTree` green.

### Aggregation: DISTINCT, arithmetic, and window frames

Four gaps that each ended in `storm.SQL`, and two silent wrong answers found
closing them.

**`count(DISTINCT x)`** — `b.CountDistinct(&o.Customer, "Buyers")`. Offered for
count and nothing else: `sum(DISTINCT price)` is legal SQL and almost always a
bug. It cannot take a window, because PostgreSQL rejects that, and storm refuses
it at declaration rather than emitting SQL the server will not plan.

**Arithmetic and computed outputs.** `Add`, `Sub`, `Mul`, `Div` over terms, and
`Compute` to make an expression over the group an output:

```go
orders := b.Count("Orders")
paid   := b.Count("Paid").Filter(a.Eq(&o.Status, "paid"))
b.Compute("PaidRate", a.Div(paid, a.NullIf(orders, a.Lit(0))))
```

`Div` resolves to **numeric**, never an integer. PostgreSQL's `/` on two
integers truncates, so that ratio would otherwise be 0 on every day that was not
entirely paid — a report that renders, with numbers in range, and is wrong.
It also rounds to a declared scale (`DivScale` sets it): PostgreSQL's numeric
division returns `0.25000000000000000000`, twenty-one significant digits, and a
`Decimal` holds eighteen.

**Window frames.** `Rows` and `Range` on a window, with `Preceding`,
`CurrentRow`, `Following` and the unbounded edges — and `SumOver`, `AvgOver`,
`MinOver`, `MaxOver` to aggregate **across the groups**, which is the form a
moving average actually needs:

```go
rev := b.Sum(&o.Total, "Revenue")
b.AvgOver(rev, "Revenue7d", a.Over().OrderByAsc(day).
    Rows(a.Preceding(6), a.CurrentRow()))     // avg(sum(total)) OVER (...)
```

A frame with its start after its end, or with no ORDER BY to count along, is
refused at declaration; both are decidable, and PostgreSQL's own message names
neither the declaration nor the window. `RANGE` with an offset is refused too —
it needs a single subtractable ORDER BY column, and `Rows` says the same thing
with a rule that always holds.

**Also exposed**, already in the compile allow-lists and previously unreachable:
`percent_rank`, `cume_dist`, `last_value`, `lower`, `upper`.

#### Two wrong answers found while building this

**`agg(col) OVER (...)` in a grouped query generated SQL PostgreSQL rejects.**
With `OVER` an aggregate is a *window function*, so its argument is read from
the grouped rows — `sum(total) OVER (...)` next to `GROUP BY status` names a
column that is no longer there. The validator treated every `ExprAgg` as if its
arguments were per-row inside the group, which is true only without a window.
Now refused, with the fix named: the form that means "across the groups" is
`sum(sum(total)) OVER (...)`, which `SumOver` builds.

**`avg()` over a numeric column could not decode at money-sized values.**
`avg` divides, and PostgreSQL's numeric division picks its own scale: the
average of a single `numeric(12,2)` of `122999998.77` comes back as
`122999998.770000000000` — twenty-one significant digits against a `Decimal`'s
eighteen, so it failed with `ErrDecimalRange`. An aggregation that worked on
test-sized data broke on real invoices. `avg` now carries a declared scale and
the back end rounds to it. `sum` is unchanged and still unbounded: its scale is
the input's, so it has no such problem.

Grouping BY an aggregate is also refused now — `GROUP BY` runs before
aggregation, and the error names `Compute` as the place that expression belongs.

### Chained existence probes: `AndHaving` / `AndNotHaving`

The upsell query — *bought Coffee, never bought Equipment* — is now one
statement:

```go
store.CustomerHavingOrders(customer.New(), order.Category.Eq(coffee)).
    AndNotHaving(order.Category.Eq(equipment)).
    All(ctx, ex)
```

The token layout already allowed this and nothing used it: `MakeExists(rel,
arity)` carries a relation id and `Lowering.Exists` takes one, but every
generated composer passed `0` because there had only ever been one probe per
statement. The id now selects the header — 0 positive, 1 negated — so both
polarities live in one stream.

Two positive probes are satisfied by **different** child rows, which is what
"ordered both of these" means; `examples/blog` asserts that rather than
describing it.

**One relation per chain, enforced by the type.** Probes against two different
relations would rebase both children past the same `runtime.ChildColBase`, and
the composite lowering routes on that range alone — it could not tell one child
package's fragments from the other's. `AndHaving` therefore exists only on the
composer for the relation you started with, so "has orders but no refunds" does
not compile rather than returning the wrong rows.

Each probe takes its own binder: `bindPreds` resets the arenas it fills, so two
probes sharing one would have the second silently overwrite the first.

The composer type is now per relation rather than per relation *and* polarity —
`AuthorArticlesProbeQuery`, returned by both `AuthorHavingArticles` and
`AuthorNotHavingArticles`. Call sites that did not name the type are unaffected.

### The anti-join: `<Parent>NotHaving<Child>`

The semi-join had no negative form, so "customers who bought Coffee but never
Equipment" — an upsell list, a dunning list, a re-engagement list — meant
writing raw SQL for the second half and losing the composable predicate on the
first half too.

```go
store.AuthorNotHavingArticles(author.New(), article.PublishedAt.IsNotNull())
```

One `NOT EXISTS` probe per row: no join fan-out, no `DISTINCT`, and the child
predicates are still typed by the child's own package. It came almost free —
the back end already had `NotExistsFrag`, and the composer is emitted from the
same spec as the positive form.

**Read it carefully, and the generated doc comment says so at the call site.**
`NotHaving` means *"has no child row matching these predicates"*, not *"has a
child row that does not match"*. The two differ for any parent holding both
kinds, and SQL spells them the same way round. With no predicates it is "has
none". `examples/blog` asserts exactly that distinction: Grace has an article,
it is simply not published, so she is absent from the semi-join and present in
the anti-join.

Still missing, and now written down in [docs/COMPLEX-QUERIES.md](docs/COMPLEX-QUERIES.md):
the two cannot be **chained**. A composer returns `All` and `Count`, not a query
the next composer can take, so "bought X and never bought Y" is two round trips
and an intersection in Go. Chaining needs two `EXISTS` headers in one token
stream, and the header lookup is per-statement rather than per-relation today.

### Many-to-many: self-referential, and joins with a payload

The two shapes the previous entry listed as unbuilt.

**Self-referential.** One slice to your own type:

```go
type Post struct { storm.Model; Related []Post }
// → post_related(post_id, related_id), both keys referencing posts
```

The two columns cannot both be named for the table, so the second is named for
the **field**. The edge is directed and stored once: inserting A→B does not make
B→A, because "related to" and "follows" are both spelled this way and only one
is symmetric.

Two self-referential slices to the same type — `Following`/`Followers` — are
**refused**. They are one relationship seen from both ends and storm cannot tell
that from two slices; two generated tables would mean following somebody does
not make you their follower. That is a wrong answer, not a missing feature.

**`t.Through`, with the payload.** When the join carries its own columns, write
it as a model and name it. storm generates nothing — your model *is* the join
table — and reads the columns rather than inventing them:

```go
for _, m := range rows[0].Members {
    m.Email        // the far row, EMBEDDED — reads as a join with no payload
    m.Via.Role     // the join row's own columns
    m.Via.JoinedAt
}
```

The far row is embedded so the common case reads unchanged; the payload is
`Via`, named rather than embedded because both rows have an `ID` and a caller
asking for one should not have to know which won.

Exactly one foreign key to each end is required. Two to the same table is a
direction only the adopter knows, and it is refused rather than guessed.

**`validateHasMany` moved after the user declarations.** A keyless has-many is
an error unless something claims it, and `t.Through` is one of the things that
can — running the check first reported "no field to carry the foreign key" for a
relation the model had already explained. The same ordering trap the `AnyRef`
acknowledgement hit.

### Many-to-many, generated

A slice on **both** sides. storm generates the join table; declaring it is a
chore, not a feature.

```go
type Post struct { storm.Model; Title string; Tags  []Tag  }
type Tag  struct { storm.Model; Name  string; Posts []Post }
// → post_tags(post_id, tag_id): composite primary key, both foreign keys
//   ON DELETE CASCADE, and a reverse index on (tag_id, post_id)
```

`docs/REFERENCE.md` §1.6 has documented this since before it existed. It did
not work — a slice on both sides failed `Build` with "no field of type Post to
carry the foreign key" — and the section gave working-looking code with no
"planned" marker. Found by answering a question about relation support by
running the documented example rather than by reading the doc.

**Three round trips**, whatever the counts: parents, link rows, far side by
primary key. One more than a direct has-many, which is what a join table costs,
and fixed rather than per parent. An empty parent set costs **one**.

Two queries rather than one join, deliberately: a join returns the far row once
per parent referencing it — the same tag repeated across every post carrying it
— which is the row multiplication a batch loader exists to avoid. The second
query is bounded by *distinct* children.

`storm lint` counts the hop as two and names the join table in the chain. A
budget computed from the wrong number is a check somebody trusts and should not.

`ChildTop` is **not** generated for a many-to-many. Greatest-n-per-group through
a join table needs a different query shape, and a method that cannot work is
better absent than failing at run time.

Not supported implicitly: a self-referential many-to-many, which would need both
join columns named `post_id`. storm refuses rather than emitting a table with a
duplicate column. `t.Through(...)` for a join with payload is also not built —
model the join yourself and traverse two hops. §1.6 now says both of these out
loud instead of implying otherwise.

`schema.Singular` joins `schema.GoName` as a rule with exactly one
implementation. The join table's column names and the loader's filter must
agree exactly, and a second copy in `codegen` is how they would drift — which
they briefly did, the plan referencing `mgpostmgtag` while the package was
`mgpostmgtags`.

### `storm.AnyRef` — discriminator polymorphism, with the cost made explicit

The Rails/GORM shape: a `(subject_type, subject_id)` pair naming a row in any
table at all. Unbounded variants, which is the one thing `OneOf` cannot offer
past about eight.

```go
type AuditLog struct {
    storm.Model
    Action  string
    Subject storm.AnyRef
}

func (a *AuditLog) Schema(t *storm.Table) {
    t.Col(&a.Subject).AcknowledgeNoFK("audit rows outlive their subjects by design")
}
```

Two columns, a composite `(type, id)` index, and **no foreign key** — no
database can constrain one. Nothing stops the id naming a row that does not
exist, or the type naming a table that does not either.

`Build` refuses an `AnyRef` until `AcknowledgeNoFK` is called, naming the field
and both alternatives (`OneOf[...]`, or a supertype table). The reason travels
into the schema, so it appears in `storm diff` — "we gave up referential
integrity" belongs where a reviewer reads it, not only where it was written.
That requirement is the entire reason `AnyRef` is a declared type rather than
two columns somebody adds by hand: two columns are ordinary and pass without
comment.

Zero-sized, like every `OneOfN`. The generated `Row` carries `SubjectType
string` and `SubjectID [16]byte`, both queryable, exactly as an arc's variants
appear as their own key columns.

Also fixes: `docs/PLAN.md` had four stale claims, found by re-running what it
asserts. The query-side dialect seam it said "does not exist" is
`compile/pgsql`, and R9's mitigation it said "was never implemented" is
`TestNoSQLTextInCodegen`, gated by `boundaries.sh` on every CI run. M2, M3 and
M6 were still marked incomplete while the same file records, further down, that
all three passed.

### Fixed: a wide table mis-routed its own predicates in a composed statement

`runtime.MaxCols` was 1024 — the full token column width — but a composed
statement (a semi- or anti-join) splits that space in half: the parent's
columns below `ChildColBase`, the wrapped child's above. A table with 600
filterable columns therefore passed generation and then addressed the same ids
as its child, so the parent's predicate was assembled from the **child**
package's fragment table. Wrong rows, no error, no symptom.

Any table can be a composer's parent or child — every foreign key generates one
— so the ceiling is the half. `MaxCols` is now `ChildColBase`, and the
generation error explains what would otherwise have happened.

### `date_trunc` units are checked at build time

The unit is a string, so `date_trunc("dya", …)` is not a compile error, and the
statement is fixed at generate time — which made generation the last place to
catch it and PostgreSQL the first, on a query no test happened to call. Now an
allow-list, listed in the error.

### The reference docs describe the API that exists, and are compiled

`docs/API.md`, `docs/EXAMPLE.md` and `docs/REFERENCE.md` were all marked
*"proposed — illustrative, not implemented"* and all three documented an API
that is not there. REFERENCE.md was the worst of them: `t.ForeignKey`,
`t.Inverse`, `t.Plan`, `t.Set`, `user.Get(ctx, db, id)`, `Between`,
`HasPrefix`, jsonb `Path`, a declaration-time `.Latest()`/`.Top()` on a
relation, `Descend`/`Ascend`, `Iter` — none of which exist. It is easier to
trust a short document than a long one with a warning on top, so it is now 309
lines of modelling reference plus an explicit list of what is **not** built.

Two test files keep them honest, because prose cannot be tested and these
drifted for a year:

- `examples/blog/apidoc_test.go` compiles every call shape API.md and
  EXAMPLE.md show, against the generated store.
- `docs_test.go` puts every declaration REFERENCE.md shows through
  `storm.Build` — the same front end `storm generate` runs.

A method that does not exist now fails the build, and a rename that lands in
generated code without landing in a document fails it too.

#### Fixed: an unexported mixin panicked instead of failing

Writing this found it. `callMixinSchemas` called `Interface()` on an embedded
field it could not read, while `walk` immediately below skipped unexported
fields correctly — so embedding an unexported mixin crashed inside `reflect`
rather than reporting anything.

Silently skipping would have been worse than the panic: the mixin's `Schema`
never runs, so the table comes out missing whatever it declared — a default, a
version column — and nothing says so. It is now an error naming the mixin and
the fix.

### docs/API.md is now as-built, and compiled

The document an evaluator reads first described an API that does not exist:
`user.Query()` (it is `New()`), `OrderBy` (it is `Order`), `storm.Pred`,
`storm.OnConflict`, `storm.Unit`, `storm.OrdCol`/`TextCol`/`JSONCol`/`ArrayCol`
as package types, `user.Get(ctx, db, id)` one-liners, and a
`GroupBy(...).Select(storm.Into[T](...))` chain that the compilation thesis
rules out on purpose. Ten of its `storm.X` references had no such symbol.

It carried an "as-built note" listing part of the drift, which is the shape of a
document nobody can trust — the reader has to know which half is real.

Rewritten against the generated API, and **`examples/blog/apidoc_test.go` now
compiles every call shape it shows**. A method that does not exist fails the
build; a rename that lands in generated code without landing in the document
fails it too. Prose cannot be tested, so the shapes are.

New section on declared reports — projections, aggregations and joins together —
covering `CountDistinct`, `Compute`, `Div`, frames and the `*Over` family.

`docs/REFERENCE.md` and `docs/EXAMPLE.md` are still marked as design sketches
and still describe call shapes that do not exist. They are the next two.

### COMPLEX-QUERIES.md says where the line is, and a frame rule was too strict

The eight-scenario page was the last doc showing a call-site
`GroupBy(...).Select(...)` chain. Rewritten around the question it exists to
answer — *which of these is a declaration, and which sends you back to SQL* —
with the answer marked per scenario: five declarable, three not, and a table of
what is missing and why. A page where every example happens to work says less
than one that admits `UNION`, `NOT EXISTS`, `generate_series` and
run-time-relative `FILTER` boundaries are not there.

Writing scenario 1 found a **false refusal**: the frame rule required an
`ORDER BY` for every window frame, but `ROWS BETWEEN UNBOUNDED PRECEDING AND
UNBOUNDED FOLLOWING` is the whole partition however the rows are ordered — as
deterministic without an ordering as with one. It is also how you put a
partition total beside a per-row value, which is the most common reason to want
a frame at all, so the rule sent the share-of-group query back to raw SQL. Now
allowed; every other frame still requires the ordering.

#### Fixed: REFERENCE.md said recursive queries were not built

They are. A self-referential foreign key generates `Descend` and `Ascend`, each
a single `WITH RECURSIVE` with a required depth bound and a path array that
refuses a row already on it. The claim came from a grep that only matched
methods, while these are package-level functions — a reminder that a *negative*
claim about an API cannot be checked by a compile test the way a positive one
can.

## v0.4.1 — 2026-09-03

### Fixed: large decimals were written to the database as zero

Present in every version that has had `numeric` support. Silent, and a wrong
answer rather than an error:

```go
d, _ := storm.ParseDecimal("123456789.987654321")
// stored as 0.000000000
```

PostgreSQL's binary numeric format groups digits in base 10000, so a scale that
is not a multiple of four has to be padded up to a group boundary. The encoder
did that by multiplying the unscaled `int64` by up to 1,000. Past roughly
9.2e15 that overflows: the value went negative, the digit loop never ran, and
the **zero** encoding went out — on inserts, on updates, and in predicates.

Not always zero, which is worse. `9999999999999999.9` was stored as
`776627963145224.0` — the wrapped value, a plausible-looking number.

Where it bites, by scale (values above these were wrong):

| scale | breaks above |
|---|---|
| 1 | 922,337,203,685,477.5 |
| 2 | 922,337,203,685,477.62 |
| 5, 9 | 92,233,720,368.54 / 9,223,372.03 |
| 0, 4, 8, 12 | never — no padding needed |

Scale 9 is the dangerous one: a rate or a token amount in a `numeric(30,9)`
column is wrong above about 9.2 million.

The padding is no longer applied to the value at all. The shift moves digits
across group boundaries as the groups are built, multiplying at most 9,999
rather than the whole number.

**The decoder had the mirror of it.** It accumulated every digit group at full
group precision *before* trimming to the declared scale, so a value that fits a
`Decimal` exactly was rejected as out of range — including the encoder's own
output, and pgx's, which is byte-identical for that case. Trimming now happens
before and during accumulation.

`TestDecimal_WireRoundTrip` already existed. Every value in it was small enough
to miss the overflow.

Found by re-measuring a line in `docs/PLAN.md` that claimed `numeric[]` "still
goes through pgx's generic codec". It does not, and cannot — pgx has no encode
plan for `[]runtime.Decimal`. Checking the claim meant exercising the encoder
with values nothing else had.

## v0.4.0 — 2026-09-02

> **If you are on v0.3.0 and any query carries two list predicates, it is
> returning the wrong rows right now.** No error, no warning. See the first
> entry below. Upgrading is the fix; there is no workaround short of splitting
> the query.
>
> **This release is breaking.** The declaration vocabulary moved off the root
> package onto the builder (`storm.Eq(...)` → `a.Eq(...)`), and declared
> aggregate outputs return handles instead of being named by string. Models
> written against v0.1–v0.3 need those two edits. `storm.Expr` still compiles —
> it is a deprecated alias for `storm.RawSQL`. `docs/STABILITY.md` binds from
> v1.0.0, which is why these changes are being made now rather than after.

### Fixed: two list predicates in one query returned the wrong rows

Present in every version through v0.3.0, silent, and a wrong answer rather than
an error:

```go
product.New().Where(product.Sku.In("a", "b"), product.Name.In("x", "y"))
```

`Query` held ONE field per list slot, so the second `In` overwrote the first,
and the bind loop then appended that one list for both placeholders. The query
ran. It returned the wrong rows. Nothing reported anything.

List values are an arena now — bounded, cursor-indexed in token order, exactly
like every scalar value type, which is what makes more than one of them
representable at all. Past the bound the query errors rather than binding
whatever was there.

Found by writing a test for a NEW feature (an array predicate beside a scalar
one) and getting zero rows, then checking whether the same shape was already
broken on `main`. It was.

### Predicates for types that were storable but not filterable

**`In` and `NotIn` on integer columns.** `opApplies` said integers supported
`In`; `predArraySlot` had no integer slot, so the method was silently skipped.
`WHERE code IN (1,2,3)` could not be written on any integer column, and nothing
said so. Each width gets its own slot — binding an `int16` list as `int64`
hands PostgreSQL an `int8[]` to compare against an `int2` column, a cast the
planner must undo before it can use an index.

**`Contains`, `ContainedBy` and `Overlaps` on array columns** (`text[]`,
`uuid[]`, `int8[]`, `numeric[]`) — `@>`, `<@`, `&&`. An array used to
round-trip and support only `IS NULL`: storable, not filterable, which is worse
than an unsupported type because the column looks supported. Equality is still
refused; `tags = '{a,b}'` is order- and duplicate-sensitive.

**`NotIn`** everywhere `In` applies, as `<> ALL($1)` rather than
`NOT (= ANY)` — one placeholder for the whole list, which is the property `In`
exists for.

**`ILike`**, so nobody writes `lower(col) LIKE lower($1)`, which is the same
query with the index thrown away.

**`Contains`, `ContainedBy`, `HasAnyKey` and `HasAllKeys` on jsonb columns** —
`@>`, `<@`, `?|`, `?&`. A jsonb column used to support only `IS [NOT] NULL`, so
every question about the document went through raw SQL on a column the model
already describes.

Equality stays refused, and jsonb is the clearest case for it: jsonb normalises
key order and drops duplicate keys, so two documents a caller thinks differ can
be equal, and two they think match can differ by whitespace they never wrote.

Plain `?` is absent deliberately. Its argument is a single text value, which
would need the string arena the column already spends on the `@>` argument;
`?|` with one key asks the same question through a storage the column is not
otherwise using. A jsonb column therefore carries an arena for the document
operators and a list slot for the key operators, and the leaf already
dispatches list operators before the arena switch, so nothing new was needed to
keep them apart.

`examples/orders` gained a `Tags []string` column and an `Attrs ProductAttrs`
jsonb column, both GIN-indexed, to exercise all of this against a real server.

### API review before v1.0

`STABILITY.md` binds from v1.0.0, so the surface v0.3.0 added — 154 exported
symbols — gets one pass while it is still free to change. The method was to ask
what actually calls each of them.

**Ten had no call site anywhere.** `Abs`, `Coalesce`, `NullIf`, `Lt`, `Lte`,
`And`, `Or`, `IsNull`, `IsNotNull`, `Col` — not in the example, not in a test,
not internally. Their type resolution had never run. Running it found that
`nullif(amount, 0)` — the division-by-zero guard `NullIf`'s own doc gives as its
reason to exist — was refused, because the literal is `int8` and the column is
`numeric` and the two had to match exactly. PostgreSQL casts it. `coalesce` and
`nullif` now unify within a family and widen to the more capacious type.

**The declaration vocabulary moved onto the builder.** `storm.Eq`, `storm.And`,
`storm.Col` and nineteen more sat at the top level beside the generated query
API, meaning something different: `order.Status.Eq(x)` filters rows at run time,
`storm.Eq(&o.Status, x)` described a filter at declaration time. Two `Eq`s in
scope with different semantics is a question every reader has to answer once.
They are now methods — `a.Eq(...)`, `a.DateTrunc(...)`, `j.OnCols(...)` — so a
declaration constructor cannot be reached from a query, because the builder is
not in scope there. The root package exports **none** of the 22.

**Declared outputs return handles.** `Having(a.Gt(a.Out("Orders"), 0))` named an
output by string, checked at build time. A declaration now returns an `Out` the
compiler checks, and it cannot name an output that does not exist yet because
you do not have one until it has:

```go
b := a.Named("ByStatus")
orders := b.Count("Orders")
b.Having(a.Gt(orders, 0))
```

`Filter` and `OverWindow` moved onto that handle too, so they attach to the
output they name rather than to "the last one declared" — moving a line can no
longer silently move a filter with it. One error case disappeared entirely: a
`Filter` with no aggregate to filter is now unrepresentable.

**`storm.Expr` is `storm.RawSQL`.** It is a raw SQL string, and someone reaching
for "an expression" was landing on the escape hatch rather than on the checked
vocabulary. `Expr` remains as a deprecated alias, so models written against
v0.1–v0.3 keep compiling.

**`Star()` is unexported.** `Count(name)` already means `count(*)`, `CountOf`
takes the column, and every other position refused a star — there was no
argument slot for it, and its doc described one that does not exist.

## v0.3.0 — 2026-09-01

### Benchmarks need re-running before the tag

`bench/RESULTS.md` was measured on Go 1.26.6 and the module now builds on 1.27.
A spot check found the **allocation counts unchanged** — which are the claims
that file says are the honest ones — but `DecodeRow_Offline`, which needs no
database and touches nothing v0.3.0 changed, moved from 31 ns / 48 B / 3 allocs
to ~48 ns / 128 B / 1 alloc. A toolchain difference in `internal/spike`, not a
regression, and exactly what a re-run is for.

The wall-clock table was deliberately NOT rewritten: the spot check ran against
a different container and every figure including the floor was ~1.7× higher, so
a mixed-environment table would be worse than a stale one. `make results` on
the recorded environment closes this.

### CI now runs everything

Three gates existed only when somebody ran them by hand, which means they were
documentation rather than gates:

- **The orders example** is a separate module, so `go test ./...` cannot reach
  it. Its 34 tests are the only end-to-end proof of aggregations, joins, CTEs,
  full-text search, ranges and the typed constraint errors — against a real
  server. Left out of CI they would have rotted within a release.
- **`scripts/check/mysql.sh`**, with a MySQL 8 service. It now works both from
  a local container and from CI, and it applies the SQL rather than diffing it,
  because a golden test cannot tell you a statement is valid.
- **Coverage floors** were failing. `runtime`, `runtime/pgxdrv` and `codegen`
  had all fallen below theirs — this release added a lot of code and not enough
  tests with it. Fixed by writing the missing tests, not by moving the floors:
  range encode/decode round trips including every bound form, `Overlaps` across
  thirteen boundary cases and asserted symmetric, the tstzrange parameter codec
  against a live server, `Retryable`, and the join and aggregate emitters'
  refusals.

### The bootstrap main is gone

Adopting storm no longer means writing a file storm told you to write. Install
the binary and run it:

```console
go install github.com/gsoultan/storm/cmd/storm@latest
go get github.com/gsoultan/storm/tool     # once per module
storm generate internal/store
```

No `cmd/storm/main.go`, no `model.All()` registry. storm parses your module to
find the models, writes the bootstrap itself, runs it, and removes it.

**Nothing semantic moved.** Field pointers still resolve by offset at runtime,
in your process, exactly as before — the parser answers one static question
(which types are models, and where) and nothing else. Discovery is syntactic on
purpose: type-checking your module would mean failing whenever it does not
compile, including the first run, before a store exists to compile against.

**What counts as a model:** a type that embeds `storm.Model`, or declares a
`Schema`, `Plans` or `Projections` method, or carries `//storm:model`.
`//storm:ignore` opts out. **A type embedded in another struct is a mixin, not
a table** — `Auditable` and `SoftDelete` in storm's own fixtures are exported
and have `Schema` methods, and being embedded is the only thing that
distinguishes them from a model.

`storm models` prints what was found, which rule matched, and what was skipped
and why.

**The commands nobody outside this repository was reaching.** The M6 adopter
hand-rolled a `main` and therefore never got `verify -pending`, `lint` or
`explain` — the tool was reachable in principle and unreached in practice.
Discovery makes every command work by default. See
[ADR-0006](docs/adr/0006-discovery-replaces-the-bootstrap.md).

### MySQL: the second back end, and a portability report

`compile/myddl` renders a schema as MySQL 8 DDL, and `storm portable mysql`
answers the question that actually matters before anyone commits to supporting
an engine:

```
storm: this model does not port to MySQL:
  bookings.during is tstzrange: MySQL has no range types, and therefore no
    exclusion constraints — store two DATETIME(6) columns and enforce
    non-overlap in the application, knowing it can race
  bookings: EXCLUDE constraints have no MySQL equivalent — the overlap they
    prevent becomes a race the application cannot win
  products.search is tsvector: MySQL has no tsvector; its full-text search is a
    FULLTEXT INDEX over the source columns, not a materialised column
```

**Every problem at once**, named by column, with what to do instead. That is
what `docs/DIALECTS.md` promised — *"portability constraints become declare-time
errors instead of discoveries on a customer install"* — and it is the half of
multi-dialect that pays for itself immediately, because the answer for most
existing models is "it does not, here is why".

The type mapping is a set of decisions, not defaults, and each is tested:
`DATETIME(6)` rather than `TIMESTAMP` (MySQL's is 1970–2038 and converts
through the session time zone); `BINARY(16)` rather than `CHAR(36)` for a uuid;
`TINYINT(1)` spelled out rather than `BOOLEAN`. An **unbounded numeric is
refused** — MySQL's unspecified `DECIMAL` means `DECIMAL(10,0)`, which
truncates every fraction, and an accounting column that quietly loses its cents
is the worst portability failure there is.

Verified against a real MySQL 8: the DDL for a portable model applies, and
`SHOW CREATE TABLE` confirms the types, the index and the foreign key with its
`ON DELETE CASCADE`. `scripts/check/mysql.sh` is that check, applied through
the container's own client so storm gains no MySQL driver dependency.

Writing it caught a bug a golden test could not: an empty default translation
still emitted the keyword, so every uuid column shipped `DEFAULT  NOT NULL`.
Unit tests accepted it; MySQL rejected it on the first line. That is why the
gate applies the SQL rather than diffing it.

**What this is not, and why it is further away than it looks.** This is the DDL
half: storm cannot generate a *store* for MySQL, only tell you whether it could
and emit the schema.

A driver adapter is **not** the missing piece.
[ADR-0007](docs/adr/0007-mysql-runtime-needs-a-second-decoder-family.md) records
the finding: the `Executor` port hands back raw wire bytes and every generated
scanner decodes PostgreSQL **big-endian binary**, while every Go MySQL driver
delivers values already decoded through `database/sql/driver.Value` — and
MySQL's own protocol is little-endian anyway, so even raw bytes would not fit.
`binary.BigEndian.Uint64` on a MySQL BIGINT reads a byte-reversed number
silently, for every row.

Widening the port to `driver.Value` would make the adapter a weekend's work and
cost one boxing allocation per column per row **on every dialect including
PostgreSQL** — which `AGENTS.md` vetoes by name and `bench/RESULTS.md` measures.
So MySQL at run time is a second decoder family plus a dialect-parameterised
codegen: a milestone of its own, now scoped rather than assumed.

**`runtime/mydec` is that decoder family, and it is built.** Little-endian
integers and floats, MySQL's component-wise DATETIME/DATE/TIME (which carry a
leading length, so every shorter form is legal and a fixed-width read would run
past the value), and its text-encoded DECIMAL. Zero-allocation, stdlib-only,
and the test suite asserts it *disagrees* with the PostgreSQL family on the same
bytes — `runtime.Int8` reads a MySQL 1 as 72057594037927936 — so pointing
codegen at the wrong family cannot pass tests. `codegen.Dialect` names the two.

**The decode site is parameterised too.** `codegen.Options.Dialect` selects the
family, and every decoder reference routes through `decoders.q`, which renames
before it qualifies. Fallibility became a dialect question in the process:
MySQL's DATETIME reads a leading length and can be handed one that does not
match, where PostgreSQL's fixed-width read cannot, so `fallibleIn` asks the
family rather than the type. A column the dialect cannot decode is refused at
generation, matching `compile/myddl`'s DDL refusal so the two halves cannot
disagree.

**PostgreSQL output is byte-identical across the change** — every generated
file hashed before and after. That check also caught a real bug: the context
file built its emitter without a family, so it emitted a bare `.Int8`, and an
earlier verification had passed only because the failing regeneration was
silenced and the check compared stale files.

Still missing: the wire client. Everything else is done — the decoders are
unit-tested against hand-built MySQL wire values — but nothing can execute a
MySQL query through storm until a client exposes binary result rows. That is
now the only remaining piece.

### Range types, and the scheduling case

`storm.TstzRange` is a PostgreSQL `tstzrange`: an interval with explicit
bounds, so "do these two bookings overlap" is a question the **database**
answers with a GiST index rather than four comparisons in Go that get the
boundary cases wrong.

```go
type Booking struct {
    storm.Model
    Room   int32
    Guest  string
    During storm.TstzRange
}

func (b *Booking) Schema(t *storm.Table) {
    t.Exclude(
        storm.With(&b.Room, storm.OpEq),
        storm.With(&b.During, storm.OpOverlaps),
    )
}
```

That emits `EXCLUDE USING gist ("room" WITH =, "during" WITH &&)` — and the
`btree_gist` extension it needs, guarded against a concurrent `CREATE`. Two
overlapping bookings for one room cannot both commit, and the loser gets
`runtime.ErrExclusionViolation`, which the example maps to a 409.

Predicates: `Overlaps` (`&&`), `ContainsRange` (`@>`), `ContainedBy` (`<@`).
`<` and `>` are deliberately absent — PostgreSQL defines an ordering for
sorting, and almost everyone who reaches for it means `Overlaps`.

**Half-open by default.** `storm.NewTstzRange(lower, upper)` builds
`[lower, upper)`, which is what scheduling wants: `[09:00, 11:00)` and
`[11:00, 12:00)` abut and do **not** collide. Asserted in both directions —
that the database accepts the abutting booking, and that the Go `Overlaps`
agrees with `&&` row for row, so a check on either side cannot disagree with
the other.

The range is encoded and decoded in **binary**, with its own arena and its own
pgx codec for the same reason `Decimal` has one: an untyped parameter takes its
type from context, and `WHERE during && $1` resolves that context before the
value exists — so the parameter has to *be* a tstzrange.

`runtime.Since(t)` and `runtime.Until(t)` build the unbounded forms.

### Full-text search, and the optional-filter idiom

**`storm.TSVector`** is a search column: declare one and PostgreSQL gets a
`tsvector`, the generated API gets `Matches` and `WebSearch` on it.

```go
type Product struct {
    storm.Model
    SKU, Name string
    Search    storm.TSVector
}

func (p *Product) Schema(t *storm.Table) {
    t.Col(&p.Search).
        Generated(storm.Expr(`to_tsvector('english', coalesce(name,'') || ' ' || coalesce(sku,''))`)).
        Index()
}

hits, err := product.New().Where(product.Search.WebSearch(q)).All(ctx, ex, nil)
```

**Filterable but not readable.** A tsvector is index support, not data — nobody
wants one in a Go struct, and decoding one on every read would be pure cost. It
is absent from `Row`, from writes and from keyset cursors, and present as a
column handle. Nothing else in storm has that shape, which is the point: a
column you can only ask questions of.

`Matches` lowers to `plainto_tsquery` — terms ANDed, syntax ignored, the safe
default for something a user typed. `WebSearch` lowers to
`websearch_to_tsquery`, which understands quoted phrases, `or` and a leading
`-`, because that is what a search box is expected to do. Both take the
server's `default_text_search_config`, so the language is a database setting
rather than a constant compiled into every query.

The term is **bound, never interpolated**: `widget'); DROP TABLE products; --`
is a search for those words, asserted by a test that then checks the table is
still there. And two searches differing only in the term share one compiled
statement, because a term is a value and values are not part of a shape.

`Eq` is deliberately absent — comparing two tsvectors for equality asks whether
two documents have identical lexeme vectors, which nobody means.

**`WhenSet`** is the optional-filter idiom:

```go
q = product.WhenSet(q, f.MinPrice, product.Price.Gte)
q = product.WhenSet(q, f.Sku, product.Sku.Eq)
```

`WhereIf` could not do this. It takes an already-built `Pred`, so the caller has
to evaluate `product.Price.Gte(*f.MinPrice)` *before* the condition is tested —
which panics on exactly the nil the condition was checking for. `WhenSet` takes
the constructor, so nothing is dereferenced unless it is there.

### Typed constraint errors

A duplicate email used to come back as an opaque driver error. Telling it from
a genuine failure meant type-asserting `*pgconn.PgError` and comparing the
string `"23505"` — in a handler, which is driver knowledge leaking straight
through the port that exists to stop it. So the difference between a 409 and a
500 was work every adopter did again, or did not do.

```go
if errors.Is(err, runtime.ErrUniqueViolation) { … 409 … }
if runtime.Retryable(err)                     { … retry … }
```

Classified at the driver boundary, which is the only place a SQLSTATE is read:

| | |
|---|---|
| `ErrUniqueViolation` | 23505 |
| `ErrForeignKeyViolation` | 23503 |
| `ErrCheckViolation` | 23514 |
| `ErrNotNullViolation` | 23502 |
| `ErrExclusionViolation` | 23P01 — the booking-conflict case |
| `ErrSerializationFailure` · `ErrDeadlock` | 40001 · 40P01, both `Retryable` |

`ConstraintError` also carries the constraint, table and column names, so a
handler can say *which* one — and carries **no bound value**. PostgreSQL's own
diagnostic does (`Key (email)=(ada@example.com) already exists`); that message
belongs to the server, so it is preserved by `Unwrap` and deliberately not
folded into storm's text. Logging a storm error cannot leak what logging the
driver's would (P2.3).

**Anything unrecognised is returned unchanged.** A wrapper that renamed every
error would hide the ones storm has no opinion about, which are the ones worth
reading verbatim — asserted by a test that a missing table stays a missing
table.

Every exit path is classified, including `rows.Err()`: pgx *defers* a
statement's error to the drain, so a constraint violation on a `RETURNING`
insert arrives there and not from `Query`. Classifying only the immediate
return would have missed the write path — which is the path constraints are on.

`examples/orders` maps them: a duplicate is a 409 naming the constraint, a
serialization failure is a 409 marked `retryable: true`.

### Joins across tables, and CTEs

The last two items of [docs/COMPLEX-QUERIES.md](docs/COMPLEX-QUERIES.md).

```go
func (o *Order) Joins(j *storm.Joins) {
    var c Customer

    j.Named("WithCustomer").
        Inner(&c, &o.Customer).            // the FK relation says how to join
        Take(&o.ID, "OrderID").
        Take(&c.Email, "CustomerEmail").
        Where(storm.Ne(&o.Status, "cancelled")).   // a caller cannot widen this
        OrderDesc(&o.PlacedAt)

    // A CTE: each customer's lifetime spend, computed ONCE and joined against,
    // instead of a correlated subquery per row.
    j.Named("VsLifetime").
        With("spend", &Order{}, "ByCustomer").
        Inner(&c, &o.Customer).
        LeftWith("spend", storm.OnCols("spend", "customer_id", &c.ID)).
        Take(&o.Total, "Total").
        TakeFrom("spend", "Lifetime", "Lifetime")
}
```

**Declared with field pointers into local variables.** `&c.Email` is a checked
reference, so renaming `Customer.Email` is a compile error in the join too.
Every registered instance occupies its own address range, which is what lets a
pointer say which table it belongs to without a single string.

**A join projects; it does not load entities.** The output is a flat row of
scalars, so it lives in the declaring table's package and reuses the entire
existing read path — the same token stream, tree cache, binder and
zero-allocation warm build. When you want the entities, that is still a Plan.
Measured: **9 allocations per call against 18 for a plain full-row read**.

**LEFT is in the type.** Anything taken through a `Left`/`LeftWith` is
`runtime.Null[T]` whatever its own constraint says — including a `count`, which
is never NULL in a `GROUP BY` but is NULL when a LEFT join finds no row. Typing
it otherwise would decode a missing match as a zero.

**A declared `Where` cannot be widened.** It is ANDed with the call site's
predicates by `runtime.SpliceTreeWhere`, with the caller's side parenthesised so
a disjunction cannot escape it. Asking for `status = 'cancelled'` against a join
that declared `status <> 'cancelled'` returns nothing, which is the point of
declaring it there.

`Order()` on a join is refused by name: a bare column in a multi-table result is
ambiguous, so the ordering is declared.

### Fixed: two spellings of one name rule

`customer_id` became `CustomerID` in generated structs and `CustomerId` in the
declaration side, because `exportName` and `exportIdent` were separate
implementations of the same rule. A grouped read on a foreign key emitted a
scanner that assigned to a field that did not exist. There is now one
`schema.GoName`, which both call — found by the first aggregation to group by a
foreign key, and exactly the drift the comment on the duplicate had warned about.

### Expressions, FILTER, HAVING, grouping sets and window functions

Five more of [docs/COMPLEX-QUERIES.md](docs/COMPLEX-QUERIES.md), on one new
foundation: a typed **expression IR** (`schema.Expr`) that resolves its own
result type and nullability at declaration time, plus a separate **declared
predicate** tree (`schema.Cond`) for the conditions that never vary.

```go
func (o *Order) Aggregates(a *storm.Aggregates) {
    a.Named("Daily").
        ByExpr("Day", storm.DateTrunc("day", &o.PlacedAt)).   // group by an expression
        Count("Orders").
        Count("Big").Filter(storm.Gte(&o.Total, storm.Lit(d))). // FILTER (WHERE …)
        Sum(&o.Total, "Revenue").
        RowNumber("Rank", storm.Over().OrderByDesc(storm.Out("Revenue"))).
        Lag(storm.Out("Revenue"), "Prev", storm.Over().OrderByAsc(storm.Out("Day"))).
        Having(storm.Gt(storm.Out("Orders"), 0))

    a.Named("Facets").
        By(&o.Status).ByExpr("Day", storm.DateTrunc("day", &o.PlacedAt)).
        Sets([]string{"Status"}, []string{"Day"}, nil).   // one pass, every facet
        Count("Orders").
        GroupingOf("StatusIsSubtotal", &o.Status)
}
```

- **Grouping by an expression** — `date_trunc('day', …)`, `coalesce`, `nullif`,
  `abs`, over an allow-list rather than a string, because the generated field's
  type is whatever the expression resolves to.
- **FILTER** — `count(*) FILTER (WHERE …)`, which is both clearer and faster
  than `count(CASE WHEN …)`.
- **HAVING** — filters the groups, after aggregation, as against a call-site
  `Where` which filters the rows going into them. `storm.Out("Orders")`
  references a declared output and expands to its expression, because
  PostgreSQL resolves SELECT aliases *after* grouping and cannot see them in a
  HAVING.
- **GROUPING SETS, ROLLUP and CUBE** — every facet in one pass instead of one
  query per facet. Every grouping column becomes `runtime.Null[T]` in the row
  type, because a subtotal row carries NULL for what it aggregated over, and
  `GroupingOf` tells that NULL from one that was in the data. Subtotals sort
  above their detail (`NULLS FIRST`).
- **Window functions** — `row_number`, `rank`, `dense_rank`, `lag`, `lead`,
  `first_value`, and any aggregate `OverWindow(...)`. `lag`/`lead`/`first_value`
  produce nullable fields because they are NULL at the partition edge however
  non-null the column is.

**The rule that makes it safe.** In a grouped query every column must be a
grouping expression or inside an aggregate; PostgreSQL raises otherwise at
*execution*, from a report that may only run at month end. storm now refuses at
declaration:

```
orders: aggregate "Daily" reads column placed_at in "Rank", but groups by
something else — a column in a grouped query must be one of the grouping
expressions or inside an aggregate
       group by it, wrap it in an aggregate, or reference a declared output
       with storm.Out(...)
```

That check caught a real mistake in the example while it was being written. It
also has to be *exactly* right in both directions: an aggregate's arguments and
its FILTER may read any column (asserted against a live server), while its OVER
clause may not; and an expression that appears in the GROUP BY is usable whole
even though its arguments alone are not. Both directions are tested.

Also refused at declaration time: a rank over an unordered window (it ranks by
nothing and returns a different answer each run), `storm.Star()` anywhere but
`Count`, `GROUPING` without grouping sets, and a `Filter` with no aggregate.

**Still zero-allocation**: a warm aggregation builds and binds in **~62 ns, 0
allocs**, unchanged by the richer surface.

**The escape hatch shrank.** `examples/orders` no longer needs `storm.SQL[T]`
for its daily revenue report — the declared `Daily` aggregation replaced it,
and gained a rank and a previous-day comparison it did not have.

### Not yet: joins projecting across tables, and CTEs

The two remaining items from that document are a different problem — multi-table
scope, alias management, and row types that live in the context package rather
than a table package — and they are a milestone of their own rather than a
smaller version of this one. They remain `storm.SQL[T]`, validated against the
model at generate time.

### Declared aggregations — GROUP BY, without dropping to SQL

Reporting reads no longer have to be `storm.SQL[T]`. A model declares them the
way it declares plans and projections:

```go
func (o *Order) Aggregates(a *storm.Aggregates) {
    a.Named("ByStatus").
        By(&o.Status).
        Count("Orders").
        Sum(&o.Total, "Revenue").
        Avg(&o.Total, "AvgOrder").
        Max(&o.PlacedAt, "LastOrderAt")
}
```

```go
rows, err := order.New().
    Where(order.PlacedAt.Gte(since)).   // predicates still compose
    AllByStatus(ctx, ex)                // []order.ByStatusRow
```

**Declared, not composed at the call site**, for the reason the library exists:
a `GroupBy(...).Select(...)` chain assembled at run time has an unbounded set
of result shapes, and a shape storm has not seen can have neither a generated
scanner nor a compiled statement. Naming it keeps the whole thing inside the
compilation thesis. The predicates stay dynamic because those *are* bounded.

**The generated row types are the point.** PostgreSQL's aggregate result type
is usually not the input type, and every aggregate but `count` returns NULL
over zero rows:

```go
type ByStatusRow struct {
    Status      string                          // the grouping column
    Orders      int64                           // count → int8, never NULL
    Revenue     runtime.Null[runtime.Decimal]   // sum(numeric) → numeric, NULL over no rows
    AvgOrder    runtime.Null[runtime.Decimal]   // avg(numeric) → numeric, not a float
    LastOrderAt runtime.Null[time.Time]
}
```

Had `Revenue` been a plain `Decimal`, NULL would have decoded as zero and "no
orders" would be indistinguishable from "orders totalling nothing" — a wrong
answer with no error. The mapping (`sum(int4)→int8`, `sum(int8)→numeric`,
`avg(int)→numeric`, `avg(float4)→float8`) is asserted against a live server by
`TestAggregateResultMatchesPostgres`, not taken from the documentation.

**Refused at build time, not at month end.** PostgreSQL has no `sum(text)`, no
`max(uuid)` and no `min(bool)`; the allow-list comes from `pg_aggregate` on a
running server, so a new type defaults to refused rather than to
`function max(uuid) does not exist` raised from a report that runs once a month.

**Performance is the same budget as every other read**: a warm aggregation
builds and binds in **58 ns with zero allocations**
(`BenchmarkAggregate_BuildAndBind_Warm`), asserted by
`TestAggregateWarmPathAllocatesNothing`.

`Order()` on an aggregation is refused by name rather than silently ignored —
its rows are groups, and the result is already ordered by its grouping columns,
because PostgreSQL promises no order for a `GROUP BY` and an unordered report
shuffles between requests.

**What is still `storm.SQL[T]`:** joins that project across tables, window
functions, CTEs, `FILTER`, `HAVING`, grouping sets, and grouping by an
expression such as `date_trunc('day', …)`. The orders example keeps its
`DailyRevenue` raw for exactly that last reason. The designed surface for all
of it is in [docs/COMPLEX-QUERIES.md](docs/COMPLEX-QUERIES.md); this is the
single-table slab of it, complete rather than sketched.

### Go 1.27

The module now declares `go 1.27`, and CI builds on it.

**This raises the floor for consumers.** The `go` directive is a minimum, so a
project pinned to `GOTOOLCHAIN=local` on Go 1.26 will not build storm until it
upgrades; with the default `GOTOOLCHAIN=auto` the 1.27 toolchain is fetched
automatically and nothing is needed. Storm is pre-1.0 and the toolchain floor
moves with it.

Nothing in storm changed to accommodate it: the full suite passes under
`-race -shuffle=on`, every boundary gate holds, `govulncheck` is clean, and
**generated output is byte-identical** across the two toolchains — regenerating
under 1.27 produces the same files 1.26 did, which is the determinism guarantee
doing its job.

`bench/RESULTS.md` still records **Go 1.26.6** in its environment line, and
deliberately so: those numbers were measured on that toolchain. It will change
when the benchmarks are re-run, not before.

### The generate step stops being something to remember

Go has no build hook, so the step cannot be removed — but *remembering* it can
be, and that was the actual cost. A stale store used to **compile**: add a
field, skip `generate`, and the project built cleanly with the column simply
absent from the API. You found out when you finally typed `product.Barcode`,
possibly much later and somewhere else. Silence was the problem, not the
command.

**`storm watch <dir>`** regenerates on save. Leave it running and editing a
model is the whole workflow — no dependency added, it polls with the same walk
rules discovery uses, debounces editor write-bursts, and never exits on a
broken model:

```console
$ storm watch store
storm: watching example.com/app → store
storm: ctrl-c to stop
storm: 5 model(s) → store (1.3s)
storm: 5 model(s) → store (871ms)     ← you saved model.go
```

**A compile-time staleness check.** Generated code now carries a shape
assertion per model — an unkeyed composite literal rebuilt from the struct's
own fields — so drift stops the build and names the field:

```
store/shape.gen.go:57:2: too few values in struct literal of type model.Product
store/shape.gen.go:67:5: m.OnHand undefined (type model.StockItem has no field or method OnHand)
```

It catches a field **added, removed, renamed or reordered**. It does *not*
catch a field's type changing, or any change inside `Schema`, `Plans` or
`Projections` — those are method bodies the type system cannot see, and
`verify -stale` remains the check for them. Models with an unexported field get
no assertion, because an unkeyed literal of one is illegal outside its own
package; the generated file says so by name.

**A file that does not parse now says so.** It used to be skipped silently,
which meant a typo in your only model file reported "no models found" and sent
you looking for a missing declaration:

```
storm: no models found, because 1 file(s) did not parse:
       model/model.go:146:1: expected declaration, found this
```

### Fixed: every predicate on a `bool` column

`bool` shared the `int64` value arena, so a predicate's value reached pgx as
`*int64` — which has no encode plan for OID 16. Every `Where(x.Flag.Eq(true))`
failed at execution with `cannot find encode plan`, on all rows, not some.

`bool` now has its own arena, which is the fix `TimeOfDay` already needed for
exactly the same reason. **No fixture in this repository had a bool column**,
which is the whole explanation for how it shipped; `internal/testmodel` has one
now, and `TestBoolPredicateBindsAsBool` asserts the two halves partition the
table — so a bound zero fails as loudly as a bind error.

While fixing it, the four hand-maintained lists that had to agree about arenas
(binder fields, Query fields, cursor declarations, bind switch) became one
`arenaTable`. Missing one of the four is what produced the bug.

### Fixed: a declared plan could collide with the automatic one

Every relation already generates a plan, so `Order.Lines` produces
`OrderWithLines`. Declaring `p.Named("WithLines")` produced the *same type name
a second time*, in the same package — and the failure surfaced as a
redeclaration error in the adopter's build, in a generated file, naming a type
they never typed.

`storm generate` now refuses, names the plan and the relation it conflicts
with, and says what to do: delete the declaration, because the relation tier
already provides that plan with a per-child `Order` and `Top` the declared one
does not have.

Both were found by [`examples/orders`](examples/orders), the first thing
outside this repository to use a bool column or to declare a plan over a
relation of the same name.

### New: examples/orders — a Go kit service

A separate module (its own `go.mod`, so go-kit stays out of storm's dependency
graph) implementing order fulfilment: catalogue, checkout that reserves stock
under concurrency, order retrieval, and a finance report. It runs against real
PostgreSQL and its concurrency test puts 12 goroutines against a stock of 20 to
prove the version column prevents overselling.

It is also the adoption path with nothing to bootstrap — no `cmd/storm`, no
`model.All()`.

### Not a breaking change

`tool.Main(model.All(), model.Queries())` still works, is still supported, and
is still the answer when storm's rules would not find your models. Both paths
generate **byte-identical** code, asserted in `scripts/check/outsider.sh` —
which grew a second stranger who writes no bootstrap at all, because everything
the first one exercises would keep passing if discovery were broken.

### One new failure, and what it says

Nothing in your source imports `storm/tool` any more, so `go mod tidy` cannot
record its dependencies and the first run fails with go's generic `updates to
go.mod needed`, pointing at a file you did not write. storm detects that exact
failure and prints the fix:

```
storm: the bootstrap needs storm's tool package recorded in your go.mod, and nothing in
       your source imports it. Run this once:

           go get github.com/gsoultan/storm/tool
```

## v0.2.0 — 2026-08-27

### Renamed: raorm is now **storm**

The module path changed, which for Go is a breaking change even though not a
line of API moved:

    github.com/gsoultan/raorm  →  github.com/gsoultan/storm

For a consumer the migration is two mechanical steps and nothing else:

```console
go mod edit -droprequire github.com/gsoultan/raorm
go get github.com/gsoultan/storm@v0.2.0
# then: sed -i '' 's|gsoultan/raorm|gsoultan/storm|g' on your imports
```

Everything else is a straight substitution — the package qualifier
(`raorm.SQL[T]` → `storm.SQL[T]`), the error prefixes, and the DSN environment
variable **`RAORM_DSN` → `STORM_DSN`**. Generated code carries the tool name
in its header, so **regenerate after upgrading**; `verify -stale` will tell
you if you forget.

The old path is not withdrawn and cannot be: `github.com/gsoultan/raorm`
v0.1.0 and v0.1.1 stay resolvable through the module proxy forever. They
simply stop receiving changes.

**One trap worth knowing about.** GitHub redirects the old repository name to
the new one, so `go list -m -versions github.com/gsoultan/storm` reports
`v0.1.0 v0.1.1 v0.2.0` — but the first two **cannot be used under this path**.
Their `go.mod` declares the old module path, and Go refuses the mismatch:

```
module declares its path as: github.com/gsoultan/raorm
        but was required as: github.com/gsoultan/storm
```

That is correct behaviour and not fixable from here — a tag's go.mod is
immutable. **Under `storm`, v0.2.0 is the first usable version.** If you want
a v0.1.x, require it under the old path, where it works exactly as it always
did.

### Added

- **`numeric[]`** decodes to `[]storm.Decimal` and encodes back, which closes
  type coverage: every type the model DSL can declare now round-trips.
  Element decoding is fallible — a numeric past the 18 significant digits a
  Decimal holds is an error rather than a wrong number — so `runtime.ArrayErr`
  joins `Array` as the single implementation of the bounds arithmetic a fuzzer
  once found a hole in.
- **`storm.TimeOfDay`** — PostgreSQL `time` (without time zone), microseconds
  since midnight. Its own type rather than a `time.Time`, for the reason
  `Interval` is not a `Duration`: an instant is a point on a calendar in a
  zone, a SQL `time` is none of those, and decoding one into the other forces
  a date to be invented. It gets `Eq`/`Gt`/`Gte`/`Lt`/`Lte` and ordering,
  which an interval cannot have, because 09:00 really is before 17:00.
  24:00:00 is accepted, as PostgreSQL accepts it.

### Fixed

- Adding a type surfaced three latent codegen faults, each of which would
  have hit the next type added: an arena missing from the capacity map read
  as capacity zero and failed the FIRST predicate as "too complex" (now a
  generation error naming the arena); two cursor-name maps produced
  `b.tods[] = q.tods[]`, caught by the parser; and the column handle wrote
  its value to the shared `int64` field while the arena read a different one
  — which compiled, bound zero, and matched every row.

## v0.1.1 — 2026-08-26

The release that makes the tool usable by someone who is not its author.
v0.1.0's `generate` could not produce compiling code in any module but this
one, and the rest of the commands were unreachable, so **v0.1.0 should be
skipped**.

### Fixed — the first-run path, none of which worked outside this repository

Found by doing the thing no gate had done: taking a fresh module outside both
storm and its adopter, running `go get`, and following the README. Detail and
the lesson in [docs/PRODUCTION-READINESS.md](docs/PRODUCTION-READINESS.md) P4.

- **`generate` emitted storm's own module path into the caller's module**, so
  a user's generated context package imported
  `github.com/gsoultan/storm/internal/store/...` and could not compile. The
  import path now comes from the host module's `go.mod`. This is the flagship
  command, and it had never worked for anyone but this repository — where the
  wrong answer happens to be the right one.
- **The tool was unreachable.** `Models` lived in `package main`, which cannot
  be imported, and the "generated bootstrap" its documentation referred to did
  not exist. Adopters could hand-roll `codegen.Package` (anubis did) but had
  no way to get `verify -pending`, `lint` or `explain` at all. The commands are
  now the importable package **`storm/tool`**; your whole tool is:

  ```go
  func main() { tool.Main(model.All(), nil) }
  ```

  `cmd/storm` remains as a stub whose only job is to fail with that
  instruction.
- **An output directory reached through a symlink was refused** ("outside this
  module"). On macOS `/tmp` is a symlink, so this hit anyone using a temporary
  directory. The deepest existing ancestor is now resolved on both sides.

### Added

- **`-raw-schema live`** — validate `storm.SQL[T]` declarations against the
  connected database instead of a scratch apply of the model. Required by any
  adopter whose model is a *projection* of a schema owned by migrations, whose
  queries therefore call functions and read tables the model does not
  describe. The first adopter could not use the tool without it. The default
  is unchanged, and the cost is stated: the model no longer vouches for those
  statements, so point it at a database built from migrations.
- **`storm.SQLExec`** — the no-rows half of the escape hatch, for the `:exec`
  statements that are about a third of a real query file. Same placeholder
  precheck as `SQL[T]`, and generation *requires* a zero-column result, so an
  exec that silently returned rows is a build failure pointing at `SQL[T]`.
- **Fast `int8[]` and `text[]` parameter codecs**, joining `uuid[]`. Measured
  at 500 elements: `int8[]` 466 allocations → 1 (21× faster), `text[]` 503 → 1
  (8×). Schemas with bigserial keys bind `int8[]` on the same `= ANY($1)`
  relation-load path storm's uuid-keyed fixtures hid.
- **`runtime.ShapeCap`** (default 1024) bounds the compiled-statement cache,
  with `SetShapeCap(0)` to opt out and a generated `ShapeFlushes()` gauge per
  package. 100k distinct shapes retain 170 KB instead of 27.8 MB.
- **Wire-format guard** in `runtime/pgxdrv`: pools in
  `QueryExecModeSimpleProtocol`/`Exec` are refused at construction, and every
  result is checked once per statement. Under those modes `false` arrives as
  the byte `'f'` and decoded as **true** — a silent inversion. Costs 3.82 ns
  per statement, zero allocations. See [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)
  for the PgBouncer table.
- **Generated headers carry the storm version**, so "which storm wrote this?"
  is answerable from the file.
- [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) and
  [docs/PRODUCTION-READINESS.md](docs/PRODUCTION-READINESS.md).

### Changed

- `runtime.TextArray` and friends name a text-format array
  (`ErrArrayTextFormat`) instead of misreporting it as multi-dimensional. An
  `enum[]` arrives as text because pgx has no binary codec for one; the error
  now says to declare the column `text[]` or cast it.

## v0.1.0 — 2026-08-26

First tagged release. Postgres only; the dialect seam exists and is
CI-enforced but has one implementation, which makes it a hypothesis rather
than a fact (see [docs/DIALECTS.md](docs/DIALECTS.md)).

- Model-first schema with generated, never-applied migrations; `diff` /
  `verify` / `verify -stale` / `verify -pending`.
- Compile-time query building: a dynamic query's shapes each compile once and
  a warm call allocates nothing to build its SQL.
- Relations as **named plans** with asserted round-trip counts; reading an
  unloaded relation does not compile.
- Writes: masked inserts and updates, optimistic locking, `COPY` bulk load,
  FK-ordered atomic unit-of-work.
- `storm.SQL[T]`: any statement PostgreSQL can run, typed, with a generated
  scanner validated at build time.
- Tooling gates: `lint` (round-trip budgets), `explain` (plans every
  statement), coverage floors, fuzzing, and an injection property that is
  structural rather than a filter.
- **First adopter shipped**: anubis's authz context — 44 queries, sqlc
  removed, authorize p95 unchanged.
