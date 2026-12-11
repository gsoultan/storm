// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package migrate

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/gsoultan/caduceus"
	"github.com/gsoultan/storm/v2/compile/pgddl"
	"github.com/gsoultan/storm/v2/runtime/caduceusdrv"
	"github.com/gsoultan/storm/v2/schema"
)

// Auto is the one path where storm applies DDL, and it is the exception ADR-0001
// did not have: the ADR banned runtime DDL to stop a schema changing silently,
// by a library, on a live database. That is a statement about the DANGER, not
// about the convenience. Auto keeps the convenience and answers the danger:
//
//   - it applies nothing unless you call it — there is no init(), no hook, and
//     no code path a query can reach;
//   - it refuses any plan that can lose data unless AllowDestructive says
//     otherwise, and refuses the WHOLE plan rather than the destructive steps,
//     because a half-applied schema is worse than an unapplied one;
//   - it takes a session advisory lock first, so twenty replicas starting
//     together apply the migration once;
//   - it computes the plan AFTER taking that lock, so the replicas that waited
//     re-diff against the winner's work and find nothing left to do;
//   - it bounds how long a step waits for its lock, because the outage an
//     ALTER TABLE causes is the WAIT, not the change — while it queues for its
//     ACCESS EXCLUSIVE lock, every query that arrives after it queues too; and
//   - it puts every transactional step in ONE transaction, which PostgreSQL
//     supports for DDL, so a failure half way leaves the schema where it began.
//
// `storm diff` is still the reviewed path and still the right one for a
// production database with data in it. Auto is for the schemas whose cost of
// being wrong is low: tests, local development, ephemeral environments, CI,
// and single-instance deployments.

// Default bounds for Auto. LockTimeout is deliberately short and
// StatementTimeout is deliberately absent: waiting for a lock blocks OTHER
// sessions, so it must be bounded, while a long-running rewrite only costs the
// migration itself, and cutting one off mid-way helps nobody.
const (
	DefaultLockTimeout = 3 * time.Second
	DefaultLockWait    = 30 * time.Second
)

// ErrLockBusy means another process held the migration lock for the whole of
// LockWait. Nothing was applied.
var ErrLockBusy = errors.New("another process is holding the storm migration lock")

// ErrCockroach is Auto refusing a CockroachDB server. Its advisory lock is a
// no-op, so concurrent appliers would not be serialised, and its catalogue is
// an emulation storm's introspection does not read. Apply the DDL from
// `storm ddl -dialect cockroach` with a migration tool instead.
var ErrCockroach = errors.New("migrate: Auto is PostgreSQL's and refuses CockroachDB — its " +
	"pg_advisory_lock does nothing, so concurrent appliers would not be serialised; apply " +
	"`storm ddl -dialect cockroach` with a migration tool instead")

// AutoOptions configures Auto. The zero value is the safe one: namespace
// "public", no destructive steps, no concurrent index builds, default bounds.
type AutoOptions struct {
	// Schema is the namespace to bring up to date. Empty means "public".
	// It is created if it does not exist.
	Schema string

	// AllowDestructive permits steps that can lose data — dropping an object,
	// narrowing a type, adding a NOT NULL column with no default. Without it
	// Auto returns *DestructiveError and applies nothing at all.
	AllowDestructive bool

	// Accept, if set, lets through each destructive step it returns true
	// for, as AllowDestructive does every one: a model whose reviewed plan
	// replaces indexes, say, can accept the steps whose Object is
	// ObjectIndex and still have a dropped column refused. Auto refuses the
	// plan while any destructive step is left that Accept turned down.
	Accept func(Change) bool

	// Concurrently builds and drops indexes on tables that already exist with
	// CREATE/DROP INDEX CONCURRENTLY, which does not block the table's writers.
	// Those steps cannot share the transaction, so they run after it, one at a
	// time, and a failure there leaves the transactional steps applied.
	//
	// It also adds a foreign key or check to an existing table NOT VALID, and
	// validates it after the main transaction commits, each validation in a
	// transaction of its own: see Plan.Concurrently. A validation that fails
	// leaves its constraint NOT VALID — enforced for new rows — and the next
	// call's plan is that validation again.
	Concurrently bool

	// DeclaredOnly leaves alone every table the model does not declare, as
	// Options.DeclaredOnly does: such a table is not a step, destructive or
	// otherwise.
	DeclaredOnly bool

	// LockTimeout bounds how long any one step waits for a lock it needs.
	// Zero means DefaultLockTimeout; negative means no bound (PostgreSQL's own
	// default, which is to wait forever).
	LockTimeout time.Duration

	// LockWait bounds how long Auto waits for the advisory lock that serialises
	// migrating processes. Zero means DefaultLockWait; negative means do not
	// wait at all — return ErrLockBusy the moment the lock is held elsewhere.
	LockWait time.Duration

	// Logf, if set, is called once per applied step and once for the decisions
	// worth a line in a startup log.
	Logf func(format string, args ...any)
}

