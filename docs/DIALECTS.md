---
tags: [storm, dialects, portability]
updated: 2026-12-04
status: implemented for PostgreSQL, MySQL 8, MariaDB, SQL Server, Oracle (SQL-only), SQLite, CockroachDB, ClickHouse, Cassandra/ScyllaDB and MongoDB
---

# Targets: SQL dialects and document stores

> **For an interpreter, multi-dialect is a runtime tax. For a compiler, it is a
> build-time cost.**

> **Built, as of v0.3.0.** `compile/myddl` renders MySQL 8 DDL, and
> `storm portable mysql` reports every construct that does not cross — by
> column, with what to do instead. Verified by applying the emitted DDL to a
> real MySQL 8 (`scripts/check/mysql.sh`).
>
> **And storm now GENERATES for MySQL and MariaDB.** What
> [ADR-0007](adr/0007-mysql-runtime-needs-a-second-decoder-family.md) said was
> the real cost — a second decoder family, because the `Executor` port hands
> back raw wire bytes and every scanner decoded PostgreSQL big-endian — is
> built: `runtime/mydec` decodes the little-endian binary protocol,
> `codegen` takes the dialect as a build-time parameter, `compile/mysql` and
> `compile/mariadb` hold the SQL, and `runtime/mydrv` is a stdlib-only adapter
> that speaks the wire directly rather than wrapping a `database/sql` driver
> (which would hand back values already decoded, and force re-encoding).
> A generated package does real CRUD against both engines, through a pool,
> over TLS. SQL Server and Oracle followed; MongoDB is a back end rather than a
> dialect, and has a section of its own below.

## What differs on MySQL and MariaDB, and why

Every item is a decision, not an omission. A construct storm cannot express on a
target is REFUSED at generate time; a construct whose cost differs but whose
answers do not is widened, and named here.

| Construct | PostgreSQL | MySQL / MariaDB | Why |
|---|---|---|---|
| uuid primary key | `DEFAULT gen_random_uuid()` | generated **client-side**, v7 | `UUID()` is version 1: it embeds the SERVER'S MAC ADDRESS in a value that ends up in URLs, and it is a different version from the one the model asked for. v7 keeps the key time-ordered, which matters more here because the primary key IS the clustered index |
| partial UNIQUE index | native | **refused** | Widening it changes ANSWERS: rows the predicate excluded could coexist and now conflict. This is soft delete's live-scoped uniqueness |
| partial non-unique index | native | widened to a plain index | Costs storage and a little scan time; changes no answer. Refusing it would refuse `storm.OneOfN` entirely, whose per-variant lookup indexes are partial |
| `INSERT … RETURNING` | yes | MySQL no, MariaDB yes | On MySQL `Insert` leaves the caller's row unchanged and the doc comment says so at the call site |
| upsert | `ON CONFLICT <target>` | **not generated** | `ON DUPLICATE KEY UPDATE` names no target — it fires on ANY unique key — so `OnConflictEmail()` would be a lie about which index it watched. Calling it is a compile error naming what is missing |
| recursive cycle guard | an array of visited keys | a HEX string with `FIND_IN_SET`, bounded | No array type. The path column has a fixed width, so a traversal deeper than it can hold is refused rather than left to the server's `sql_mode` to turn an overflow into an error rather than a truncation |
| bound key list | one array parameter, unnested | one JSON document, `JSON_TABLE` | No array parameter. A BINARY key travels as hex and returns through `UNHEX`, which keeps the comparison on the key's index |
| arc exactly-one CHECK | `(…)::int + (…)::int = 1` | `(…) + (…) = 1` | A boolean is already 1 or 0 in arithmetic here. storm wrote this expression, so storm respells it; a check the MODEL declared is passed through untouched |
| `migrate.Auto` | yes | **PostgreSQL-only** | MySQL DDL is not transactional, so the one-transaction guarantee automigrate is built on does not exist. Use `storm ddl -dialect …` with your own tool |
| `storm.AnyRef` discriminator | `varchar(64)` | `varchar(64)` | It holds a table name, which is bounded — and an unbounded one cannot be indexed here without a key length, while PostgreSQL refuses a prefix index |
| `HasAnyKey` / `HasAllKeys` | `?\|` and `?&` | `JSON_OVERLAPS` / `JSON_CONTAINS` over `JSON_KEYS` | No such operators. One bound value either way, so the statement's shape does not depend on how many keys were asked for. The value is not cast: MariaDB has no `CAST(… AS JSON)` |
| `storm.SQL` escape hatch | validated by PREPARE | validated by `COM_STMT_PREPARE` | The server reports the parameter count and every result column's type without running anything. `?` carries no ordinal, so the argument count a call must pass is the server's, recorded by the generator with `storm.RegisterStatementArgs`, not a scan of the text. A column storm would decode at the wrong width — `TINYINT` other than `TINYINT(1)`, or anything `UNSIGNED` — is refused with the cast that fixes it. MariaDB's `JSON` is `LONGTEXT`, so it reads into a `string` |

## What differs on SQL Server, and why

Measured 2026-09-20 against Azure SQL Edge 15.0 (arm64) and gated in CI against
`mcr.microsoft.com/mssql/server`. The lowering is `compile/mssql` and
`compile/msddl`; `scripts/check/mssql.sh` runs every statement of it.

The shape of the list is different from MySQL's. MySQL's differences are mostly
things it LACKS; SQL Server's are mostly things it POSITIONS differently — and
three of the entries below are capabilities MySQL had to refuse.

