// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mydrv_test

// Tests that need a real server, because what they check is the server's
// opinion: that TLS is actually negotiated, that a cancelled query is actually
// gone, and that the prepared-statement count actually stops growing. Each of
// those can be faked by a client that only inspects itself.
//
// Skipped unless STORM_MYSQL_ADDR (or STORM_MARIADB_ADDR) names a server.

import (
	"context"
	"crypto/tls"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gsoultan/storm/v2/compile/mysql"
	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/runtime/mydrv"
)

func mariaConfig(t testing.TB) mydrv.Config {
	a := os.Getenv("STORM_MARIADB_ADDR")
	if a == "" {
		t.Skip("STORM_MARIADB_ADDR unset")
	}
	return mydrv.Config{Addr: a, User: "root", Password: "storm", Database: "storm"}
}

// one runs a single-column query and returns the first row's value as text.
func one(t *testing.T, e runtime.Executor, sql string) string {
	t.Helper()
	r, err := e.Query(context.Background(), sql, nil)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	defer r.Close()
	if !r.Next() {
		if err := r.Err(); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return ""
	}
	v := r.RawValues()
	return string(v[len(v)-1])
}

// The server's own opinion of whether the connection is encrypted. A client
// that reports its own flag proves nothing.
func TestTLSTunnelIsRealAccordingToTheServer(t *testing.T) {
	cfg := config(t)
	cfg.TLS = mydrv.TLSRequired
	// The container's certificate is self-signed by the server's own CA, so
	// verification is switched off HERE, in the test, by name — which is
	// exactly the choice the driver refuses to make on the caller's behalf.
	cfg.TLSConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // container cert
	c, err := mydrv.Open(context.Background(), cfg)
	if errors.Is(err, mydrv.ErrTLSUnsupported) {
		t.Skip("this server offers no TLS, so there is no tunnel to inspect")
	}
	if err != nil {
		t.Fatalf("TLS connect: %v", err)
	}
	defer c.Close()
	if got := one(t, c, "SHOW SESSION STATUS LIKE 'Ssl_cipher'"); got == "" {
		t.Fatal("the server reports no cipher, so the connection is not encrypted")
	}
	// ...and the connection still works for ordinary statements.
	if got := one(t, c, "SELECT CAST(42 AS CHAR)"); got != "42" {
		t.Errorf("a statement through the tunnel returned %q, want 42", got)
	}
}

// A nil TLSConfig must VERIFY. A driver that quietly skipped verification would
// turn TLSRequired into a decoration: encrypted to whoever answered.
func TestNilTLSConfigVerifiesTheCertificate(t *testing.T) {
	cfg := config(t)
	cfg.TLS = mydrv.TLSRequired
	cfg.TLSConfig = nil
	_, err := mydrv.Open(context.Background(), cfg)
	if errors.Is(err, mydrv.ErrTLSUnsupported) {
		t.Skip("this server offers no TLS, so there is no certificate to verify")
	}
	if err == nil {
		t.Fatal("connected to a self-signed server with verification on")
	}
	if !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("err = %v, want a certificate error", err)
	}
}

// Cancelling must stop the statement on the SERVER. A socket deadline stops
// this process waiting and leaves the query running, holding its locks.
func TestCancelKillsTheQueryOnTheServer(t *testing.T) {
	p, err := mydrv.NewPool(context.Background(), config(t))
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()

	// A marker unique to this run, so the count below sees only OUR statement.
	// Without it the assertion reads the whole server and fails on somebody
	// else's sleeping query — including one left by a previous failed run.
	mark := "cancelprobe" + itoa(int(time.Now().UnixNano()%1e9))
	sleep := "SELECT SLEEP(30) /* " + mark + " */"

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(400 * time.Millisecond); cancel() }()
	start := time.Now()
	// The rows STREAM, so the failure arrives while draining rather than from
	// Query: MySQL sends the result-set header before it has computed a row.
	err = drainErr(p.Query(ctx, sleep, nil))
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("returned after %v; the cancellation did not take", elapsed)
	}
	// The claim under test: the server is no longer running it. A deadline
	// would leave SLEEP(30) in the process list for another 29 seconds.
	if got := one(t, p, "SELECT CAST(COUNT(*) AS CHAR) FROM information_schema.processlist "+
		// Excluding this connection, because the counting statement carries the
		// marker in its own text and would otherwise find itself.
		"WHERE id <> CONNECTION_ID() AND info LIKE '%"+mark+"%'"); got != "0" {
		t.Fatalf("%s statements still running on the server after cancellation", got)
	}
}