func (o AutoOptions) namespace() string {
	if o.Schema == "" {
		return "public"
	}
	return o.Schema
}

func (o AutoOptions) lockTimeout() time.Duration {
	if o.LockTimeout == 0 {
		return DefaultLockTimeout
	}
	return o.LockTimeout
}

func (o AutoOptions) lockWait() time.Duration {
	if o.LockWait == 0 {
		return DefaultLockWait
	}
	return o.LockWait
}

func (o AutoOptions) logf(format string, args ...any) {
	if o.Logf != nil {
		o.Logf(format, args...)
	}
}

// Result reports what Auto did.
type Result struct {
	// Applied is every step that ran, in the order it ran.
	Applied []Change
	// Waited is how long Auto spent waiting for the advisory lock.
	Waited time.Duration
}

// Empty reports whether the database already matched the model.
func (r Result) Empty() bool { return len(r.Applied) == 0 }

// SQL renders the steps that ran, for a log line or a test.
func (r Result) SQL() string { return Plan{Changes: r.Applied}.SQL() }

// DestructiveError is returned when the plan contains a step that can lose data
// and AutoOptions.AllowDestructive is false. Nothing was applied.
type DestructiveError struct {
	// Plan is the whole plan, so the message can show a destructive step in the
	// company of the steps that would have preceded it.
	Plan Plan

	accept func(Change) bool // AutoOptions.Accept, which Destructive leaves out
}

func (e *DestructiveError) Error() string {
	steps := e.Destructive()
	var b strings.Builder
	fmt.Fprintf(&b, "automigrate refused: %d step(s) can lose data, and nothing was applied.\n", len(steps))
	b.WriteString("Read them, then either set AutoOptions.AllowDestructive or take the\n")
	b.WriteString("reviewed path with `storm diff`:\n\n")
	for _, c := range steps {
		fmt.Fprintf(&b, "  %s\n      %s\n", c.SQL, c.Why)
	}
	return b.String()
}

// Destructive lets errors.As callers reach the steps without parsing the
// text: the destructive steps AutoOptions.Accept did not accept.
func (e *DestructiveError) Destructive() []Change {
	var steps []Change
	for _, c := range e.Plan.Changes {
		if c.Destructive && (e.accept == nil || !e.accept(c)) {
			steps = append(steps, c)
		}
	}
	return steps
}

// Auto brings the connection's database up to date with `want`, and reports
// what it applied. See the commentary at the top of this file for the safety
// properties it holds and the ones it deliberately does not.
//
// The connection must be a single session for the whole call — the advisory
// lock that serialises migrating processes is session-scoped, so a pool would
// release it on the first Acquire that lands elsewhere. Pass a pool to AutoPool
// instead and it will pin one for you.
//
// Auto restores search_path and lock_timeout before returning: applying a
// migration is not observable in the session afterwards.
//
// The connecting role needs CREATE on the database, not just on the target
// namespace. Diffing runs the model through PostgreSQL first — a scratch schema
// created, read back and dropped — because the server rewrites every expression
// it stores and only catalog form compares against catalog form. See the
// commentary in normalize.go.
func Auto(ctx context.Context, c *caduceus.Conn, want *schema.Schema, o AutoOptions) (Result, error) {
	return auto(ctx, c, want, o, nil)
}