| Construct | PostgreSQL | SQL Server | Why |
|---|---|---|---|
| placeholder | `$1` | `@p1` | Parameters are NAMED, and a name is an identifier, so `@1` is a syntax error rather than a terse `@p1`. Because they are names, a reused ordinal binds ONCE — which MySQL's positional `?` cannot do, and which is what makes the two rows below possible |
| keyset row comparison | `(a, b) > ($1, $2)` | expanded to an OR-chain | There is no row constructor. The expansion mentions each name twice and binds each value once |
| declared parameter in two union branches | one value | one value | Named, so this crosses unchanged. `compile/mysql` refuses it outright |
| row cap | `LIMIT n OFFSET m` | `OFFSET m ROWS FETCH NEXT n ROWS ONLY` | A clause OF `ORDER BY`, so a capped read with no ordering is a syntax error — `ORDER BY (SELECT NULL)` is the fallback. The operands are also REVERSED, so the paging arguments bind offset first |
| existence probe cap | `LIMIT 1` | `SELECT TOP 1` | `TOP` needs no ordering, which is exactly what a probe has none of |
| `RETURNING` | a trailing clause | `OUTPUT`, **positional** | It sits between the assignments and the predicate. At the end it is a syntax error, so the insert carries it in its punctuation and the update hands it to a splicer that knows where it goes  | ✓ |
| row lock | `FOR UPDATE` suffix | `WITH (UPDLOCK, ROWLOCK)` **table hint** | Attached to the table reference in `FROM`, not the end of the statement. `SKIP LOCKED` is `READPAST`; `FOR SHARE` is `REPEATABLEREAD`, not `HOLDLOCK`, which would be SERIALIZABLE and take range locks nobody asked for |
| uuid primary key | `DEFAULT gen_random_uuid()` | `DEFAULT NEWID()` | Server-side, and a real v4. **Not** client-side, unlike MySQL — with a default and an `OUTPUT` clause, an insert that names no key comes back carrying one. `uuidv7()` is refused: `NEWID()` is v4 and `NEWSEQUENTIALID()` derives from the server's MAC |
| partial UNIQUE index | native | **native** | Filtered indexes exist, so soft delete's live-scoped uniqueness ports. This is the refusal MySQL cannot avoid |
| covering index | `INCLUDE` | `INCLUDE` | Also native. MySQL has no covering clause and rewrites them as trailing keys |
| nullable UNIQUE | many NULL rows | **translated** to a filtered index | `UNIQUE` treats NULLs as EQUAL here and accepts exactly one. That changes ANSWERS, so `WHERE col IS NOT NULL` is added — which indexes exactly the rows PostgreSQL's index constrained. `NULLS NOT DISTINCT` is therefore the plain form here, and the one MySQL refuses |
| `GROUPING SETS` / `CUBE` / `GROUPING()` | native | **native** | All three, in the function spelling. MySQL has only `WITH ROLLUP` and refuses the rest |
| `LATERAL` | `CROSS JOIN LATERAL` | `CROSS APPLY` | Same construct, different keyword. MariaDB has neither  | ✗ → `~` window |
| bound key list | one array parameter, unnested | one JSON document, `OPENJSON … WITH` | No array parameter. Unlike MySQL there is no hex round trip: a uuid is `UNIQUEIDENTIFIER`, so it travels as its own text and returns as itself, leaving no expression wrapped around the indexed column |
| recursive cycle guard | an array of visited keys | an `NVARCHAR(MAX)` path with `CHARINDEX` | No array type — but no declared width either, so unlike MySQL there is no depth at which the guard silently stops guarding. The server's own 100-level ceiling is lifted with `OPTION (MAXRECURSION 0)`, because the real bound is the caller's depth parameter |
| arc exactly-one CHECK | `(…)::int + (…)::int = 1` | `CASE WHEN … THEN 1 ELSE 0 END + … = 1` | A predicate is not a value here, so there is no arithmetic coercion to lean on |
| `FILTER (WHERE …)` | native | **refused** | No such clause. The rewrite changes what the aggregate counts rather than how it is spelled |
| JSON containment | `@>`, `<@` | **refused** | Through the 2019 level the JSON support is `JSON_VALUE`, `JSON_QUERY`, `ISJSON` and `OPENJSON` — there is no containment predicate at all. `HasAnyKey` IS expressible, through `OPENJSON` over both sides |
| numeric `RANGE` frame | `RANGE BETWEEN 3 PRECEDING` | **refused** | `RANGE` takes only `UNBOUNDED` and `CURRENT ROW`. `ROWS` accepts the offset, but the two differ over ties |
| upsert | `ON CONFLICT <target>` | `MERGE` | A different STATEMENT, not a clause, so the whole shape comes from the back end. `WITH (HOLDLOCK)` is not optional: without it two concurrent merges of one key both insert and one fails, which works in every test and breaks under load. The UNTARGETED `DoNothing()` is refused by name — a bare `DO NOTHING` fires on any unique index, and a match condition names columns |
| `ON DELETE RESTRICT` | `RESTRICT` | `NO ACTION` | No such keyword; `NO ACTION` is what it means, and the difference PostgreSQL draws is not observable through a constraint storm generates, which is never `DEFERRABLE` |
| `storm.SQL` escape hatch | validated by PREPARE | validated by `sp_describe_first_result_set` | The escape hatch's safety is that a server of the TARGET's own kind types every declared statement. SQL Server has no descriptor on a prepared handle and two system procedures that answer the same questions without running the statement — and the order is not obvious: the result-set one refuses a statement whose parameters are undeclared, so the parameter one runs first and its answer is fed in |
| `-raw-schema model` | a scratch SCHEMA and a `search_path` | a scratch DATABASE | There is no `search_path` here, so unqualified names always resolve in the user's default schema; a scratch schema would need an `ALTER USER` that outlives the run |
| enum | a native `CREATE TYPE … AS ENUM` | `NVARCHAR(n)` + a `CHECK` | No enum type. The width is the widest label and the constraint is what makes it an enum rather than any string |
| `storm diff` / `storm verify` | a scratch SCHEMA and a `search_path` | a scratch DATABASE | Same reason as `-raw-schema model` above, and the same price: a SQL Server session is bound to its database at LOGIN, so normalisation needs a second connection rather than a `SET` |
| `ADD COLUMN` | `ALTER TABLE t ADD COLUMN c …` | `ALTER TABLE t ADD c …` | The word `COLUMN` is not optional here, it is a syntax error — the parser reads it as a column literally named `COLUMN` |
| `SET NOT NULL` / `ALTER … TYPE` | two separate statements | one `ALTER COLUMN` carrying both | The type is restated on every change, including one that is only about nullability. Nullability is always spelled out: an `ALTER COLUMN` that omits `NULL`/`NOT NULL` takes `ANSI_NULL_DFLT_ON`'s answer, which is a session setting |
| `SET DEFAULT` | a property of the column | a named `CONSTRAINT` | `ADD CONSTRAINT … DEFAULT` on a column that already has one is error 1781, not a replacement, so changing a default is a drop and an add. Dropping one means NAMING it, and a default storm did not write is called `DF__users__status__7A672E12` — so the drop reads `sys.default_constraints` rather than guessing |
| `DROP INDEX` | `DROP INDEX ix` | `DROP INDEX ix ON t` | The table is not optional |
| `CREATE INDEX CONCURRENTLY` | yes | **none** | `WITH (ONLINE = ON)` is an Enterprise edition feature. Emitting it would produce a migration that works on the machine it was written on and fails with "not supported in this edition" on the one it was written for, during the deployment rather than during review. `Plan.Concurrently` returns the plan unchanged |
| `migrate.Auto` | `pg_advisory_lock`, three groups | `AutoMSSQL`, `sp_getapplock`, ONE transaction | Same promises, different mechanism — and one kept more easily. PostgreSQL's plan splits three ways (enum labels first and alone, then the transaction, then the steps that cannot be in one) and every split is a place a failure leaves the schema half moved. Neither split exists here: no enum type to add a label to, no non-blocking index build. DDL is transactional, so a failure anywhere rolls the whole plan back |
| the migration namespace | `search_path`, set per transaction | **the login's default schema** | There is nothing to set. `AutoMSSQL` and `storm diff` REFUSE to start when the schema they were asked to migrate is not the one unqualified DDL lands in, rather than writing tables into one schema while diffing another — which produces a plan that never empties |
| `storm verify -pending` | replays into a scratch SCHEMA | replays into a scratch DATABASE | One `Exec` per FILE either way, because that is what a migration runner does — and here it is also required: a file storm wrote can hold a `DECLARE`, which is scoped to the batch |

One restriction with no PostgreSQL counterpart: SQL Server refuses `ALTER COLUMN`
on a column used in an **index** unless the type is unchanged and the new size is
larger — widening an `NVARCHAR(200)` under a `UNIQUE` to `NVARCHAR(300)` is
allowed, narrowing it or changing it to something else is not. storm marks the
narrowing destructive either way; the server refuses it regardless of the flag.

## What differs on CockroachDB, and why

Measured 2026-12-04 against CockroachDB 25.2 and gated in CI
(`scripts/check/cockroach.sh`). CockroachDB speaks PostgreSQL's wire protocol
and implements nearly all of its grammar, so this target is PostgreSQL with
the differences written down rather than a fifth SQL back end: the runtime is
`runtime/caduceusdrv`, the decoders are PostgreSQL's binary family, the SQL is
`compile/pgsql`'s, and the DDL is `compile/pgddl`'s. `compile/cockroach` and
`compile/crdbddl` hold only what differs, and `codegen`'s `cockroachLowering`
overrides only those fields — the shape `mariadbLowering` has over MySQL.

The relation, soft-delete, set-based-write and bounded-purge fixtures the
other targets run pass unchanged against it, apart from the three refusals
below that they happen to use.

| Construct | PostgreSQL | CockroachDB | Why |
|---|---|---|---|
| `SKIP LOCKED` | beneath the limit | **not generated** | CockroachDB locks the rows a read has already CHOSEN — after its filter, sort and limit — so `… ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED` returns nothing while another worker holds the oldest row, rather than the next one. Measured in serializable and read committed alike. That is the queue claim's whole contract, so `ForUpdateSkipLocked`, `ForShareSkipLocked` and `Take` are not generated: calling one is a compile error, not a queue with one worker |
| `LOCK TABLE` | yes | **not generated** | No such statement. `LockTimeout` is generated — `lock_timeout` is a setting CockroachDB has |
| `GROUPING SETS`, `ROLLUP`, `CUBE`, `GROUPING()` | native | **refused** | None exist. A rollup emitted as a plain `GROUP BY` returns fewer rows than it declared |
| bounded purge (`DeleteBatch`) | by `ctid` | by primary key | No `ctid`. The subquery still carries the read's predicate, order and limit |
| uuid primary key | `DEFAULT gen_random_uuid()` | the same | A RANDOM key is what CockroachDB wants: the primary key orders the ranges, and a time-ordered one sends every insert to the same one |
| `serial` | a sequence at the declared width | **identity column** | CockroachDB's own `serial` is an INT8 of `unique_rowid()` whatever width was declared, so a `serial4` would come back as a different type. An identity column is a real sequence at the declared width |
| shared lock | blocks writers | no lock under SERIALIZABLE | A conflicting write makes one transaction retry instead, so what the caller reads is still what commits |
| `INCLUDE` | `INCLUDE` | `STORING` | Same covering index, different word |
| invisible index | refused | `NOT VISIBLE` | CockroachDB has MySQL's feature |
| hash, brin index; `text_pattern_ops`, `jsonb_path_ops`; storage parameters | native | **widened** | Costs only: an ordered index answers what hash and brin answered, CockroachDB compares text by bytes so a prefix `LIKE` needs no operator class, the default inverted index answers `@>`, and there are no heap pages to leave room in |
| trigram index | `pg_trgm`, installed | built in | No extension. A trigram gist index is built as the inverted one |
| exclusion constraint | native | **refused** | No `EXCLUDE` |
| `NULLS NOT DISTINCT` | 15+ | **refused** | A unique index admits any number of NULL keys; dropping the clause changes answers |
| index key `COLLATE` | native | **refused** | Not on an index key |
| declarative partitioning | native | **refused** | CockroachDB splits a table into ranges itself |
| deferrable foreign key | native | **refused** | Every foreign key is checked at the end of its statement |
| `cidr`, `macaddr`, `tstzrange`, `hstore` | native | **refused** | Not types CockroachDB has. Each refusal names what to use |
| `json` | text kept as written | **refused** | Accepted and stored as `jsonb`, which keeps no key order, duplicate keys or whitespace — use `jsonb` |

### CockroachDB: what works today