// A connection whose query was killed must still be usable — that is the whole
// reason to kill rather than to break the socket.
func TestTheConnectionSurvivesACancellation(t *testing.T) {
	c, err := mydrv.Open(context.Background(), config(t))
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if err := drainErr(c.Query(ctx, "SELECT SLEEP(30)", nil)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if got := one(t, c, "SELECT CAST(7 AS CHAR)"); got != "7" {
		t.Errorf("the connection is unusable after a cancellation: %q", got)
	}
}

func TestPoolServesConcurrentGoroutines(t *testing.T) {
	cfg := config(t)
	cfg.MaxConns = 4
	p, err := mydrv.NewPool(context.Background(), cfg)
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()

	const goroutines, each = 16, 20
	var wg sync.WaitGroup
	errs := make(chan error, goroutines*each)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				r, err := p.Query(context.Background(),
					"SELECT CAST(? AS CHAR), CAST(? AS CHAR)", []any{int64(g), int64(i)})
				if err != nil {
					errs <- err
					return
				}
				if !r.Next() {
					errs <- errors.New("no row")
					r.Close()
					return
				}
				v := r.RawValues()
				// Each goroutine must get ITS OWN arguments back. A pool that
				// let two goroutines share a socket would interleave here.
				if string(v[0]) != itoa(g) || string(v[1]) != itoa(i) {
					errs <- errors.New("got " + string(v[0]) + "," + string(v[1]) +
						" want " + itoa(g) + "," + itoa(i))
				}
				r.Close()
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// A transaction must be pinned to one connection: BEGIN is session state, so a
// transaction run through the pool would open on one socket and commit on
// another.
func TestTransactionIsPinnedAndIsolated(t *testing.T) {
	p, err := mydrv.NewPool(context.Background(), config(t))
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()
	ctx := context.Background()
	mustPool(t, p, "DROP TABLE IF EXISTS `tx_probe`")
	mustPool(t, p, "CREATE TABLE `tx_probe` (`id` BIGINT PRIMARY KEY) ENGINE=InnoDB")

	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO `tx_probe` VALUES (?)", []any{int64(1)}); err != nil {
		t.Fatal(err)
	}
	if got := one(t, tx, "SELECT CAST(COUNT(*) AS CHAR) FROM `tx_probe`"); got != "1" {
		t.Errorf("inside the transaction: %q rows, want 1", got)
	}
	// Another connection must not see it yet. If Begin had not pinned, this
	// would already be committed and the test would pass for the wrong reason.
	if got := one(t, p, "SELECT CAST(COUNT(*) AS CHAR) FROM `tx_probe`"); got != "0" {
		t.Errorf("outside the uncommitted transaction: %q rows, want 0", got)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got := one(t, p, "SELECT CAST(COUNT(*) AS CHAR) FROM `tx_probe`"); got != "0" {
		t.Errorf("after rollback: %q rows, want 0", got)
	}
	if _, err := tx.Exec(ctx, "SELECT 1", nil); !errors.Is(err, mydrv.ErrTxDone) {
		t.Errorf("a finished transaction accepted a statement: %v", err)
	}
}

// The statement cache is keyed by SQL TEXT, which is not a closed set. Without a
// bound, a query whose text varies exhausts the server's max_prepared_stmt_count
// and every prepare on the server starts failing — including other clients'.
//
// The count is this SESSION's: Com_stmt_prepare minus Com_stmt_close, both
// session-scoped on MySQL and MariaDB. It was the server-wide
// Prepared_stmt_count, which every other package's live tests move too when
// `go test ./...` runs them in parallel against the same server — so the test
// failed now and then on a driver that was evicting correctly.
func TestPreparedStatementCacheIsBounded(t *testing.T) {
	t.Run("mysql", func(t *testing.T) { preparedStatementCacheIsBounded(t, config(t)) })
	t.Run("mariadb", func(t *testing.T) { preparedStatementCacheIsBounded(t, mariaConfig(t)) })
}

func preparedStatementCacheIsBounded(t *testing.T, cfg mydrv.Config) {
	const bound, texts = 8, 200
	cfg.MaxPreparedStmts = bound
	c, err := mydrv.Open(context.Background(), cfg)
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer c.Close()
	openStmts := func() int {
		return atoi(one(t, c, "SHOW SESSION STATUS LIKE 'Com_stmt_prepare'")) -
			atoi(one(t, c, "SHOW SESSION STATUS LIKE 'Com_stmt_close'"))
	}
	before := openStmts()
	for i := 0; i < texts; i++ {
		r, err := c.Query(context.Background(),
			"SELECT CAST("+itoa(i)+" AS CHAR) /* distinct text */", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
	}
	after := openStmts()
	// The cache holds at most `bound`, and the two SHOW texts are among the
	// statements it may hold, so the session can gain no more than `bound`
	// open statements. Anything near 200 means the cache never evicted.
	if after-before > bound {
		t.Fatalf("this session's open prepared statements went %d -> %d over %d distinct texts; the cache bound is %d",
			before, after, texts, bound)
	}
	// And the counters must have moved: a cache that never prepared would
	// pass the check above for the wrong reason.
	if got := atoi(one(t, c, "SHOW SESSION STATUS LIKE 'Com_stmt_prepare'")); got < texts {
		t.Fatalf("Com_stmt_prepare is %d after %d distinct texts: the statements were not prepared, so the bound was never exercised", got, texts)
	}
}

// drainErr reads a result set to its end and reports whichever error came
// first, so a streaming failure is as easy to assert as an immediate one.
func drainErr(r runtime.Rows, err error) error {
	if err != nil {
		return err
	}
	for r.Next() {
	}
	r.Close()
	return r.Err()
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return n
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func mustPool(t *testing.T, p *mydrv.Pool, sql string) {
	t.Helper()
	if _, err := p.Exec(context.Background(), sql, nil); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// caching_sha2_password's FULL AUTH path, against a real server.
//
// The fast path is what every connection after the first takes, so a driver can
// pass every ordinary test without ever running this code. Full auth happens
// once per account, before the server has cached the hash — which means it
// happens on the FIRST connection an adopter ever makes, and a bug here looks
// like "storm cannot connect to MySQL at all".
//
// Forced by creating an account the server has never seen. Over a plaintext
// socket, so the branch under test is the RSA one rather than cleartext.
func TestFullAuthOverPlaintextAgainstARealServer(t *testing.T) {
	admin := open(t)
	ctx := context.Background()
	user := "storm_fa" + itoa(int(time.Now().UnixNano()%1e6))
	mustExec(t, admin, "CREATE USER '"+user+"'@'%' IDENTIFIED WITH "+
		"caching_sha2_password BY 'fullauth'")
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP USER '"+user+"'@'%'", nil) })
	mustExec(t, admin, "GRANT SELECT ON storm.* TO '"+user+"'@'%'")

	cfg := config(t)
	cfg.User, cfg.Password = user, "fullauth"
	cfg.TLS = mydrv.TLSDisabled

	// Without consent it must refuse, and name why.
	cfg.AllowCleartextPasswordOverPlaintext = false
	if _, err := mydrv.Open(ctx, cfg); !errors.Is(err, mydrv.ErrCleartextRefused) {
		t.Fatalf("err = %v, want ErrCleartextRefused", err)
	}

	// With it, the RSA exchange has to actually work.
	cfg.AllowCleartextPasswordOverPlaintext = true
	c, err := mydrv.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("full auth over plaintext: %v", err)
	}
	defer c.Close()
	if got := one(t, c, "SELECT CAST(11 AS CHAR)"); got != "11" {
		t.Errorf("the connection does not work after full auth: %q", got)
	}
}

// ...and the SECOND connection takes the fast path, which is a different branch
// (AuthMoreData 0x03) and the one every connection after the first uses.
func TestFastAuthAfterTheServerHasCachedTheHash(t *testing.T) {
	admin := open(t)
	ctx := context.Background()
	user := "storm_fp" + itoa(int(time.Now().UnixNano()%1e6))
	mustExec(t, admin, "CREATE USER '"+user+"'@'%' IDENTIFIED WITH "+
		"caching_sha2_password BY 'fastpath'")
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP USER '"+user+"'@'%'", nil) })
	mustExec(t, admin, "GRANT SELECT ON storm.* TO '"+user+"'@'%'")

	cfg := config(t)
	cfg.User, cfg.Password = user, "fastpath"
	cfg.TLS = mydrv.TLSDisabled
	cfg.AllowCleartextPasswordOverPlaintext = true
	first, err := mydrv.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("first connection: %v", err)
	}
	first.Close()

	// Now the hash is cached, so this must succeed WITHOUT the consent flag —
	// there is nothing recoverable on the wire this time.
	cfg.AllowCleartextPasswordOverPlaintext = false
	second, err := mydrv.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("fast path: %v", err)
	}
	defer second.Close()
	if got := one(t, second, "SELECT CAST(12 AS CHAR)"); got != "12" {
		t.Errorf("the fast-path connection does not work: %q", got)
	}
}

// A wrong password must fail as an authentication error, not a hang and not a
// connection that half works.
func TestWrongPasswordIsAnError(t *testing.T) {
	cfg := config(t)
	cfg.Password = "definitely-not-the-password"
	_, err := mydrv.Open(context.Background(), cfg)
	if err == nil {
		t.Fatal("connected with the wrong password")
	}
	if !strings.Contains(err.Error(), "denied") && !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("err = %v, want an authentication failure", err)
	}
}

// MariaDB still defaults to mysql_native_password, so the same driver has to
// authenticate both ways. This is the half MySQL 8.4 no longer exercises.
//
// It also uses the DEFAULT TLS mode against a server with a self-signed
// certificate, which is the case that would fail if TLSPreferred verified: the
// default mode has to connect to a stock server.
func TestMariaDBNativePasswordStillWorks(t *testing.T) {
	c, err := mydrv.Open(context.Background(), mariaConfig(t))
	if err != nil {
		t.Fatalf("MariaDB connect: %v", err)
	}
	defer c.Close()
	if got := one(t, c, "SELECT CAST(1 AS CHAR)"); got != "1" {
		t.Errorf("SELECT 1 = %q", got)
	}
}

// A constraint violation must arrive in storm's OWN vocabulary, not MySQL's.
//
// This is the parity that makes the dialect a build-time parameter rather than
// a fork: generated code that handles a unique violation on PostgreSQL has to
// handle it unchanged here. A driver that returned its native error would make
// every caller switch on the engine.
func TestConstraintViolationsSpeakStormsVocabulary(t *testing.T) {
	// Both servers, because the CODES differ (MySQL says 3819 for a failed
	// CHECK, MariaDB 4025) and so does the punctuation they quote the
	// constraint's name with. A mapping proved against one engine is a mapping
	// proved for half the target.
	for _, engine := range []struct {
		name string
		cfg  func(testing.TB) mydrv.Config
	}{{"mysql", config}, {"mariadb", mariaConfig}} {
		t.Run(engine.name, func(t *testing.T) {
			c, err := mydrv.Open(context.Background(), engine.cfg(t))
			if err != nil {
				t.Skipf("no server: %v", err)
			}
			defer c.Close()
			constraintCases(t, c)
		})
	}
}

func constraintCases(t *testing.T, c *mydrv.Conn) {
	ctx := context.Background()
	mustExec(t, c, "DROP TABLE IF EXISTS `cv_child`")
	mustExec(t, c, "DROP TABLE IF EXISTS `cv_probe`")
	mustExec(t, c, "CREATE TABLE `cv_probe` (`id` BIGINT PRIMARY KEY, "+
		"`email` VARCHAR(80) NOT NULL, `age` INT, "+
		"UNIQUE KEY `cv_email_uq` (`email`), "+
		"CONSTRAINT `cv_age_ck` CHECK (`age` >= 0)) ENGINE=InnoDB")
	mustExec(t, c, "CREATE TABLE `cv_child` (`id` BIGINT PRIMARY KEY, `parent` BIGINT, "+
		"CONSTRAINT `cv_parent_fk` FOREIGN KEY (`parent`) REFERENCES `cv_probe` (`id`)) "+
		"ENGINE=InnoDB")
	if _, err := c.Exec(ctx, "INSERT INTO `cv_probe` VALUES (?, ?, ?)",
		[]any{int64(1), "a@x.com", int64(30)}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		sql  string
		args []any
		kind error
		// constraint is the name the caller should be able to read back. Empty
		// means the server does not report one this driver can recover.
		constraint string
	}{
		{"unique", "INSERT INTO `cv_probe` VALUES (?, ?, ?)",
			[]any{int64(2), "a@x.com", int64(31)},
			runtime.ErrUniqueViolation, "cv_email_uq"},
		{"not null", "INSERT INTO `cv_probe` (`id`, `email`) VALUES (?, NULL)",
			[]any{int64(3)}, runtime.ErrNotNullViolation, ""},
		{"check", "INSERT INTO `cv_probe` VALUES (?, ?, ?)",
			[]any{int64(4), "b@x.com", int64(-1)},
			runtime.ErrCheckViolation, "cv_age_ck"},
		{"foreign key", "INSERT INTO `cv_child` VALUES (?, ?)",
			[]any{int64(1), int64(999)},
			runtime.ErrForeignKeyViolation, "cv_parent_fk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.Exec(ctx, tc.sql, tc.args)
			if err == nil {
				t.Fatal("the statement was accepted")
			}
			if !errors.Is(err, tc.kind) {
				t.Fatalf("err = %v, want %v", err, tc.kind)
			}
			var ce *runtime.ConstraintError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v, want a *runtime.ConstraintError", err)
			}
			if tc.constraint != "" && ce.Constraint != tc.constraint {
				t.Errorf("constraint = %q, want %q", ce.Constraint, tc.constraint)
			}
			// The server's own diagnostic must survive: it says which value
			// collided, which the sentinel cannot.
			var se *mydrv.Error
			if !errors.As(err, &se) {
				t.Errorf("the server's error was replaced rather than wrapped: %v", err)
			}
		})
	}
	t.Cleanup(func() {
		_, _ = c.Exec(ctx, "DROP TABLE IF EXISTS `cv_child`", nil)
		_, _ = c.Exec(ctx, "DROP TABLE IF EXISTS `cv_probe`", nil)
	})
}