// auto is Auto. dirty, when set, is told when the session could not be put
// back as it came: the migration lock still held, or search_path or
// lock_timeout not restored. AutoPool closes such a connection rather than
// give it back to the pool, where the lock would make every later migration
// wait out LockWait and fail, and the settings would follow application
// queries.
func auto(ctx context.Context, c *caduceus.Conn, want *schema.Schema, o AutoOptions, dirty *bool) (Result, error) {
	ns := o.namespace()
	if err := validIdent(ns); err != nil {
		return Result{}, err
	}
	// What the model says for another dialect's sake cannot be expressed here,
	// and finding that out from a failed ALTER on a live database — after the
	// steps before it committed — is the wrong end of the process.
	if err := pgddl.Check(want); err != nil {
		return Result{}, err
	}
	// CockroachDB answers PostgreSQL's protocol, so nothing above would stop
	// Auto from running against it — and its pg_advisory_lock is accepted and
	// does nothing, so the one guarantee that makes concurrent replicas safe
	// would silently not exist. It announces itself at login.
	if v := c.Wire().ParameterStatus("crdb_version"); v != "" {
		return Result{}, ErrCockroach
	}

	// Preserve the caller's session settings: the same rule Normalize holds for
	// search_path, extended to lock_timeout because the concurrent steps have no
	// transaction to scope a SET LOCAL to and must set it on the session. The
	// connection AutoPool borrows goes back to the pool and serves application
	// queries for the rest of its life; it must go back as it came.
	var prevPath, prevLock string
	if err := c.QueryRow(ctx, "SHOW search_path").Scan(&prevPath); err != nil {
		return Result{}, fmt.Errorf("read search_path: %w", err)
	}
	if err := c.QueryRow(ctx, "SHOW lock_timeout").Scan(&prevLock); err != nil {
		return Result{}, fmt.Errorf("read lock_timeout: %w", err)
	}
	defer func() {
		// NOT ctx. Cleanup must not depend on the context that may be the very
		// reason we are unwinding: a cancelled ctx fails every Exec on this
		// connection, so the restore silently does nothing and — through
		// AutoPool — the connection rejoins the pool still carrying storm's
		// search_path. Cleanup gets its own deadline for the same reason.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_, pathErr := c.Exec(ctx, "SELECT set_config('search_path', $1, false)", prevPath)
		_, lockErr := c.Exec(ctx, "SELECT set_config('lock_timeout', $1, false)", prevLock)
		if (pathErr != nil || lockErr != nil) && dirty != nil {
			*dirty = true
		}
	}()

	waited, err := lock(ctx, c, ns, o)
	if err != nil {
		return Result{Waited: waited}, err
	}
	res := Result{Waited: waited}
	defer func() {
		// NOT ctx, for the reason above and one worse: an advisory lock is held
		// by the SESSION, and AutoPool's session goes back into the pool. A
		// cancelled migration that failed to unlock would leave every later
		// caller waiting out LockWait against a lock nothing is using.
		//
		// The common case saves itself — pgx closes a connection whose query
		// was cancelled mid-flight, and PostgreSQL drops session advisory locks
		// on disconnect. This is for the case that does not: a deadline that
		// expires BETWEEN statements fails the next Exec client-side, without
		// touching a connection that is still perfectly healthy and about to be
		// released back into the pool holding the lock.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if _, err := c.Exec(ctx, "SELECT pg_advisory_unlock($1)", advisoryKey(ns)); err != nil {
			o.logf("storm: releasing the migration lock failed (it is released on disconnect): %v", err)
			if dirty != nil {
				*dirty = true
			}
		}
	}()

	// Introspecting a namespace that does not exist reports an empty schema,
	// which would make the plan CREATE TABLE into nowhere. So it is created
	// first — and INSIDE the lock, which is not where it started out.
	//
	// CREATE SCHEMA IF NOT EXISTS is not atomic: it looks in the catalog and
	// then inserts, so two sessions arriving together both find it missing and
	// the loser fails on pg_namespace_nspname_index with a duplicate key. That
	// is not a hypothetical — it is what four processes starting at once did on
	// the first run of TestAuto_ConcurrentProcessesApplyOnce. "Idempotent" and
	// "safe to race" are different properties, and IF NOT EXISTS only claims
	// the first.
	if _, err := c.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+ns); err != nil {
		return res, fmt.Errorf("create schema %s: %w", ns, err)
	}

	// AFTER the lock. A replica that waited its turn must diff against what the
	// winner just applied, or it applies the same plan a second time — and
	// CREATE TABLE is not idempotent.
	plan, err := ForWith(ctx, c, ns, want, Options{Concurrently: o.Concurrently, DeclaredOnly: o.DeclaredOnly})
	if err != nil {
		return res, err
	}
	if plan.Empty() {
		o.logf("storm: schema %s already matches the model", ns)
		return res, nil
	}
	if refused := (&DestructiveError{Plan: plan, accept: o.Accept}); !o.AllowDestructive && len(refused.Destructive()) > 0 {
		return res, refused
	}

	// The plan splits three ways, and the order of the three is the whole point.
	//
	//   1. enum label additions, committed FIRST and on their own. PostgreSQL
	//      runs ALTER TYPE ... ADD VALUE inside a transaction happily but
	//      refuses to let anything USE the new label until that transaction
	//      commits — SQLSTATE 55P04, "unsafe use of new value". A plan that
	//      adds a label and then defaults a column to it therefore cannot be
	//      one transaction, no matter how much one would prefer it. Committing
	//      the additions separately costs little: a label cannot be removed
	//      again anyway (PostgreSQL has no DROP VALUE), so there was never a
	//      rollback to give up.
	//   2. everything else, as ONE transaction.
	//   3. the steps that cannot be in a transaction at all — CREATE INDEX
	//      CONCURRENTLY. They go last, and safely: Plan.Concurrently never
	//      rewrites an index on a table the same plan creates.
	//
	// Between 2 and 3 come the constraint validations, each in a transaction
	// of its own after the one that added the constraint NOT VALID: inside
	// that one they would scan the table under the ADD's lock, which is the
	// lock the split exists to avoid. Only under Concurrently, which already
	// trades all-or-nothing away: without it, validating a constraint the
	// database holds NOT VALID is one more step of the one transaction.
	var enums, inTx, validate, alone []Change
	for _, ch := range plan.Changes {
		switch {
		case ch.addsEnumValue:
			enums = append(enums, ch)
		case ch.NoTransaction:
			alone = append(alone, ch)
		case ch.validates && o.Concurrently:
			validate = append(validate, ch)
		default:
			inTx = append(inTx, ch)
		}
	}

	groups := [][]Change{enums, inTx}
	for _, ch := range validate {
		groups = append(groups, []Change{ch})
	}
	for _, group := range groups {
		if len(group) == 0 {
			continue
		}
		applied, err := applyTx(ctx, c, ns, group, o)
		res.Applied = append(res.Applied, applied...)
		if err != nil {
			return res, err
		}
	}
	for _, ch := range alone {
		if err := applyAlone(ctx, c, ns, ch, o); err != nil {
			return res, err
		}
		res.Applied = append(res.Applied, ch)
	}
	o.logf("storm: applied %d step(s) to schema %s", len(res.Applied), ns)
	return res, nil
}