| command | CockroachDB |
|---|---|
| `storm ddl -dialect cockroach` | works |
| `storm portable cockroach` | works |
| `storm generate -dialect cockroach` | **works** |
| `storm import` / `diff` / `verify` / `explain` / `watch` | refuse — CockroachDB's `pg_catalog` is an emulation that differs where storm's introspection reads it (a foreign key's actions, for one), so it needs a reader of its own |
| `migrate.Auto` | refuses with `migrate.ErrCockroach`, recognising the server by the `crdb_version` it reports at login — CockroachDB's `pg_advisory_lock` is accepted and does nothing, so automigrate's one-applier guarantee would not exist there |
| `storm.SQL` | refused — validated only by a server of the target's kind, and storm's PostgreSQL check prepares into a scratch schema in a way CockroachDB does not accept |

## What differs on ClickHouse, and why

Measured 2026-12-04 against ClickHouse 26.8 and gated in CI
(`scripts/check/clickhouse.sh`). ClickHouse is an analytical engine: it has
no transactions, no row locks, no `RETURNING`, no `ON CONFLICT`, and it
enforces no primary, unique or foreign key. storm's API promises answers
that rest on several of those, so this target is the one where the most is
**emulated** — by `runtime/chdrv`, the adapter, rather than by the SQL — and
where what cannot be emulated honestly is not generated.

The SQL is `compile/clickhouse`'s, the DDL `compile/chddl`'s, and the
driver is yours: storm is tested against caduceus's
(`github.com/gsoultan/caduceus/clickhouse/stdlib`, registered as
`caduceus-clickhouse`). Open it through `chdrv.DSN`, which adds the session
settings that make ClickHouse answer as PostgreSQL does: NULL for a LEFT
JOIN's missing row and for an aggregate over no rows, a NULL subtotal key in
a rollup, and a column's own value, not a same-named alias's, in a `WHERE`.

| Construct | PostgreSQL | ClickHouse | Why |
|---|---|---|---|
| Row count of `UPDATE`, `DELETE` | reported | `~` counted | A lightweight write reports none. `chdrv` counts the rows its `WHERE` selects just before it runs; a write landing between the two is not counted |
| Primary key, `UNIQUE`, unique index | enforced | `~` checked | `ORDER BY` sorts and refuses nothing. `compile/chddl` records every key in a `_storm_keys` table, and `chdrv` refuses an `INSERT … VALUES` whose key is taken — by a stored row or another row of the same statement — with `runtime.ErrUniqueViolation`. Expression keys (`lower(email)`), live-scoped soft-delete uniques and `NULLS NOT DISTINCT` are checked as declared |
| Foreign key | enforced | `~` checked | A reference to no parent is refused with `runtime.ErrForeignKeyViolation`. A parent `DELETE` performs `ON DELETE`: `CASCADE` deletes, `SET NULL` clears, `RESTRICT` and `NO ACTION` refuse. `SET DEFAULT` is **refused** at generate time |
| Key checks under concurrency | atomic | **best effort** | Each check is a read just before the write, and with no transaction nothing holds the answer still: two writers inserting the same key at the same instant can both succeed. An `INSERT … SELECT` and an `UPDATE` are not checked |
| Transactions | yes | **unit of work** | `StartTx` pins one connection; every statement runs when called. `Rollback` after a write returns `chdrv.ErrNoRollback`, naming how many writes stand, rather than pretend |
| `FOR UPDATE`, `FOR SHARE`, `SKIP LOCKED`, `Take`, `LOCK TABLE` | yes | **not generated** | No row locks. Calling one is a compile error |
| Upsert (`ON CONFLICT`) | yes | **not generated** | No such clause, and a check-then-write would not be atomic |
| `RETURNING` | yes | **not generated** | Keys are made client-side (uuid), so an insert needs nothing back |
| `DISTINCT ON`, `LATERAL` | yes | **not generated** | Neither exists |
| `CHECK` | NULL passes | the same | ClickHouse fails a NULL check, so each is written `ifNull(expr, true)` |
| `numeric` arithmetic | exact | `~` Decimal | A plain decimal literal is Float64 here, so every literal and parameter is cast to a Decimal at its scale, division is done at scale + 6 and rounded, and aggregates are rounded back to the column's scale |
| `lag`, `lead`, `first_value` | NULL at the edge | `~` | ClickHouse returns the type's default; storm uses `lagInFrame(toNullable(x))` over the whole partition and `first_value_respect_nulls` |
| `ORDER BY … DESC` | NULLs first | `~` | Written `DESC NULLS FIRST` |
| `lower`, `upper` | Unicode | `~` | Written `lowerUTF8`, `upperUTF8` |
| `UNION` | distinct | `~` | Written `UNION DISTINCT`, wrapped so the `ORDER BY` binds to the whole |
| Recursive CTE | cycle-safe via storm's path | `~` array path | `WITH RECURSIVE` with an array of visited keys |
| enum | ordered by declaration | `Enum8`/`Enum16` | Numbered in declaration order, so it sorts the same |
| `timestamptz` | 4713 BC – 294276 AD | `DateTime64(6, 'UTC')` | Years 1900–2299 only; Go's zero time is stored as 1900-01-01 and read back as zero |
| index | btree, … | skip index | `minmax`, or `bloom_filter` for a unique key so its check is cheap |
| array column, `serial`, table with no primary key, exclusion constraint, partitioning, PostgreSQL-only types | native | **refused** | Each refusal names what to use |

### ClickHouse: what works today

| command | ClickHouse |
|---|---|
| `storm ddl -dialect clickhouse` | works — one statement per element, `_storm_keys` first |
| `storm portable clickhouse` | works |
| `storm generate -dialect clickhouse` | **works** |
| `storm import` / `diff` / `verify` / `explain` / `watch`, `migrate.Auto` | refuse — PostgreSQL's catalogue and advisory lock |
| `storm.SQL` | refused — validated only by a server of the target's kind |

## Cassandra and ScyllaDB run native CQL

Measured 2026-12-05 against Cassandra 5.0 and ScyllaDB 2025.1, and gated in
CI against both (`scripts/check/cassandra.sh`). A package generated for
`-dialect cassandra` sends the statements `compile/cql` writes, and
`runtime/caduceusdrv/cqldrv` runs them as CQL through caduceus. What CQL can
answer goes to the server as written; what it cannot is finished in the
driver, over the rows the server returned. Nothing is mirrored and no other
database is involved.

| Construct | Cassandra / ScyllaDB | Why |
|---|---|---|
| Storage | **one table per model**, keyed by the model's primary key as one partition key | uuid, boolean, smallint/int/bigint, blob and double natively; timestamps, enums, documents and the rest as text, in the forms storm's SQLite target uses, so text order is time order |
| Rules | **`_storm_schema`**, written by `storm ddl -dialect cassandra` | Each table's NOT NULL columns, defaults, unique keys and foreign keys. A pool reads it at `NewPool`, and again on `Pool.Refresh` after DDL |
| Keyed reads | **one keyed `SELECT` per key** | A WHERE that pins every primary key column with `=` or `IN` (up to 256 keys) reads those partitions and nothing else |
| Other reads | **a scan** | Columns set equal to one value are filtered at the server (`ALLOW FILTERING`); the rest of the WHERE, `ORDER BY`, `OFFSET`, `LIMIT`, keyset paging, `Count` and `Exists` are applied in the driver. The cost is the rows the server filter lets through, not the rows returned |
| Predicates | **the full set** | Comparisons, `IN`, `LIKE`/`ILIKE`, prefix and suffix, `EqLower`, null tests, `Any`/`Not` and the JSON predicates are evaluated in the driver with PostgreSQL's semantics |
| Insert | **`IF NOT EXISTS`** | A duplicate key is `runtime.ErrUniqueViolation`, not an overwrite |
| Update, delete | **read, then one lightweight transaction per row** | Each row is written by key, conditioned on still holding what was read in every column the statement reads or writes; a row changed in between is read again and written if it still matches. Each row is atomic; a statement over several rows is not |
| Unique and foreign keys, NOT NULL, defaults, `ON DELETE` | **enforced by the driver** | A unique value is looked up before a row takes it, a parent before a row points at it, and a delete performs each referencing key's `ON DELETE`. The check and the write are not locked together, so two writers racing for one unique value can both win |
| `CHECK`, generated columns | **evaluated by the driver** | On every insert and update, before the write: a generated column is computed from the row, and a CHECK that is FALSE is `runtime.ErrCheckViolation` (NULL passes, as in SQL). The expression may use comparisons, `IN`, `LIKE`, `BETWEEN`, `IS NULL`, `CASE`, arithmetic, `\|\|` and `lower`, `upper`, `trim`, `length`, `char_length`, `abs`, `coalesce`; anything else (a cast, another function) is refused by `storm portable`. An update conditions its write on the columns those expressions read, so a concurrent change to one of them is read again |
| Relations and fetch plans | **yes** | Plans, has-many, its inverse and many-to-many load as on every target: one keyed or `IN` read per level. `ChildTop` reads the children of every parent in one scan and keeps the first n of each (`LIMIT n PER` the key) in the driver |
| Declared joins | **a hash join in the driver** | The declaring table is read with its own conjuncts; each joined table is then read once, by `IN` over the keys the rows so far carry when its ON clause is an equality with an earlier table (a keyed read when that column is its primary key), or scanned otherwise. Inner and LEFT joins, any ON expression, the declared WHERE, order and paging, and `Count` run as on SQL. A join over a CTE, an aggregate, a window function or a JSON field is refused by name until stage 4 |
| `Has…`/`HasNo…`, probes | **an EXISTS the driver answers** | The related table is read once per statement, filtered by what the EXISTS says about it alone, and grouped by the key it is correlated on; each row is then a lookup. The read costs a scan of the related table |
| Aggregations | **grouped in the driver** | The rows are read as any other read (a join's tables included), then grouped, with `count`, `sum`, `avg`, `min` and `max`, `DISTINCT`, `FILTER`, `HAVING`, ordering by any output and paging over the groups. `date_trunc` (in UTC), `nullif` and the other evaluated functions may group. A numeric result is a double rounded to its declared scale, as on SQLite. Grouping sets, `FirstOf` and window functions are refused by name until a later stage |
| Unions | **merged in the driver** | Each branch is read as any other read, with its own declared WHERE and its table's live rows; the rows are appended in branch order (`UNION` keeps the first of equal rows), then ordered by the outputs and capped |
| Recursive reads (`Descend`, `Ascend`) | **one read per level** | The roots are read by key, then each level is the rows whose parent is one of the level's keys (or, upward, the rows the level points at), with the live rows only at every level. A row already on the path that reached it is not followed again, as PostgreSQL's path array guards a cycle, so a cycle ends and two roots on one chain each get their own path. The depth bound is required |
| Versioned update | **yes** | A stale version is `runtime.ErrStaleWrite` |
| Transactions | **a unit of work** | `StartTx` runs its writes as they come; `Rollback` after a write returns `cqldrv.ErrNoRollback` |
| `RETURNING`, upsert, row locks | **not generated** | A lightweight transaction applies or does not; it names no conflict target and returns nothing |
| Bulk load | one insert per row | |

### Cassandra: what is not generated yet

`storm portable cassandra` and `storm generate -dialect cassandra` refuse each
of these by name, until the stage that adds it: grouping sets, `FirstOf`,
window functions, a declared join over an aggregation, projections,
arcs and polymorphic references, a `CHECK` or generated column whose expression the
driver cannot evaluate, a unique key
over an expression or with a WHERE of its own, `ON UPDATE` actions,
`ON DELETE SET DEFAULT`, deferrable keys, row locks, `Takes`, `Tallies` and
`InsertSelect`.

### Cassandra: what works today

| command | Cassandra / ScyllaDB |
|---|---|
| `storm ddl -dialect cassandra` (or `scylla`) | works — CQL tables, then `_storm_schema` rows |
| `storm portable cassandra` | works — the list above |
| `storm generate -dialect cassandra` | **works** |
| `storm import` / `diff` / `verify` / `explain` / `watch`, `migrate.Auto`, `storm.SQL` | refuse |

## Why this strengthens the thesis rather than diluting it

GORM, Ent, and Bun branch on dialect **per query, at runtime**, because they
build SQL per query at runtime. That branch sits on the hot path forever, and it
is a large part of why their builders allocate.

storm knows the target at `storm generate` time. Generated code contains SQL
text for exactly one dialect, already lowered, already interned. **There is no
dialect branch at runtime, because there is no dialect decision at runtime.**

Adding MySQL, SQL Server, and Oracle therefore costs a generator back end and a
test matrix — and costs the hot path nothing at all. Multi-dialect makes storm's
advantage over the interpreters *larger*, not smaller.

**One binary, several engines** — the on-prem case where a customer brings their
own database — is handled by generating for N targets and selecting the compiled
statement table once at init. That is one pointer indirection at startup, not a
branch per query.

## The capability model

Capabilities are negotiated at **build time**, never sniffed at runtime.

```go
type Capabilities struct {
    Placeholder   PlaceholderStyle // $1 | ? | @p1 | :1
    IdentQuote    QuoteStyle       // " | ` | [ ]
    MaxIdentLen   int
    Returning     ReturningStyle   // RETURNING | OUTPUT | RETURNING INTO | none
    ArrayBind     bool             // one placeholder for a list?
    Lateral       LateralStyle     // LATERAL | APPLY | none
    CTE, Recursive, Window bool
    Upsert        UpsertStyle      // ON CONFLICT | ON DUPLICATE KEY | MERGE | none
    BulkLoad      BulkStyle        // COPY | LOAD DATA | TVP | ARRAY DML | bulkWrite
    EmptyIsNull   bool             // Oracle
    NativeBool    bool             // Oracle < 23c: no
    ForeignKeys   bool             // Mongo: no
    MultiDocTx    bool             // Mongo: replica set only
}
```

A query using a capability the target lacks **fails generation**, naming the
feature, the target, and the source line. It never fails on a customer's install.

## Capability matrix

`✓` native · `~` emulated by a lowering pass · `✗` generation error

| | Postgres | MySQL 8 | MariaDB 10.6 | SQL Server | Oracle 19 | SQLite 3.45 | MongoDB 7 | CockroachDB 25.2 | ClickHouse 26.8 |
|---|---|---|---|---|---|---|---|---|---|
| Placeholder | `$1` | `?` | `?` | `@p1` | `:1` | `?` | BSON | `$1` | `?` (numbered by storm) |
| Ident quote | `"` | `` ` `` | `` ` `` | `[ ]` | `"` | `"` | — | `"` | `"` |
| Max ident | 63 | 64 | 64 | 128 | 128 (30 pre-12.2) | none | — | none | none |
| `RETURNING` | ✓ | ✗ → `~` | ✓ insert/delete | ✓ `OUTPUT` | ✓ `RETURNING INTO` | ✓ | `~` findAndModify | ✓ | ✗ not generated |
| CTE | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✗ | ✓ | ✓ |
| Recursive CTE | ✓ | ✓ | ✓ | ✓ | ✓ (+`CONNECT BY`) | ✓ | `~` `$graphLookup` | ✓ | ✓ |
| Window fns | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | `~` `$setWindowFields` | ✓ | ✓ (`~` edges) |
| `LATERAL` | ✓ | ✓ 8.0.14+ | ✗ | ✓ `APPLY` | ✓ 12c+ | ✗ → `~` window | `~` `$lookup` pipeline | ✓ | ✗ not generated |
| Array bind | ✓ `= ANY($1)` | `~` expand | `~` expand | `~` TVP/expand | `~` expand | `~` `json_each` | ✓ `$in` | ✓ `= ANY($1)` | ✓ `IN ?` |
| Upsert | ✓ `ON CONFLICT` | ✓ `ON DUP KEY` | ✓ | ✓ `MERGE` | ✓ `MERGE` | ✓ `ON CONFLICT` | ✓ `upsert:true` | ✓ `ON CONFLICT` | ✗ not generated |
| Bulk load | ✓ `COPY` | `~` emulated | `~` emulated | ✓ **bcp**, implemented | ✓ array DML | `~` multi-row `INSERT` | ✓ `bulkWrite` | `~` multi-row `INSERT` | `~` multi-row `INSERT` |
| Non-equi join | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✗ | ✓ | ✓ |
| Foreign keys | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✗ | ✓ (not deferrable) | `~` checked by `chdrv` |
| Multi-stmt tx | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ (one writer) | `~` replica set | ✓ serializable | ✗ unit of work |
| Index methods | btree, hash, gin, gist, spgist, brin | btree, hash, fulltext | btree, hash, fulltext | clustered/nonclustered, columnstore | btree, bitmap | btree | single, compound, text | ordered, inverted (`gin`); hash/brin → ordered | skip indexes: minmax, bloom_filter |
| Full-text search | ✓ `tsvector`: `Matches`, `WebSearch` | ✓ `FULLTEXT`: `Matches` | ✓ `FULLTEXT`: `Matches` | ✗ | ✗ | ✗ | ✗ | ✗ | ✗ |
| Partial index | ✓ `WHERE` | ✗ | ✗ | ✓ filtered | ✗ (function-based) | ✓ `WHERE` | ✓ `partialFilterExpression` | ✓ `WHERE` | `~` unique only, checked by `chdrv` |
| Covering index | ✓ `INCLUDE` | `~` trailing keys | `~` trailing keys | ✓ `INCLUDE` | `~` trailing keys | `~` trailing keys | ✗ | ✓ `STORING` | ✗ |
| Expression index | ✓ | ✓ 8.0.13+ | ✓ | ✓ computed column | ✓ | ✓ | ✗ | ✓ | ✓ |
| Operator class / prefix | ✓ opclass, collation | ✓ prefix length | ✓ prefix length | ✗ | ✗ | collation (`BINARY`, `NOCASE`, `RTRIM`) | ✗ | trigram only; others dropped | ✗ |
| Unique NULLs | distinct, or `NULLS NOT DISTINCT` (15+) | distinct | distinct | one NULL | distinct | distinct | `sparse` | distinct (no `NULLS NOT DISTINCT`) | `~` distinct, or `NULLS NOT DISTINCT` |
| Concurrent build | ✓ `CONCURRENTLY` | ✓ online DDL | ✓ | ✓ `ONLINE` | ✓ `ONLINE` | ✗ | ✓ background | ✓ always online | ✓ |

## Sharding is not a dialect concern

There is no row in the table above for it, and that is the point. `shard.Set`
routes **executors**; it never looks at SQL, never rewrites a statement and
never asks which target it is talking to. A shard key becomes a parameter type
in generated code (`shard.Bound`) and nothing else — no DDL, no predicate, no
lowering pass.

So every back end supports it on the same terms, and the only per-dialect
requirement is the one ADR-0011 already makes: the adapter's pool must satisfy
`runtime.DB`, which means `StartTx` returning a `runtime.Tx`. `caduceusdrv`, `mydrv`,
`msdrv` and `sqldrv` all do, asserted at compile time in each.

**Tested on two.** The routing suite runs against two real PostgreSQL
databases and two real MySQL databases, because "dialect-independent" is a
claim about executors and one adapter cannot evidence it. Generation is
asserted for all four back ends.

The one thing a dialect *does* change is what a shard key column may be. A
shard key is `uuid`, text or an integer — the three shapes `shard.Key` holds —
so a target whose uuid is a `BINARY(16)` or a `RAW(16)` still works, because
storm routes on the Go value and never on the stored form.

## Lowering passes worth naming

**Array bind → arity bucketing.** Postgres binds a whole list to one placeholder
(`= ANY($1)`), so list length never changes the statement. Everywhere else the
list expands to `IN (?,?,?)` and **arity becomes part of the shape**. Left alone,
a 500-element list would mint 500 statements. So arity is bucketed to powers of
two (1, 2, 4, 8, 16, 32, …) and padded with repeats of the last value. Bounded
shape count, still one prepared statement per bucket. `storm lint` reports
bucket spread.

**No `RETURNING` → batched round trip.** On MySQL, `INSERT` plus
`LAST_INSERT_ID()` in one batch. This is exactly what the Unit of Work's deferred
value handles already exist for — the API in [[API]] §9 does not change shape,
only the number of statements underneath.

**Oracle's empty string is NULL.** A *semantic* difference, not a syntactic one:
`WHERE name = ''` can return different rows than on Postgres. Not emulatable.

Measured 2026-09-22 (`internal/oraclespike`), which moved this entry. It used to
say that declaring `oracle` made "any `Eq("")` or non-null-constrained text
column a declare-time error". **The `Eq("")` half is impossible**: the generated
query DSL's `Eq(v string)` binds a runtime value, so no build-time artefact
holds it. The column half is enough on its own — an empty string reaching a
`NOT NULL` column is ORA-01400, so the difference is silent in exactly one
place, the **nullable text column**, and refusing that makes `Eq("")` correctly
match nothing because nothing can be `''`. The expression DSL is the other way
round: `storm.Exprs{}.Eq(&m.Tag, "")` folds the literal into the schema at build
time, where it IS refusable.

**Oracle's work queue is a different statement.** `FETCH FIRST n ROWS ONLY … FOR
UPDATE SKIP LOCKED` is one statement everywhere else and is ORA-02014 here,
because `FETCH FIRST` is an inline view. `ROWNUM` replaces it — but `ROWNUM` is
applied before `ORDER BY`, so a bounded *ordered* locked fetch needs the order
in a subquery.

**Unquoted identifiers fold UP**, where PostgreSQL folds them down. storm quotes
what it writes, so generation is unaffected; `storm import` reads a catalogue
that shouts. And an unquoted name may not START with an underscore — `_storm_k`
is ORA-00911 — so every internal alias storm invents is quoted too. No other
target cares about either.

**Oracle's JSON path must be a literal.** `JSON_EXISTS(doc, '$.' || k)` is
ORA-00907, and nothing enumerates a document's keys, so the key-presence
operators (`?|`, `?&`) are refused. SQL Server can answer the first through
OPENJSON; Oracle answers neither.

**The row constructor works for inequality**, which SQL Server's does not — so
keyset pagination needs no expansion here. Measured by counting rows rather than
by checking that the statement parses.

**There is no shared ROW lock**, and a locked read may not be CAPPED:
`FETCH FIRST … FOR UPDATE` is ORA-02014, because `FETCH FIRST` is an inline
view. That is the work-queue shape, and it is one statement on all three other
targets. `ROWNUM` parses and is assigned *before* `ORDER BY`, so it would claim
n arbitrary rows rather than the n oldest — a different question with the same
API, which is why storm refuses rather than substitutes.

**Oracle has no native `BOOLEAN`** before 23c → `NUMBER(1)` plus a `CHECK`
constraint, generated from one `s.Bool(...)` declaration. On 23c, which is what
Oracle Free ships, it does — so this lowering may never be needed.

**SQL Server `OFFSET/FETCH` requires `ORDER BY`** → a `.Limit()` without
`.OrderBy()` is a generation error on that target, not a silently different
result set.

## Oracle: what works today

M11 **runs**. The whole stack is gated against Oracle Free by
`internal/oraclespike`: the DDL applies, every statement the lowering produces
executes, and a GENERATED PACKAGE inserts, selects, pages and enforces its
soft-delete unique through a real driver.

| command | Oracle |
|---|---|
| `storm ddl -dialect oracle` | works |
| `storm portable oracle` | works |
| `storm generate -dialect oracle` | **works** |
| `storm import -dialect oracle` | **works** — `schema/oracle`, round-tripped against a live server |
| `storm diff` / `storm verify` | **work** — migrate's Oracle half |
| `storm verify -pending` | refuses — see below |
| `storm explain` / `storm watch` | refuse — no Oracle plan reader |
| `storm.SQL` / `storm.SQLExec` | **validated** (v2.2.0) — see below |

### `storm.SQL` is checked by running it

Oracle has no descriptor a `database/sql` driver exposes, so
`tool/rawprobe` runs each declared statement inside a transaction that is
rolled back, every bind NULL (then zero, when NULL is refused), and reads the
result columns off the rows. go-ora does not report a bind count either, so
the count is found by asking: a run one bind short is `ORA-01008`, and the
first run that is not is the count, recorded with
`storm.RegisterStatementArgs` as MySQL's is.

What go-ora reports is thinner than any other target. An expression, an
unconstrained `NUMBER` and a `BOOLEAN` all read as `NUMBER(38,255)`, and a
`NUMBER(19)` is every integer width at once, so a column names the KINDS it
can faithfully land in and the row field picks among them, as on SQLite. A
field outside that set is refused naming Oracle's type (`VARCHAR2`, `CLOB`,
`NUMBER(12,2)`), not the driver's.

`-raw-schema model` applies the model to a scratch USER,
`STORM_SQLCHECK_<pid>`, with `CURRENT_SCHEMA` pointed at it, and drops it with
`CASCADE` afterwards: Oracle's DDL commits as it runs, so a transaction cannot
be the scratch namespace. That needs `CREATE USER`, `DROP USER` and
`CREATE ANY TABLE`. An application account without them checks with
`-raw-schema live`, against its own schema as it is; nothing a statement does
there survives the rollback.

### It reads a different side of the port

This is the only target whose generated package scans **decoded values** rather
than wire bytes. It reads `runtime.ValueRows` — `runtime.Rows` plus `Values` —
and asks for it once per query, through `runtime.AsValueRows`; every other
target reads `Rows` as the port hands them over. Which one is chosen at
GENERATE time, the same rule every other dialect decision follows, and an
Executor that hands an Oracle package byte rows gets `runtime.ErrByteRows`
rather than a scan of nil.

The reason is that a `database/sql` driver decodes before storm can see the
wire. `runtime/sqldrv` adapts any of them; `runtime/valdec` is the decoder
family that reads what they hand over. **The consequence is wider than Oracle:
any `database/sql` driver satisfies storm's Executor port now.**

**It is the slow path and says so.** storm's own clients cost at most 0.09
allocations per row; go-ora costs 26.3, and `database/sql` accounts for 0.2 of
that. `CopyFrom` is emulated one INSERT per row and `Batch` is N round trips,
both documented rather than silently degraded.

What makes it LOSSLESS is a measurement: every Oracle NUMBER arrives as an exact
decimal **string**, including 2^53+1 and a 34-significant-digit value. A float64
would have rounded both, so `valdec` refuses a float for an exact numeric — the
precision is already gone by then and the error is the only place to say so.

### The catalogue reads differently too

`schema/oracle` is the only introspector that reads the port's **value** side,
and the only one that **folds case**. Oracle stores an identifier as it was
created and folds an unquoted one UP, so a database storm did not create says
`USERS`. PostgreSQL folds down and SQL Server preserves; Oracle is the only one
where the ordinary case is shouting. A name that is ALL UPPERCASE is lowered and
one with any lowercase is left alone — the second can only have come from a
quoted identifier, which is what storm itself writes.

Expressions are **not** folded. A CHECK's text and a function-based index's key
are SQL, and lowering them would change what they mean: `'PAID'` is not
`'paid'`.

And the **driver is yours**. storm reaches Oracle through `database/sql`, which
resolves a driver by name from a global registry something has to have written
to — a prebuilt `storm` binary cannot link every one. `storm` run without a
hand-written bootstrap adds the import itself; a hand-written `tool.Main` is
told which import to add, in the error.

### A third kind of scratch namespace

PostgreSQL normalises through a scratch SCHEMA and a `search_path`. SQL Server
through a scratch DATABASE, because it has no `search_path` and an unqualified
name resolves in the login's default schema. Oracle has neither problem and a
different one: **a schema IS a user**, so a scratch namespace would mean
`CREATE USER` — a server-wide object needing DBA rights an application's account
will not have.

So it is a per-process **name prefix** in the connected user's own schema. The
cheapest of the three and the only one needing no privilege the application
lacks — and the reason `verify -pending` refuses: replaying arbitrary migration
files into a prefix would apply them under their real names, which is not a
scratch at all.

It also surfaced the first target where **a constraint name is schema-scoped
rather than table-scoped**. Prefixing the table is not enough: a scratch
`sn_123_mig_orgs` still carries a unique called `uq_mig_orgs_name`, which is the
live table's, and that is ORA-02264.

### Three things about this target that no other has

**Keys are client-side**, as on MySQL, for a different reason. Oracle has
`RETURNING … INTO`, and the `INTO` binds OUTPUT parameters — `runtime.Executor`
has nowhere to put one. `SYS_GUID()` is not a uuid at all (host-and-sequence
derived), so borrowing it would put a guessable, unsorted value where the model
asked for random or time-ordered.

**Recursion needs no path column.** `CYCLE key SET flag TO 'Y'` detects a
repeated key server-side, so where PostgreSQL carries an array, MySQL a
`CHAR(4000)` that can truncate and SQL Server an `NVARCHAR(MAX)` the anchor must
CAST, this back end carries nothing.

**A `[16]byte` argument is a bulk-insert request** to go-ora, which answers any
insert carrying one with "to activate bulk insert/merge all parameters should be
arrays". `runtime/sqldrv` converts it to a `[]byte`, which `database/sql`
required anyway.

## SQLite: what works today

SQLite is the fifth SQL target, and the one that needs no server. It runs
through `database/sql` like Oracle, so it reads the value side of the port
(`runtime/valdec`), and storm's root module imports no driver: the adopter
picks one. Everything is written and tested against
[modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite), a pure-Go
translation of SQLite, so a build needs no C toolchain and cross-compiles
like any Go program. `internal/sqlitecheck` gates the whole stack against it
on every push: generated packages run their CRUD, relation, soft-delete and
bulk-load tests against a real database, every kind of schema change is
migrated and re-diffed, and the CLI migrates a file end to end.

| command | SQLite |
|---|---|
| `storm ddl -dialect sqlite` | works |
| `storm portable sqlite` | works |
| `storm generate -dialect sqlite` | works |
| `storm import -dialect sqlite -dsn app.db` | works: `schema/sqlite` reads `sqlite_schema` and the pragmas |
| `storm diff` / `storm verify` | work: `-dsn` is the database file's path |
| `storm verify -pending` | works: the migrations replay into an in-memory database |
| `storm explain` / `storm watch` | refuse: no SQLite plan reader yet |
| `storm.SQL` / `storm.SQLExec` | validated (v2.2.0): see below |

At run time, open the database with `sqlitedrv.DSN(path)` and hand
`sqlitedrv.NewPool(db)` to the generated package:

```go
import (
    "database/sql"

    "github.com/gsoultan/storm/v2/runtime/sqlitedrv"
    _ "modernc.org/sqlite"
)

db, err := sql.Open(sqlitedrv.DriverName, sqlitedrv.DSN("app.db"))
pool := sqlitedrv.NewPool(db)
```

The DSN matters. It turns on foreign key enforcement (SQLite's default is
off), makes `LIKE` case-sensitive as it is on PostgreSQL, sets a busy timeout,
starts every transaction with `BEGIN IMMEDIATE` so two writers queue instead
of deadlocking, and puts a file database in WAL mode.

`storm.SQL` declarations are checked by the driver the program links. With
`-raw-schema model` (the default) the model is built in an in-memory
database; with `-raw-schema live -dsn app.db`, against a temporary COPY of the
file and its WAL, so nothing a statement does reaches the original. Each
statement runs inside a rolled-back transaction with every parameter NULL,
because SQLite reports a column's declared type only from a statement that
has stepped. The parameter count is found the same way, since
modernc.org/sqlite does not report it, and is recorded with
`storm.RegisterStatementArgs`. Types are storage classes, so a column names
the kinds its affinity can hold and the row field picks among them: an
`INTEGER` reads into any integer width or a `bool`, and an expression, which
SQLite never types, takes whatever its field asks for.

### What differs, and why

- **Lists bind as one JSON array.** SQLite has no array type, so
  `WHERE id IN (…)` binds the whole list as one argument and unpacks it with
  `json_each`. One statement serves every list length, as `= ANY($1)` does on
  PostgreSQL.
- **Storage is by affinity.** A timestamp is fixed-width UTC text, so it sorts
  and compares correctly. A uuid is a 16-byte blob. JSON is `TEXT` with a
  `json_valid` check. An exact numeric is limited to 15 significant digits,
  because SQLite stores a `NUMERIC` as a 64-bit float or integer. A wider
  `numeric(p, s)` is refused at generate time instead of being rounded
  without warning.
- **JSON containment is exact to depth 3.** `Contains` on a document compares
  object keys and array members three levels deep in the pattern. Below that,
  two containers must be equal as minified text. So a query never returns a
  row PostgreSQL would exclude, but it can return fewer. A scalar is compared
  as JSON text, so `1` and `1.0` are different values here.
- **A time of day is in the range 00:00 to 24:00.** MySQL's negative or
  over-24-hour durations do not port.
- **No row locks.** SQLite runs one writer at a time. `ForUpdate` and the
  other lock modes are generated, but they add nothing to the statement: the
  lock is the database's write lock, held from `BEGIN` to `COMMIT`. The DSN's
  `BEGIN IMMEDIATE` takes it when the transaction starts.
- **No `LATERAL`, no `DISTINCT ON`, no data-modifying `WITH`.** The per-parent
  top-N load uses a window function, and the methods that need the other two
  are not generated, as on MySQL.
- **Keys are generated by storm.** SQLite has no uuid function, so storm
  makes a version 7 uuid on the client. An identity or serial column is an
  `INTEGER PRIMARY KEY AUTOINCREMENT`, which is SQLite's rowid.

### Migrations rebuild tables

SQLite's `ALTER TABLE` can only rename a table or a column, add a column
(with limits), and drop a column (with more limits). Indexes are created and
dropped as usual. Every other change rebuilds the table: create it again under
a temporary name, copy the rows, drop the old table, rename the new one, and
recreate its indexes. This includes a column's type, nullability or default,
and a table's key, uniques, checks or foreign keys. It also includes an
identity and a generated expression. All changes to one table are merged
into ONE rebuild. A renamed column is renamed first, and a tightened column's
NULLs are filled first, so the copy keeps every row.

The destructive guard still works step by step. A dropped column stays in the
plan as a comment with its reason in front of the rebuild that removes it, so
`AllowDestructive` and `Accept` see the same steps they would on PostgreSQL.

A rebuild must run with foreign key enforcement OFF. If enforcement is on,
dropping the old table deletes its children's rows through `ON DELETE
CASCADE`. So:

- `migrate.AutoSQLite` (or `AutoSQLiteDB`, given a `*sql.DB`) turns
  enforcement off and takes the write lock with `BEGIN IMMEDIATE`. It then
  applies the plan and runs `PRAGMA foreign_key_check`. It rolls back if any
  key points at nothing, and turns enforcement back on after the commit. It
  needs ONE connection that is not inside a transaction.
- A migration FILE written by `storm diff` carries the same steps around its
  body. Run it as one session, OUTSIDE a transaction, because `PRAGMA
  foreign_keys` does nothing inside one.

## MongoDB is a back end, not a dialect

> **Built, unreleased.** `storm generate -dialect mongo` writes a table package
> per model, `storm ddl -dialect mongo` prints the collections' validators and
> indexes as commands, and `storm portable mongo` lists what does not port.
> `runtime/mgdrv` is a stdlib-only client — OP_MSG, SCRAM-SHA-256, TLS, a
> bounded pool, transactions — and `runtime/bsondec` is the fifth decoder
> family. Gated against MongoDB 7 in CI (`scripts/check/mongo.sh`), and
> `examples/library` is the generated package running end to end.

This is the honest part.

storm's IR is a **logical query plan**, not a SQL AST, and this is the target
that collects on it. The SQL back ends lower the plan to SQL text; this one
lowers it to a **command document** — JSON with numbered holes, `{"$arg":1}`
— that `compile/mongo` writes at generate time and `runtime/mgdrv` compiles to
BSON once per distinct text. The runtime executes an opaque compiled artifact
and does not care which.

What is SHARED is the plan, not the text: the token stream a predicate is
built as, the shape cache keyed on it, the Row type, and the method names. A
group is open, members, separator, close on both — `(a AND b)` there,
`{"$and":[a,b]}` here — so `runtime/mgsplice` is `runtime.SpliceTree`'s walk
with other punctuation. `codegen/mongo` is a generator of its own rather than a
flag on `codegen`, because `codegen`'s lowering struct is SQL punctuation from
end to end, and a document back end that borrowed it would be the "teach the
SQL emitter to print pipelines" framing ADR-0004 rejected.

### What maps, and how

| Construct | SQL targets | MongoDB | Why |
|---|---|---|---|
| primary key | a column | **`_id`** | The index every collection already has. A second unique index on an `id` field would double the write cost of every insert |
| composite primary key | several columns | **`_id` as a subdocument** of the key's columns, in key order, plus a `<table>_pkey` index on `_id.<col>…` | Equality on the whole key is one comparison on the `_id` index. That index orders whole keys, so it cannot answer a query on the leading column the way a SQL key's index does; the second index can, at the cost of one more index on every write. A key column is read and filtered as `_id.<col>`, and the Row is the same as on SQL |
| composite foreign key | a constraint | **`t.ForeignKey(...).References(...).OnDocument(storm.Reference())`** | The fields are stored as they are and nothing is enforced, as for a single-column reference |
| arrays (`text[]`, `int4[]`, `uuid[]`, …) | an array column | a **BSON array**, `items` typed by the validator | `Contains` is `$all` (and an empty list is "every array", as `@>` is), `ContainedBy` is "no element outside the list" with an explicit array-type test so a NULL column stays out, `Overlaps` is `$in`. There is no `Eq` and no ordering: MongoDB matches equality element-wise and orders an array by its least element, and neither is what SQL means. A NULL element cannot be read into a Go slice and is an error. GIN becomes a plain index, which is multikey |
| `json` / `jsonb` | a json column | the **BSON value its text denotes** — a document, an array, a string, a number | Stored as text, nothing inside would be queryable as what it is. `Contains` is translated path by path, with a type test beside each scalar so `{"a":["x"]}` does not contain `{"a":"x"}` and an array of objects is not an object, which is PostgreSQL's answer and not MongoDB's. `HasAnyKey`/`HasAllKeys` read a key on an object and an element of an array, as `?` does. A key that cannot be a field path (empty, `$`-prefixed, dotted) is an error, never a filter that matches something else. `ContainedBy` and `TextLikeAny` are not generated — no filter says either. A number comes back as the type it was stored as: an integer as digits, a double in Go's shortest form. GIN becomes a **wildcard index** on `<col>.$**` |
| version column | `WHERE version = $n`, `version + 1` | the version in the `findAndModify` query, **`$add`** in the update | Same lock, same `runtime.ErrStaleWrite`, same missing `MutateKey` |
| `Inc` / `Add` / `IncWhen` | `n = n + 1`, `n + CASE WHEN g = $1 …` | an **aggregation-pipeline update**: `{"$add":["$n",…]}`, `$cond` over the document's own `g` | Every update is a pipeline (`[{"$set":{…}}]`) for this: the value read and the value written are one command. `$inc` would turn a NULL into 1 where SQL keeps it NULL. A bound value is wrapped in `$literal`, so a string that starts with `$` is a string, not a path |
| `ON DELETE CASCADE` / `SET NULL` / `SET DEFAULT` / `RESTRICT` | the foreign key | **performed by the generated package** through `runtime/mgcascade`, inside a transaction it opens or joins | The plan — every collection that references this one, transitively, and what each declared — is written into the package at generate time. A delete reads the referenced values of the documents going, checks every `RESTRICT` first, then cascades, nulls or defaults the children, then deletes. A RESTRICT violation is `runtime.ErrForeignKeyViolation`. `NO ACTION`, the default, stays unenforced, and so does the insert side: a child naming a parent that does not exist is stored, because a check before the insert would race the delete it meant to stop. Handed something that is neither a pool nor a transaction, the steps run in order without one |
| `CHECK` | SQL text | the validator's **`$expr`**, beside its `$jsonSchema` | Comparisons, `AND`/`OR`/`NOT`, `IS [NOT] NULL`, `IN`, `BETWEEN`, `LIKE`, `+ - *`, `length`, `abs` and `coalesce` over the table's columns and literals. Every operator carries NULL through as SQL's UNKNOWN, and the check fails only on FALSE — MongoDB's own comparison orders null below every number and would refuse `NULL >= 0`. A violation is `runtime.ErrCheckViolation`. Measured on MongoDB 7 against SQL's answer, NULL and missing fields included |
| partial index | `WHERE` over SQL text | **`partialFilterExpression`** | Equality, `< <= > >=`, `IN`, `BETWEEN`, a boolean column or its `NOT`, `IS NULL` (`{f: null}`) and `IS NOT NULL` (a `$type` test, since `$exists` admits an explicit null), under `AND` and `OR`. A comparison never matches a missing field, which is SQL's NULL, so the documents indexed are the rows SQL's predicate is TRUE for |
| relation loading (plans) | `= ANY($1)` per relation | **`$in`** per relation, in the context package (`Options.Package`) | One round trip for the parents and one per relation, as on SQL — `$lookup` would make it one, but a `$lookup` over every parent cannot be capped per relation, and the cap is the point. A to-one relation loads into a **pointer**, nil when the key is NULL or names nothing: there is no foreign key, so a dangling reference is a state the data can be in, not a broken constraint. A to-many load at `ChildLimit` is `runtime.ErrChildLimit`, never a partial result |
| `storm.Embed()` | a child table with a foreign key | **an array in each parent document**, named after the child table; no collection | The child's package is parent-scoped: `Of`/`Load` read a parent's array, `Add` appends and reads the element back (server clock included), `Replace` and `Remove` address it by key — each one command against the parent. A missing parent on `Add` is `runtime.ErrForeignKeyViolation` and a key the parent already holds `runtime.ErrUniqueViolation`, the errors SQL's constraints give. The elements are validated by the parent's `$jsonSchema` (`items`) and indexed by multikey indexes on `<child>.<field>`; they do not store the reference, which is the parent's `_id`. Deleting the parent deletes them, which is the `ON DELETE CASCADE` the model must declare. A plan loads them with one `$in` on the parents |
| projection | a narrower `SELECT` list | a narrower **`projection`** document | `All<Name>`/`One<Name>` take the query as it stands — filter, sort, paging — and decode only the declared fields into `<Name>Row` |
| declared aggregation | `GROUP BY` | **`$group`** over the call-site filter, then `$project`, a sort and the page | Grouping by columns; `count(*)`, `count(col)` (a `$sum` of a non-null test), `count(DISTINCT col)` (a set, its NULL dropped), `sum`, `avg`, `min`, `max` over columns. A sum or average over no values is NULL where `$sum` says 0; an `int8` sum is summed as Decimal128, as PostgreSQL's is numeric; an average of integers or numerics is a decimal sum over the count, rounded half away from zero to six places where `$round` rounds half to even; a missing field and a null are one group; NULL sorts last ascending and first descending, by a flag in front of each sort key; the default order is the grouping columns, and they break ties under a declared one. With no grouping columns there is one row over no documents — the counts 0, the rest NULL — where `$group` returns none. `Order()` on the query is refused: the rows are groups. Text groups sort by bytes, as `Order` does on a find |
| declared join | `JOIN … ON a = b` | a **`$lookup`** per table, then `$unwind` (keeping the row for a LEFT join) | Equality joins only, the ON columns of one kind. Each `$lookup` is the pipeline form with a `$ne: null` guard on the key, because `localField`/`foreignField` would join a NULL key to every document whose field is null or missing, and SQL joins it to nothing. A soft-deleted table joins only its live documents, as `liveIn` does on SQL. The declared `WHERE` is a `$match` after the lookups, the declared order sorts NULLs where SQL does, and `Limit`/`Offset` page the joined rows; call-site predicates filter the declaring collection first. `Order()` is refused, as on SQL |
| declared union | `UNION [ALL]` | the first branch's collection, each further branch a **`$unionWith`**, `DISTINCT` a `$group` over every column | Each branch is projected to the shared columns with a missing field read as null, so rows from different collections are one shape and DISTINCT groups a NULL with a NULL. Parameters are holes in the one command; the order is over the merged rows, NULLs where SQL puts them unless `NullsFirst` says; `n` caps the merge. Generated into the context package (`Options.Package`), as on SQL |
| soft delete | `deleted_at IS NULL` ANDed in front | **`{"$and":[{"deleted_at":null}, <filter>]}`** in front of every read and write | `Delete` marks with `$$NOW` (the server's clock), `HardDelete` removes, `Restore` clears, `WithDeleted` widens a read when the model said `ReadsDeleted`, and `UpdateAll`/`DeleteAll` refuse it. A live document stores the field as an explicit null |
| live-scoped UNIQUE | a partial index `WHERE deleted_at IS NULL` | `partialFilterExpression: {"deleted_at": null}` | Equality to null in a partial filter covers both a null and an absent field (measured on MongoDB 7), so a returning user can sign up again and two live users still cannot share an address |
| uuid key | server default, or client v7 | generated **client-side** — v4 for `gen_random_uuid()`, v7 for `uuidv7()` | No generator a write can call; the version the model asked for is the one it gets |
| `now()` default | server default | **`$currentDate`** | Still the SERVER's clock. A client `time.Now()` would make rows written seconds apart land out of order on a skewed host |
| `Insert` read-back | `RETURNING` | **`findAndModify` + upsert** against a filter that matches nothing | `{"_id": k, "$nor": [{}]}` matches no document, so the upsert path INSERTS — failing with a duplicate key if `k` exists, never overwriting — and returns the stored document, defaults included. One round trip, as `RETURNING` is |
| `Update` read-back | `RETURNING` | `findAndModify` with `new: true` | No match is no row, which is `runtime.ErrNoRow` |
| `NOT NULL`, column types, enums, `varchar(n)` | the column | a **`$jsonSchema` validator**, `strict`/`error` | Without one a collection accepts any document, and a scanner would meet a string where it expects a long. A violation is `runtime.ErrCheckViolation` (the server does not say which field) |
| nullable UNIQUE | many NULL rows | **translated** to a `partialFilterExpression` on `$type` | MongoDB indexes a missing field as null and admits ONE such document. Requiring every nullable key field to hold a value indexes exactly the rows PostgreSQL's UNIQUE constrains — SQL Server's translation, for the same reason. `NULLS NOT DISTINCT` is the plain form |
| invisible index | MySQL `INVISIBLE` | `hidden: true` | Same purpose: maintained, unused, so a drop can be rehearsed |
| `In` / `NotIn` | `= ANY($1)` | `$in` / `$nin` with ONE bound array | The command does not depend on list length, as on PostgreSQL |
| `NotEq` | `<>` | **`$nin: [v, null]`** | SQL's `<>` is UNKNOWN for a NULL, so the row is not returned; MongoDB's `$ne` matches a missing field. Lowered to SQL's answer. `NotIn` adds `$ne: null` for the same reason |
| `IsNull` | `IS NULL` | `{f: null}` | Matches null OR absent. A document store has no column a row can lack, so absence is how NULL is stored |
| `HasPrefix` / `HasSuffix` / `Contains` | `LIKE` over escaped text | `$regex` over **escaped** text | The caller's `.*` matches those two characters. A prefix is anchored, which is the form an index answers |
| `Like` / `ILike` | `LIKE` / `ILIKE` | an anchored `$regex`, `$options: "i"` | `%` and `_` translated, everything else literal |
| keyed upsert, `ON CONFLICT` | per unique index | **not generated yet** | `update` with `upsert: true` keyed on a unique field is the lowering; it waits on the same "every unique index is a target" surface the SQL packages have |
| `InsertAll` | `COPY` | the `insert` command, 1,000 documents per round trip | Not a separate wire path, and `runtime/mgdrv`'s package comment says so |
| `Batch` | one round trip | **one round trip per statement** | OP_MSG has no pipelining a client can rely on for acknowledged writes; emulated and documented, as the port requires |
| transactions | `BEGIN` | a session's next transaction number, started by its first statement | A pinned connection owns one session, so no session is ever started or ended. A standalone server refuses — a replica set or a mongos is required |
| unique violation | `23505` etc. | `11000` → `runtime.ErrUniqueViolation`, with the index's name | The same typed error, so a handler is written once. A write conflict or a `TransientTransactionError` is `runtime.Retryable` |
| timestamps | microseconds | **milliseconds** | BSON's datetime. A value written and read back is truncated to the millisecond |
| `date` | a date | a datetime at midnight UTC | One temporal type; a zone would move the day |
| `numeric(p,s)` | `numeric` | **Decimal128** | Exact, and keeps its scale — `1.50` stays `1.50`. Past 18 digits is refused on read, as everywhere |
| ascending sort | NULLs last | **NULLs first** | MongoDB's fixed placement. Said on `Asc` in the generated comment; translating it would need a computed sort key and lose the index |

### What does not port, and is refused at generate time

`storm portable mongo` prints every one, with the line it was declared on.
Most are SQL TEXT a document store cannot evaluate; the rest are guarantees it
cannot make, or shapes this back end does not generate yet.

- **A reference with no `OnDocument`.** `t.Col(&b.Author).OnDocument(storm.Reference())`
  is required for every reference (ADR-0004): embed-versus-reference is a
  modelling decision, and silence never becomes a guess. It changes nothing on
  a SQL target. `storm.Reference()` keeps the key and enforces nothing
  beyond the `ON DELETE` actions storm performs; `storm.Embed()` stores the
  row inside its parent's document.
- **An embedded table that is more than an array of its parent's**: a
  nullable reference, one that is not `ON DELETE CASCADE` or not to the
  parent's key, a composite or bytea key, a second parent or any other
  reference, embedding in an embedded table, anything referencing it, soft
  delete, versions, guarded increments, `UNIQUE` and `CHECK` (MongoDB's unique
  index does not see within one array), and plans that start from it or go
  through it.
- **`ON UPDATE` actions on a reference to anything but the parent's primary
  key.** A key never changes here (`_id` is immutable), so `ON UPDATE` on one
  is accepted and means nothing; on another column it would need storm to
  rewrite every child on every update, and it does not. `SET DEFAULT` to a
  generated uuid is refused too: each child would need its own.
- Identity and serial keys (no sequence; a counter document is a race),
  generated columns, `EXCLUDE` constraints, partitioning, and defaults that
  are SQL expressions rather than `now()`/`CURRENT_TIMESTAMP`, a uuid
  generator, or a literal (a number, a string, a boolean, a PostgreSQL array
  literal of unquoted text, integers or booleans, or a JSON text for a json
  column — parenthesised or cast to its own type, as the catalogue prints it).
- **`CHECK` constraints outside the translated subset** (`compile/mgexpr`'s
  package comment has it): any other function, division (SQL's integer
  division truncates), ordering text or an enum, comparing values of two
  kinds (a timestamp with a string SQL would cast), a cast of a column, and a
  decimal against a fraction or a float. The refusal names the construct.
- **Types**: arrays of json, numeric or bytea, ranges, network types,
  `interval`, `time`, `tsvector`, `hstore`.
- **Indexes**: partial over a predicate `partialFilterExpression` cannot state
  — a negation, `<>`, a comparison between columns, arithmetic, a function,
  `LIKE` (soft delete's own is translated, and so is the subset below),
  expression keys, methods other than B-tree (GIN on one array or json column
  is translated), `INCLUDE`, storage parameters, operator classes, collations,
  prefix lengths, explicit NULL placement, and a UNIQUE over an array or json
  column — MongoDB's constrains each element, not the value.
- **Aggregations outside the `$group` subset**: grouping sets, `HAVING`,
  `FILTER`, windows, `GROUPING()`, arithmetic over aggregates, grouping by or
  aggregating an expression, an array or a json column, a join, a declared
  `WHERE`, parameters, `DISTINCT` other than in `count`, and `min`/`max` of
  text (PostgreSQL orders it by collation, MongoDB by bytes) or an enum
  (PostgreSQL orders it by declaration).
- **Joins and unions outside the lowered subset**: a join that is not an
  equality of columns of one kind, a CTE, a join over json array elements or
  to an embedded table, an output or an order that is an expression, and a
  declared predicate (a join's `WHERE`, a union branch's) other than columns
  compared with a literal or a parameter under `AND`/`OR`, `IS [NOT] NULL`
  included. `NOT` is refused for the reason it is on the query: `$nor`
  matches a NULL. So is ordering text or an enum, a decimal against a float
  literal, and a numeric or timestamp literal in a filter (the command text
  cannot carry one; a parameter can).
- **Not generated yet**: plans over a many-to-many or a composite key,
  `ChildTop`/`After` on a plan, keyset `After`, row locks, `Not`/`NotAny`, existence probes,
  set-based write shapes, sharding, and many-to-many join tables. **`Not` is
  deliberately absent rather than pending**: `$nor` matches a document whose
  field is null where SQL's `NOT` over the same comparison is UNKNOWN, so a
  negation would return rows the SQL targets do not.
- **Functions, views and triggers**, and `storm.SQL` — there is no SQL.
- **`storm diff`, `verify`, `explain`, `import`, `watch`** have no MongoDB form.
  There is no catalogue to diff against beyond the validator, and `import` is
  impossible in principle (ADR-0001): a document store has no schema to read.

The consequence worth stating plainly has not changed: **do not expect one
model to run unchanged on PostgreSQL and MongoDB and be well-designed on
both.** `examples/library` is a model that does, and it is small on purpose.
storm's contribution is making the difference visible at build time — every
item above is a sentence from `storm portable mongo`, not a surprise in
production.

## Sequencing

Ordered by **distance from Postgres**, because each step stresses a different
part of the seam. Nothing here starts before v1 ships on Postgres.

This ladder was written before any of it shipped, and reality compressed the
first two rungs: MySQL and MariaDB landed INSIDE v1.0.0 rather than after it,
so SQL Server is v1.1 and not v1.2. The rungs are left in the order they were
planned, with what actually happened beside them, because the interesting thing
about a plan is where it was wrong.

| Ver | Target | Shipped | What it proves |
|---|---|---|---|
| v1.0 | Postgres | **v1.0.0** | the thesis |
| v1.1 | MySQL 8 + MariaDB | **v1.0.0** | placeholder style, no `RETURNING`, arity bucketing, `ON DUPLICATE KEY`. Close enough to be tractable, different enough to prove the seam is real |
| v1.2 | SQL Server | **v1.1.0** | `OUTPUT`, `MERGE`, `[ ]` quoting, `@p1`, `ORDER BY`-required paging, TVP bulk |
| v1.3 | Oracle | — | the hardest SQL target — empty-string-is-NULL is *semantic*, plus `NUMBER` mapping, identifier limits, upper-case folding |
| v2.0 | MongoDB | **unreleased** | the back-end seam, not the dialect seam |

**Gate before v1.1:** the Postgres back end must have zero dialect conditionals
outside `compile/`, proven by `scripts/check/import-boundary.sh`. If the seam
leaked while nobody was testing it, fix that before adding a second target.

**Gate before v2.0:** Oracle must ship first. Oracle already stresses semantic
divergence and capability gating; if the capability model cannot carry Oracle,
it certainly cannot carry a document store.

*Met in substance, 2026-11-02.* What the gate protected against was the
capability model failing on Oracle; `internal/oraclespike` measured that it
does not (PLAN.md, M11), and Oracle generates — experimentally — through
`runtime/sqldrv`. MongoDB is a back end rather than a dialect, so it is not
waiting on Oracle's native client either: none of its code touches the SQL
seam.