// A deadlock has to arrive as ErrDeadlock, because retrying is the only correct
// response and a caller cannot decide to retry on an error it cannot name.
func TestDeadlockIsNamed(t *testing.T) {
	p, err := mydrv.NewPool(context.Background(), config(t))
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()
	ctx := context.Background()
	mustPool(t, p, "DROP TABLE IF EXISTS `dl_probe`")
	mustPool(t, p, "CREATE TABLE `dl_probe` (`id` BIGINT PRIMARY KEY, `v` BIGINT) ENGINE=InnoDB")
	mustPool(t, p, "INSERT INTO `dl_probe` VALUES (1, 0), (2, 0)")
	t.Cleanup(func() { _, _ = p.Exec(ctx, "DROP TABLE IF EXISTS `dl_probe`", nil) })

	// Two transactions taking the same two rows in opposite orders. One of them
	// is rolled back by InnoDB as the deadlock's victim.
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, order := range [][2]int64{{1, 2}, {2, 1}} {
		wg.Add(1)
		go func(i int, order [2]int64) {
			defer wg.Done()
			tx, err := p.Begin(ctx)
			if err != nil {
				errs <- err
				return
			}
			defer tx.Rollback(ctx)
			if _, err := tx.Exec(ctx, "UPDATE `dl_probe` SET `v` = `v` + 1 WHERE `id` = ?",
				[]any{order[0]}); err != nil {
				errs <- err
				return
			}
			<-start
			if _, err := tx.Exec(ctx, "UPDATE `dl_probe` SET `v` = `v` + 1 WHERE `id` = ?",
				[]any{order[1]}); err != nil {
				errs <- err
				return
			}
			errs <- tx.Commit(ctx)
		}(i, order)
	}
	time.Sleep(200 * time.Millisecond) // let both take their first lock
	close(start)
	wg.Wait()
	close(errs)

	var deadlocked bool
	for err := range errs {
		if err == nil {
			continue
		}
		if errors.Is(err, runtime.ErrDeadlock) || errors.Is(err, runtime.ErrLockNotAvailable) {
			deadlocked = true
			continue
		}
		t.Fatalf("unexpected error: %v", err)
	}
	if !deadlocked {
		t.Skip("the two transactions did not actually deadlock on this server")
	}
}