// applyTx runs every transactional step in one transaction. PostgreSQL's DDL is
// transactional, so this is all-or-nothing: the schema either moves to the model
// or does not move at all. The returned changes are the ones that COMMITTED —
// on failure that is none of them, which is the point.
func applyTx(ctx context.Context, c *caduceus.Conn, ns string, steps []Change, o AutoOptions) ([]Change, error) {
	tx, err := c.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin migration: %w", err)
	}
	defer func() {
		// NOT ctx, for the reason Auto's own cleanup gives: a context that
		// ended between two steps fails the next one client-side, and a
		// rollback sent on it fails the same way. And not the Tx alone:
		// caduceus counts a transaction settled before its COMMIT is sent, so
		// a COMMIT the dead context stopped leaves the transaction open on
		// the server with a Tx that will no longer roll it back. Either way
		// the caller's connection would come back inside the migration's
		// transaction, and whatever it ran next would never commit.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_ = tx.Rollback(ctx)
		if c.TxStatus() != 'I' {
			_ = c.Unwind(ctx)
		}
	}()

	if err := bound(ctx, tx, ns, o, true); err != nil {
		return nil, err
	}
	for _, ch := range steps {
		if _, err := tx.Exec(ctx, ch.SQL); err != nil {
			return nil, fmt.Errorf("%w\n  while applying: %s\n  nothing was applied: the transaction rolled back", err, ch.SQL)
		}
		o.logf("storm: %s", ch.SQL)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit migration: %w", err)
	}
	return steps, nil
}