// A second statement on a connection whose rows are still open must be a NAMED
// error, not a garbled packet somewhere later.
//
// This is the cost of streaming, and the reason it has to be explicit: the
// unread rows are on the socket, so a prepare issued now reads a row as its
// answer. Before the check existed, forgetting Close panicked the driver
// several statements later, with nothing to connect the crash to the cause.
func TestASecondStatementWhileRowsAreOpenIsRefused(t *testing.T) {
	c := open(t)
	ctx := context.Background()
	r, err := c.Query(ctx, "SELECT CAST(1 AS CHAR) UNION SELECT CAST(2 AS CHAR)", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Next() {
		t.Fatalf("no rows: %v", r.Err())
	}
	if _, err := c.Query(ctx, "SELECT CAST(3 AS CHAR)", nil); !errors.Is(err, mydrv.ErrRowsOpen) {
		t.Errorf("second Query: err = %v, want ErrRowsOpen", err)
	}
	if _, err := c.Exec(ctx, "SELECT CAST(3 AS CHAR)", nil); !errors.Is(err, mydrv.ErrRowsOpen) {
		t.Errorf("Exec: err = %v, want ErrRowsOpen", err)
	}
	// Closing early has to drain, or the connection is left mid-result.
	r.Close()
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if got := one(t, c, "SELECT CAST(4 AS CHAR)"); got != "4" {
		t.Errorf("the connection is unusable after an early Close: %q", got)
	}
}

// A pool has a second connection, so the nesting that a bare Conn refuses is
// exactly what a pool is for.
func TestAPoolAllowsNestedResultSets(t *testing.T) {
	cfg := config(t)
	cfg.MaxConns = 4
	p, err := mydrv.NewPool(context.Background(), cfg)
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()
	ctx := context.Background()
	outer, err := p.Query(ctx, "SELECT CAST(1 AS CHAR) UNION SELECT CAST(2 AS CHAR)", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Close()
	n := 0
	for outer.Next() {
		// A query issued while the outer rows are open, which is what a
		// generated plan does when it loads a relation per parent.
		if got := one(t, p, "SELECT CAST(9 AS CHAR)"); got != "9" {
			t.Fatalf("nested query returned %q", got)
		}
		n++
	}
	if err := outer.Err(); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("outer read %d rows, want 2", n)
	}
}

// Rows must be released back to the pool when they close, or a pool with a
// small cap deadlocks after MaxConns queries.
func TestClosingRowsReturnsTheConnection(t *testing.T) {
	cfg := config(t)
	cfg.MaxConns = 1
	p, err := mydrv.NewPool(context.Background(), cfg)
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for i := 0; i < 5; i++ {
		r, err := p.Query(ctx, "SELECT CAST(1 AS CHAR)", nil)
		if err != nil {
			t.Fatalf("query %d with MaxConns=1: %v", i, err)
		}
		for r.Next() {
		}
		r.Close()
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
	}
}

// CopyFrom and Batch are two of the port's four methods, and neither had ever
// run against MySQL. Generated bulk loads go through the first and a
// unit-of-work flush through the second, so "the adapter satisfies the port"
// was half a claim.
func TestCopyFromLoadsEveryRow(t *testing.T) {
	p, err := mydrv.NewPool(context.Background(), config(t))
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()
	ctx := context.Background()
	mustPool(t, p, "DROP TABLE IF EXISTS `copy_probe`")
	mustPool(t, p, "CREATE TABLE `copy_probe` (`id` BIGINT PRIMARY KEY, "+
		"`s` VARCHAR(40) NOT NULL) ENGINE=InnoDB")
	t.Cleanup(func() { _, _ = p.Exec(ctx, "DROP TABLE IF EXISTS `copy_probe`", nil) })

	src := &countingSource{n: 500}
	n, err := p.CopyFrom(ctx, "copy_probe", []string{"id", "s"}, src)
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if n != 500 {
		t.Errorf("CopyFrom reported %d rows, want 500", n)
	}
	if got := one(t, p, "SELECT CAST(COUNT(*) AS CHAR) FROM `copy_probe`"); got != "500" {
		t.Errorf("the table holds %s rows, want 500", got)
	}
	// The identifier is quoted, so a table or column named like a keyword
	// loads rather than failing at parse time.
	mustPool(t, p, "DROP TABLE IF EXISTS `order`")
	mustPool(t, p, "CREATE TABLE `order` (`id` BIGINT PRIMARY KEY, `select` VARCHAR(8) NOT NULL)")
	t.Cleanup(func() { _, _ = p.Exec(ctx, "DROP TABLE IF EXISTS `order`", nil) })
	if _, err := p.CopyFrom(ctx, "order", []string{"id", "select"},
		&countingSource{n: 3}); err != nil {
		t.Errorf("a keyword-named table did not load: %v", err)
	}

	// An empty source is zero rows and no statement, not an INSERT with no
	// VALUES — which is a syntax error.
	if n, err := p.CopyFrom(ctx, "copy_probe", []string{"id", "s"},
		&countingSource{n: 0}); err != nil || n != 0 {
		t.Errorf("empty CopyFrom = %d, %v", n, err)
	}
}

type countingSource struct {
	i, n int
	err  error
}

func (s *countingSource) Next() bool {
	if s.i >= s.n {
		return false
	}
	s.i++
	return true
}
func (s *countingSource) Values() []any {
	return []any{int64(1_000_000 + s.i), "row" + itoa(s.i)}
}
func (s *countingSource) Err() error { return s.err }

// A source that fails partway must not leave half a load behind: the emulation
// builds one statement, so nothing is sent at all.
func TestCopyFromReportsASourceError(t *testing.T) {
	c := open(t)
	ctx := context.Background()
	mustExec(t, c, "DROP TABLE IF EXISTS `copyerr_probe`")
	mustExec(t, c, "CREATE TABLE `copyerr_probe` (`id` BIGINT PRIMARY KEY, `s` VARCHAR(40))")
	t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP TABLE IF EXISTS `copyerr_probe`", nil) })

	src := &countingSource{n: 10, err: errors.New("the source gave up")}
	if _, err := c.CopyFrom(ctx, "copyerr_probe", []string{"id", "s"}, src); err == nil {
		t.Fatal("a failing source was reported as a successful load")
	}
	if got := one(t, c, "SELECT CAST(COUNT(*) AS CHAR) FROM `copyerr_probe`"); got != "0" {
		t.Errorf("%s rows landed from a failed load", got)
	}
}

func TestBatchRunsEveryOpAndReportsEachResult(t *testing.T) {
	p, err := mydrv.NewPool(context.Background(), config(t))
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()
	ctx := context.Background()
	mustPool(t, p, "DROP TABLE IF EXISTS `batch_probe`")
	mustPool(t, p, "CREATE TABLE `batch_probe` (`id` BIGINT PRIMARY KEY, `v` BIGINT NOT NULL) "+
		"ENGINE=InnoDB")
	t.Cleanup(func() { _, _ = p.Exec(ctx, "DROP TABLE IF EXISTS `batch_probe`", nil) })

	ops := []runtime.BatchOp{
		{SQL: "INSERT INTO `batch_probe` VALUES (?, ?)", Args: []any{int64(1), int64(10)}},
		{SQL: "INSERT INTO `batch_probe` VALUES (?, ?)", Args: []any{int64(2), int64(20)}},
		{SQL: "SELECT CAST(`v` AS CHAR) FROM `batch_probe` ORDER BY `id`", WantRows: true},
		// A duplicate key: the error goes to the CALLBACK, not out of Batch,
		// which is what lets a unit of work report every failure rather than
		// the first.
		{SQL: "INSERT INTO `batch_probe` VALUES (?, ?)", Args: []any{int64(1), int64(99)}},
	}
	var (
		seen   []int
		counts []int64
		read   []string
		failed int
	)
	err = p.Batch(ctx, ops, func(i int, r runtime.Rows, n int64, err error) error {
		seen = append(seen, i)
		if err != nil {
			failed++
			if !errors.Is(err, runtime.ErrUniqueViolation) {
				t.Errorf("op %d: err = %v, want a unique violation", i, err)
			}
			return nil
		}
		if r != nil {
			for r.Next() {
				read = append(read, string(r.RawValues()[0]))
			}
			r.Close()
			return r.Err()
		}
		counts = append(counts, n)
		return nil
	})
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	if len(seen) != 4 || seen[0] != 0 || seen[3] != 3 {
		t.Errorf("ops arrived as %v, want 0..3 in order", seen)
	}
	if len(counts) != 2 || counts[0] != 1 || counts[1] != 1 {
		t.Errorf("affected counts = %v, want [1 1]", counts)
	}
	if len(read) != 2 || read[0] != "10" || read[1] != "20" {
		t.Errorf("the row-returning op read %v", read)
	}
	if failed != 1 {
		t.Errorf("%d ops failed, want 1", failed)
	}
}

// Returning an error FROM the callback is what aborts a batch: the port says
// the per-op error does not, and the two must not be confused.
func TestBatchStopsWhenTheCallbackSaysSo(t *testing.T) {
	c := open(t)
	ctx := context.Background()
	stop := errors.New("enough")
	n := 0
	err := c.Batch(ctx, []runtime.BatchOp{
		{SQL: "SELECT CAST(1 AS CHAR)", WantRows: true},
		{SQL: "SELECT CAST(2 AS CHAR)", WantRows: true},
	}, func(i int, r runtime.Rows, _ int64, err error) error {
		n++
		if r != nil {
			for r.Next() {
			}
			r.Close()
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the callback's error", err)
	}
	if n != 1 {
		t.Errorf("the batch ran %d ops after the callback stopped it, want 1", n)
	}
}

// A transaction is an Executor, so it has to satisfy the whole port and not
// just the two methods a query uses.
func TestTransactionSatisfiesTheWholePort(t *testing.T) {
	p, err := mydrv.NewPool(context.Background(), config(t))
	if err != nil {
		t.Skipf("no server: %v", err)
	}
	defer p.Close()
	ctx := context.Background()
	mustPool(t, p, "DROP TABLE IF EXISTS `txport_probe`")
	mustPool(t, p, "CREATE TABLE `txport_probe` (`id` BIGINT PRIMARY KEY, `s` VARCHAR(40) NOT NULL) "+
		"ENGINE=InnoDB")
	t.Cleanup(func() { _, _ = p.Exec(ctx, "DROP TABLE IF EXISTS `txport_probe`", nil) })

	tx, err := p.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.CopyFrom(ctx, "txport_probe", []string{"id", "s"},
		&countingSource{n: 4}); err != nil {
		t.Fatalf("CopyFrom in a transaction: %v", err)
	}
	if err := tx.Batch(ctx, []runtime.BatchOp{
		{SQL: "UPDATE `txport_probe` SET `s` = ?", Args: []any{"batched"}},
	}, func(_ int, _ runtime.Rows, n int64, err error) error {
		if err != nil {
			return err
		}
		if n != 4 {
			t.Errorf("the batched update affected %d rows, want 4", n)
		}
		return nil
	}); err != nil {
		t.Fatalf("Batch in a transaction: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := one(t, p, "SELECT CAST(COUNT(*) AS CHAR) FROM `txport_probe` WHERE `s` = 'batched'"); got != "4" {
		t.Errorf("%s rows survived the commit, want 4", got)
	}
}

// P2.3, for the MySQL path: a bound value must not reach storm's own error text.
//
// The server's diagnostic DOES carry the value — "Duplicate entry 'x' for key
// 'y'" — and that message belongs to the server; storm must not rewrite it. The
// property is that it stays reachable through Unwrap and is never folded into
// what storm prints, because that is what ends up in a log line.
func TestAConstraintErrorDoesNotPrintTheOffendingValue(t *testing.T) {
	for _, engine := range []struct {
		name string
		cfg  func(testing.TB) mydrv.Config
	}{{"mysql", config}, {"mariadb", mariaConfig}} {
		t.Run(engine.name, func(t *testing.T) {
			c, err := mydrv.Open(context.Background(), engine.cfg(t))
			if err != nil {
				t.Skipf("no server: %v", err)
			}
			defer c.Close()
			ctx := context.Background()
			mustExec(t, c, "DROP TABLE IF EXISTS `hyg_probe`")
			mustExec(t, c, "CREATE TABLE `hyg_probe` (`id` BIGINT PRIMARY KEY, "+
				"`email` VARCHAR(80) NOT NULL, UNIQUE KEY `hyg_email_uq` (`email`)) ENGINE=InnoDB")
			t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP TABLE IF EXISTS `hyg_probe`", nil) })

			// A value with an apostrophe in it, because the constraint name is
			// recovered from a message that quotes BOTH the value and the key
			// with the same character, and the server does not escape it.
			const secret = "o'brien-sentinel@example.com"
			if _, err := c.Exec(ctx, "INSERT INTO `hyg_probe` VALUES (?, ?)",
				[]any{int64(1), secret}); err != nil {
				t.Fatal(err)
			}
			err = mustDupErr(t, c, ctx, secret)

			var ce *runtime.ConstraintError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v, want a *runtime.ConstraintError", err)
			}
			// What storm prints.
			if strings.Contains(ce.Error(), secret) {
				t.Errorf("storm's error text carries the bound value: %s", ce.Error())
			}
			// ...and the metadata it carries, which is what a handler reads and
			// a structured logger writes out field by field.
			if strings.Contains(ce.Constraint, secret) || strings.Contains(ce.Table, secret) ||
				strings.Contains(ce.Column, secret) {
				t.Errorf("the value leaked into the metadata: %+v", ce)
			}
			if ce.Constraint != "hyg_email_uq" {
				t.Errorf("constraint = %q, want hyg_email_uq — a value with a quote in it "+
					"must not shift the parse", ce.Constraint)
			}
			// The server's own diagnostic stays reachable, deliberately.
			var se *mydrv.Error
			if !errors.As(err, &se) {
				t.Fatal("the server's diagnostic was discarded rather than wrapped")
			}
			if !strings.Contains(se.Message, secret) {
				t.Logf("this server does not name the value: %q", se.Message)
			}
		})
	}
}

func mustDupErr(t *testing.T, c *mydrv.Conn, ctx context.Context, email string) error {
	t.Helper()
	_, err := c.Exec(ctx, "INSERT INTO `hyg_probe` VALUES (?, ?)", []any{int64(2), email})
	if err == nil {
		t.Fatal("the duplicate was accepted")
	}
	return err
}

// storm's own errors must be static sentinels: nothing the caller bound may
// appear in one, on any exit path.
func TestNoExitPathPrintsABoundValue(t *testing.T) {
	c := open(t)
	ctx := context.Background()
	const secret = "sentinel-value-9f3a"
	// A statement that cannot run, so every path returns an error with the
	// value bound. `no_such_table` fails at PREPARE; the argument is still
	// carried by the call.
	if _, err := c.Query(ctx, "SELECT * FROM `no_such_table` WHERE `x` = ?",
		[]any{secret}); err == nil {
		t.Fatal("a missing table was accepted")
	} else if strings.Contains(err.Error(), secret) {
		t.Errorf("Query's error carries the bound value: %v", err)
	}
	if _, err := c.Exec(ctx, "UPDATE `no_such_table` SET `x` = ?", []any{secret}); err == nil {
		t.Fatal("a missing table was accepted")
	} else if strings.Contains(err.Error(), secret) {
		t.Errorf("Exec's error carries the bound value: %v", err)
	}
	// An unbindable type: the message must name the TYPE, never the value.
	type unbindable struct{ Secret string }
	_, err := c.Exec(ctx, "SELECT ?", []any{unbindable{secret}})
	if err == nil {
		t.Fatal("an unbindable argument was accepted")
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("the binder's refusal carries the value: %v", err)
	}
	if !strings.Contains(err.Error(), "unbindable") {
		t.Errorf("the binder's refusal does not name the type: %v", err)
	}
}

// The JSON document a list becomes has to survive the SERVER's parser, and a
// value that tries to break out of it has to come back as data.
//
// This is the injection surface the bound-parameter design removes from the
// statement text, moved one layer in: the values ARE the document. A unit test
// can say the encoder escaped a quote; only the server can say the document
// parsed and matched the right rows.
func TestAListSurvivesTheServersJSONParser(t *testing.T) {
	for _, engine := range []struct {
		name string
		cfg  func(testing.TB) mydrv.Config
	}{{"mysql", config}, {"mariadb", mariaConfig}} {
		t.Run(engine.name, func(t *testing.T) {
			c, err := mydrv.Open(context.Background(), engine.cfg(t))
			if err != nil {
				t.Skipf("no server: %v", err)
			}
			defer c.Close()
			ctx := context.Background()
			mustExec(t, c, "DROP TABLE IF EXISTS `jl_probe`")
			mustExec(t, c, "CREATE TABLE `jl_probe` (`id` BINARY(16) PRIMARY KEY, "+
				"`s` VARCHAR(120) NOT NULL) ENGINE=InnoDB")
			t.Cleanup(func() { _, _ = c.Exec(ctx, "DROP TABLE IF EXISTS `jl_probe`", nil) })

			nasty := []string{
				`plain`,
				`say "hi"`,
				`back\slash`,
				"line\nbreak",
				`x","injected`,
				`","] OR 1=1 -- `,
			}
			ids := make([][16]byte, len(nasty))
			for i, s := range nasty {
				ids[i] = [16]byte{byte(i + 1), 0xaa}
				if _, err := c.Exec(ctx, "INSERT INTO `jl_probe` VALUES (?, ?)",
					[]any{ids[i], s}); err != nil {
					t.Fatalf("insert %q: %v", s, err)
				}
			}
			// One extra row that must NOT be selected, so a document that
			// collapsed into "match everything" fails rather than passes.
			other := [16]byte{0xff, 0xff}
			if _, err := c.Exec(ctx, "INSERT INTO `jl_probe` VALUES (?, ?)",
				[]any{other, "not selected"}); err != nil {
				t.Fatal(err)
			}

			// A BINARY key through the hex path.
			byID, _ := mysql.InFrag("`id`", "BINARY(16)", false)
			got := allStrings(t, c, "SELECT `s` FROM `jl_probe` WHERE "+byID+
				" ORDER BY `id`", []any{ids})
			if len(got) != len(nasty) {
				t.Fatalf("the uuid list matched %d rows, want %d: %q", len(got), len(nasty), got)
			}

			// ...and the strings themselves as the list, which is where the
			// escaping actually matters.
			byS, _ := mysql.InFrag("`s`", "VARCHAR(120)", false)
			got = allStrings(t, c, "SELECT `s` FROM `jl_probe` WHERE "+byS+
				" ORDER BY `id`", []any{nasty})
			if len(got) != len(nasty) {
				t.Fatalf("the string list matched %d rows, want %d: %q", len(got), len(nasty), got)
			}
			for i, s := range nasty {
				if got[i] != s {
					t.Errorf("row %d = %q, want %q", i, got[i], s)
				}
			}

			// An empty list matches nothing, rather than everything.
			none := allStrings(t, c, "SELECT `s` FROM `jl_probe` WHERE "+byS,
				[]any{[]string{}})
			if len(none) != 0 {
				t.Errorf("an empty list matched %d rows", len(none))
			}
		})
	}
}

func allStrings(t *testing.T, c *mydrv.Conn, sql string, args []any) []string {
	t.Helper()
	r, err := c.Query(context.Background(), sql, args)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	defer r.Close()
	var out []string
	for r.Next() {
		out = append(out, string(r.RawValues()[0]))
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