// applyAlone runs one CREATE/DROP INDEX CONCURRENTLY, which refuses to run
// inside a transaction block. There is no rollback here — that is the trade the
// Concurrently option makes, and why a failure leaves the earlier steps applied.
func applyAlone(ctx context.Context, c *caduceus.Conn, ns string, ch Change, o AutoOptions) error {
	if err := bound(ctx, c, ns, o, false); err != nil {
		return err
	}
	if _, err := c.Exec(ctx, ch.SQL); err != nil {
		return fmt.Errorf("%w\n  while applying (outside a transaction): %s\n  the steps before it are applied and stay applied", err, ch.SQL)
	}
	o.logf("storm: %s", ch.SQL)
	return nil
}

// execer is the slice of pgx that bound needs, so it can set the bounds on a
// transaction (SET LOCAL) and on the session (SET) alike.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (caduceus.CommandTag, error)
}

// bound sets search_path and lock_timeout for the steps that follow.
//
// set_config rather than SET, because SET takes no placeholders and set_config
// does: the namespace reaches the server as a bind parameter and never as SQL
// text. `local` chooses between the transaction (SET LOCAL) and the session
// (SET) — the concurrent steps have no transaction to scope a setting to, which
// is why Auto restores both settings on the way out.
func bound(ctx context.Context, e execer, ns string, o AutoOptions, local bool) error {
	if _, err := e.Exec(ctx, "SELECT set_config('search_path', $1, $2)", ns, local); err != nil {
		return fmt.Errorf("set search_path to %s: %w", ns, err)
	}
	if d := o.lockTimeout(); d > 0 {
		ms := d.Milliseconds()
		if ms == 0 {
			ms = 1 // a sub-millisecond bound is not "no bound"
		}
		if _, err := e.Exec(ctx, "SELECT set_config('lock_timeout', $1, $2)",
			strconv.FormatInt(ms, 10), local); err != nil {
			return fmt.Errorf("set lock_timeout: %w", err)
		}
	}
	return nil
}

// lock serialises migrating processes on a session advisory lock, and reports
// how long it waited.
//
// pg_try_advisory_lock in a loop rather than pg_advisory_lock, because the
// blocking form has no timeout of its own: lock_timeout does not apply to it,
// so the only bound available would be cancelling the context, and a caller who
// passed context.Background() would wait for ever.
func lock(ctx context.Context, c *caduceus.Conn, ns string, o AutoOptions) (time.Duration, error) {
	key := advisoryKey(ns)
	start := time.Now()
	deadline := start.Add(o.lockWait())
	for attempt := 0; ; attempt++ {
		var got bool
		if err := c.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&got); err != nil {
			return time.Since(start), fmt.Errorf("take the migration lock: %w", err)
		}
		if got {
			if attempt > 0 {
				o.logf("storm: took the migration lock after %s", time.Since(start).Round(time.Millisecond))
			}
			return time.Since(start), nil
		}
		if !time.Now().Before(deadline) {
			return time.Since(start), fmt.Errorf("%w: waited %s for schema %s%s",
				ErrLockBusy, time.Since(start).Round(time.Millisecond), ns, lockHolder(ctx, c, key))
		}
		if attempt == 0 {
			o.logf("storm: another process is migrating schema %s; waiting up to %s%s", ns, o.lockWait(), lockHolder(ctx, c, key))
		}
		select {
		case <-ctx.Done():
			return time.Since(start), ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// lockHolder says which session holds the advisory lock key, for the error
// and the log line that report waiting on it: its process id, application
// name, client address, when it connected and what it is doing. A stale lock
// is otherwise a mystery — the session holding it may belong to another
// replica, a crashed run's connection the server has not noticed is gone,
// or a pooler (pgbouncer in transaction mode) keeping a server connection
// alive after its client left. It is best effort: without permission to see
// the session (pg_stat_activity hides other roles' sessions from ordinary
// roles) or on any error it returns what it can, or nothing.
//
// A bigint advisory key is stored in pg_locks split across classid (the high
// 32 bits) and objid (the low 32), with objsubid 1.
func lockHolder(ctx context.Context, c *caduceus.Conn, key int64) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	hi, lo := int64(uint64(key)>>32), int64(uint64(key)&0xffffffff)
	var pid int64
	var app, addr, since, state string
	err := c.QueryRow(ctx, `SELECT l.pid::bigint,
		coalesce(a.application_name, ''),
		coalesce(host(a.client_addr), CASE WHEN a.pid IS NULL THEN '' ELSE 'local socket' END),
		coalesce(to_char(a.backend_start AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		coalesce(a.state, '') || coalesce(' for ' || date_trunc('second', now() - a.state_change)::text, '')
		FROM pg_locks l LEFT JOIN pg_stat_activity a ON a.pid = l.pid
		WHERE l.locktype = 'advisory' AND l.granted AND l.objsubid = 1
		AND l.classid::bigint = $1 AND l.objid::bigint = $2
		AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
		LIMIT 1`, hi, lo).Scan(&pid, &app, &addr, &since, &state)
	if err != nil {
		return ""
	}
	parts := []string{fmt.Sprintf("pid %d", pid)}
	if app != "" {
		parts = append(parts, fmt.Sprintf("application %q", app))
	}
	if addr != "" {
		parts = append(parts, "from "+addr)
	}
	if since != "" {
		parts = append(parts, "connected "+since)
	}
	if state != "" {
		parts = append(parts, state)
	}
	return "; held by " + strings.Join(parts, ", ")
}

const pollInterval = 100 * time.Millisecond

// cleanupTimeout bounds the unlock and the session restore. They run on a
// context detached from the caller's, so something has to stop them. A
// variable only so a test can make the cleanup fail on a healthy connection.
var cleanupTimeout = 5 * time.Second

// advisoryKey is the lock every storm process migrating this namespace agrees
// on. It must be stable across builds and versions — two replicas on different
// storm versions during a rolling deploy are exactly the case the lock exists
// for — so it is a fixed hash of a fixed string, never anything derived from
// the model.
func advisoryKey(ns string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("storm:automigrate:" + ns))
	return int64(h.Sum64())
}

// AutoPool is Auto against a pool, which is what an application actually holds.
//
// It acquires one connection and holds it for the whole migration. That is not
// an optimisation: the advisory lock serialising migrating processes is
// SESSION-scoped, so a migration spread across pooled connections would take
// the lock on one session and apply the DDL on another — which is to say, not
// hold it at all.
//
//	if _, err := migrate.AutoPool(ctx, pool, s, migrate.AutoOptions{
//		Logf: log.Printf,
//	}); err != nil {
//		return err
//	}
//
// where s came from storm.Build(model.All()...).
func AutoPool(ctx context.Context, p *caduceusdrv.Pool, want *schema.Schema, o AutoOptions) (Result, error) {
	var res Result
	var ran bool
	err := p.Acquire(ctx, func(c *caduceus.Conn) error {
		ran = true
		var dirty bool
		var err error
		res, err = auto(ctx, c, want, o, &dirty)
		if dirty {
			// Closed, the pool discards it, and PostgreSQL drops the session's
			// advisory lock and settings with it.
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
			_ = c.Close(cctx)
			cancel()
		}
		return err
	})
	if err != nil && !ran {
		return Result{}, fmt.Errorf("acquire a connection to migrate on: %w", err)
	}
	return res, err
}
