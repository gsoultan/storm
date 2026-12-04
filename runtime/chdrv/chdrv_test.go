// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chdrv

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gsoultan/storm/v2/runtime"
)

func TestBindNumbersBecomeBare(t *testing.T) {
	q, a, err := Bind(`SELECT ?1, '?2 is text', "a?b", ?2, ?1`, []any{int64(1), "x"})
	if err != nil {
		t.Fatal(err)
	}
	if q != `SELECT ?, '?2 is text', "a?b", ?, ?` {
		t.Error(q)
	}
	if !same(a, []any{int64(1), "x", int64(1)}) {
		t.Errorf("%#v", a)
	}
}

func TestBindPassesBareThrough(t *testing.T) {
	q, a, err := Bind("DELETE FROM t WHERE id = ?", []any{int32(4)})
	if err != nil || q != "DELETE FROM t WHERE id = ?" || a[0] != int64(4) {
		t.Error(q, a, err)
	}
	q, a, _ = Bind("SELECT 1", []any{dec("1.5")})
	if q != "SELECT 1" || a[0] != "1.5" {
		t.Error(q, a)
	}
	q, _, _ = Bind(`SELECT 'it\'s ?1'`, nil)
	if q != `SELECT 'it\'s ?1'` {
		t.Error(q)
	}
}

func TestBindCastsADecimalAtItsScale(t *testing.T) {
	q, a, err := Bind("SELECT * FROM t WHERE p = ?1", []any{dec("12.340")})
	if err != nil || q != "SELECT * FROM t WHERE p = toDecimal256(?, 3)" || a[0] != "12.340" {
		t.Error(q, a, err)
	}
}

func TestBindRefusesAMissingArgument(t *testing.T) {
	if _, _, err := Bind("SELECT ?3", []any{1}); err == nil {
		t.Error("?3 with one argument was bound")
	}
}

func TestValues(t *testing.T) {
	var (
		u   = [16]byte{1}
		d   = dec("2.50")
		tod = runtime.TimeOfDay((1*time.Hour + 2*time.Minute + 3*time.Second + 4*time.Microsecond) / time.Microsecond)
		js  = runtime.JSON(`{"a":1}`)
		s   = "s"
		b   = true
		i64 = int64(7)
		i32 = int32(6)
		i16 = int16(5)
		f64 = 1.5
		f32 = float32(2.5)
		at  = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	)
	for _, c := range []struct {
		in, want any
	}{
		{nil, nil}, {u, u}, {&u, u}, {(*[16]byte)(nil), nil},
		{[]byte("x"), "x"}, {[]byte(nil), nil},
		{d, decimalArg{"2.50", 2}}, {&d, decimalArg{"2.50", 2}}, {(*runtime.Decimal)(nil), nil},
		{tod, "01:02:03.000004"}, {&tod, "01:02:03.000004"}, {(*runtime.TimeOfDay)(nil), nil},
		{js, `{"a":1}`}, {&js, `{"a":1}`}, {runtime.JSON(nil), nil}, {(*runtime.JSON)(nil), nil},
		{&s, "s"}, {(*string)(nil), nil}, {&b, true}, {(*bool)(nil), nil},
		{&i64, int64(7)}, {(*int64)(nil), nil}, {&i32, int64(6)}, {(*int32)(nil), nil},
		{&i16, int64(5)}, {(*int16)(nil), nil}, {&f64, 1.5}, {(*float64)(nil), nil},
		{&f32, 2.5}, {(*float32)(nil), nil}, {int32(1), int64(1)}, {int16(1), int64(1)},
		{1, int64(1)}, {float32(0.5), 0.5},
		{at, at}, {&at, at}, {(*time.Time)(nil), nil}, {time.Time{}, ZeroInstant},
		{[]runtime.Decimal{d}, []string{"2.50"}}, {[]int64{1}, []int64{1}},
	} {
		if got := value(c.in); !same(got, c.want) {
			t.Errorf("value(%#v) = %#v, want %#v", c.in, got, c.want)
		}
	}
}

func TestNormal(t *testing.T) {
	uuid := "00010203-0405-0607-0809-0a0b0c0d0e0f"
	want := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	if got := normal(uuid, true); !same(got, want) {
		t.Errorf("%v", got)
	}
	if got := normal(uuid, false); got != uuid {
		t.Error("a String column's text was read as a uuid")
	}
	if got := normal("nope", true); got != "nope" {
		t.Error(got)
	}
	if got := normal([16]byte{1}, false); !same(got, append([]byte{1}, make([]byte, 15)...)) {
		t.Error(got)
	}
	for in, want := range map[any]any{
		int8(-1): int64(-1), int16(2): int64(2), int32(3): int64(3), 4: int64(4), uint8(5): int64(5),
		uint16(6): int64(6), uint32(7): int64(7), uint64(8): int64(8), float32(0.5): 0.5, true: true,
	} {
		if got := normal(in, false); got != want {
			t.Errorf("%T: %#v", in, got)
		}
	}
	if got := normal(ZeroInstant, false); !got.(time.Time).IsZero() {
		t.Error("the stored zero instant was not read back as zero")
	}
	if got := normal(struct{}{}, false); got != struct{}{} {
		t.Error(got)
	}
}

func TestSplitWrite(t *testing.T) {
	for _, c := range []struct {
		in, stmt, count string
		skip            int
	}{
		{`UPDATE "t" SET "a" = ?1 WHERE "id" = ?2`, `UPDATE "t" SET "a" = ?1 WHERE "id" = ?2`,
			`SELECT count() FROM "t" WHERE "id" = ?2`, 0},
		{`UPDATE "t" SET "a" = (SELECT x FROM y WHERE z) WHERE "id" = ?2`, `UPDATE "t" SET "a" = (SELECT x FROM y WHERE z) WHERE "id" = ?2`,
			`SELECT count() FROM "t" WHERE "id" = ?2`, 0},
		{`UPDATE "t" SET "a" = ' WHERE ' WHERE 1 = 1`, `UPDATE "t" SET "a" = ' WHERE ' WHERE 1 = 1`,
			`SELECT count() FROM "t" WHERE 1 = 1`, 0},
		{`UPDATE "t" SET "d" = now64(6)`, `UPDATE "t" SET "d" = now64(6) WHERE 1`, `SELECT count() FROM "t"`, 0},
		{`DELETE FROM "t"`, `DELETE FROM "t" WHERE 1`, `SELECT count() FROM "t"`, 0},
		{`DELETE FROM "t" WHERE "a" = ?1`, `DELETE FROM "t" WHERE "a" = ?1`, `SELECT count() FROM "t" WHERE "a" = ?1`, 0},
		{`UPDATE t SET a = ?, b = ? WHERE id = ?`, `UPDATE t SET a = ?, b = ? WHERE id = ?`, `SELECT count() FROM t WHERE id = ?`, 2},
	} {
		w, ok := splitWrite(c.in)
		if !ok || w.stmt != c.stmt || w.count != c.count || w.skip != c.skip {
			t.Errorf("%s:\n got %+v", c.in, w)
		}
	}
	for _, q := range []string{`INSERT INTO "t" VALUES (1)`, `UPDATE nothing`, `SELECT 1`} {
		if _, ok := splitWrite(q); ok {
			t.Errorf("%s was taken for a lightweight write", q)
		}
	}
}

func TestDSN(t *testing.T) {
	got := DSN("clickhouse://u@h:9000/db?join_use_nulls=0")
	for _, want := range []string{"join_use_nulls=0", "group_by_use_nulls=1", "aggregate_functions_null_for_empty=1",
		"prefer_column_name_to_alias=1", "lightweight_deletes_sync=2"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	if DSN("::not a url") != "::not a url" {
		t.Error("an unparsable DSN was changed")
	}
}

func TestInsertRows(t *testing.T) {
	if got := insertRows(`t"x`, []string{"a", "b"}, 2); got != `INSERT INTO "t\"x" ("a", "b") VALUES (?1, ?2), (?3, ?4)` {
		t.Error(got)
	}
}

// ---- a database/sql driver that records what it is sent --------------------

type fakeDriver struct {
	mu    sync.Mutex
	sent  []string
	args  [][]driver.NamedValue
	count uint64
	fail  string
	// keys are _storm_keys rows; with none, the catalogue does not exist.
	keys [][]driver.Value
	// hit makes every check read find a row.
	hit bool
}

func (d *fakeDriver) Open(string) (driver.Conn, error) { return &fakeConn{d}, nil }

type fakeConn struct{ d *fakeDriver }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *fakeConn) Close() error                        { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("not used") }
func (c *fakeConn) CheckNamedValue(*driver.NamedValue) error {
	return nil
}

func (c *fakeConn) record(q string, a []driver.NamedValue) error {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	c.d.sent = append(c.d.sent, q)
	c.d.args = append(c.d.args, a)
	if c.d.fail != "" && strings.Contains(q, c.d.fail) {
		return errors.New("refused: " + c.d.fail)
	}
	return nil
}

func (c *fakeConn) ExecContext(_ context.Context, q string, a []driver.NamedValue) (driver.Result, error) {
	if err := c.record(q, a); err != nil {
		return nil, err
	}
	return driver.RowsAffected(len(a)), nil
}

func (c *fakeConn) QueryContext(_ context.Context, q string, a []driver.NamedValue) (driver.Rows, error) {
	if err := c.record(q, a); err != nil {
		return nil, err
	}
	switch {
	case strings.Contains(q, "FROM system.tables"):
		n := uint64(0)
		if len(c.d.keys) > 0 {
			n = 1
		}
		return &fakeRows{cols: []string{"count()"}, types: []string{"UInt64"}, rows: [][]driver.Value{{n}}}, nil
	case strings.Contains(q, `FROM "_storm_keys"`):
		return &fakeRows{cols: make([]string, 9), types: make([]string, 9), rows: append([][]driver.Value(nil), c.d.keys...)}, nil
	case strings.Contains(q, "FROM system.columns"):
		return &fakeRows{cols: make([]string, 3), types: make([]string, 3), rows: [][]driver.Value{
			{"id", "UUID", ""}, {"a", "String", ""}, {"at", "DateTime64(6, 'UTC')", "now64(6)"}, {"n", "Int32", ""}}}, nil
	case strings.HasPrefix(q, "SELECT 1 FROM"):
		if c.d.hit {
			return &fakeRows{cols: []string{"1"}, types: []string{"UInt8"}, rows: [][]driver.Value{{uint8(1)}}}, nil
		}
		return &fakeRows{cols: []string{"1"}, types: []string{"UInt8"}}, nil
	}
	if strings.HasPrefix(q, "SELECT count()") {
		return &fakeRows{cols: []string{"count()"}, types: []string{"UInt64"}, rows: [][]driver.Value{{c.d.count}}}, nil
	}
	return &fakeRows{cols: []string{"id", "n"}, types: []string{"UUID", "Int32"},
		rows: [][]driver.Value{{"00010203-0405-0607-0809-0a0b0c0d0e0f", int32(3)}}}, nil
}

type fakeRows struct {
	cols, types []string
	rows        [][]driver.Value
}

func (r *fakeRows) Columns() []string                       { return r.cols }
func (r *fakeRows) Close() error                            { return nil }
func (r *fakeRows) ColumnTypeDatabaseTypeName(i int) string { return r.types[i] }
func (r *fakeRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

var (
	fake     = &fakeDriver{}
	fakeOnce sync.Once
)

func open(t *testing.T) (*sql.DB, *fakeDriver) {
	t.Helper()
	fakeOnce.Do(func() { sql.Register("chdrv-fake", fake) })
	fake.mu.Lock()
	fake.sent, fake.args, fake.count, fake.fail, fake.keys, fake.hit = nil, nil, 0, "", nil, false
	fake.mu.Unlock()
	db, err := sql.Open("chdrv-fake", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, fake
}

func TestAnUpdateIsCountedThenSent(t *testing.T) {
	db, d := open(t)
	d.count = 2
	ctx := context.Background()
	n, err := NewPool(db).Exec(ctx, `UPDATE "t" SET "a" = ?1 WHERE "id" = ?2`, []any{"x", int64(9)})
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if !same(d.sent, []string{`SELECT count() FROM "t" WHERE "id" = ?`, `UPDATE "t" SET "a" = ? WHERE "id" = ?`}) {
		t.Errorf("%q", d.sent)
	}
	if d.args[0][0].Value != int64(9) {
		t.Errorf("the count bound %#v", d.args[0])
	}
}

func TestAWriteThatMatchesNothingIsNotSent(t *testing.T) {
	db, d := open(t)
	n, err := New(db).Exec(context.Background(), `DELETE FROM "t" WHERE "id" = ?1`, []any{int64(1)})
	if err != nil || n != 0 || len(d.sent) != 1 {
		t.Error(n, err, d.sent)
	}
}

func TestOtherStatementsReportTheDriversCount(t *testing.T) {
	db, d := open(t)
	n, err := New(db).Exec(context.Background(), `INSERT INTO "t" ("a") VALUES (?1)`, []any{"x"})
	if err != nil || n != 1 || d.sent[len(d.sent)-1] != `INSERT INTO "t" ("a") VALUES (?)` {
		t.Error(n, err, d.sent)
	}
	d.fail = "INSERT"
	if _, err := New(db).Exec(context.Background(), `INSERT INTO "t" ("a") VALUES (?1)`, []any{"x"}); err == nil {
		t.Error("a refused insert succeeded")
	}
	if _, err := New(db).Exec(context.Background(), `SELECT ?2`, []any{"x"}); err == nil {
		t.Error("an unbindable statement ran")
	}
}

func TestQueryReadsValdecShapes(t *testing.T) {
	db, _ := open(t)
	r, err := NewPool(db).Query(context.Background(), "SELECT id, n FROM t WHERE id = ?1", []any{[16]byte{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if !r.Next() {
		t.Fatal(r.Err())
	}
	vals := r.(runtime.ValueRows).Values()
	if !same(vals, []any{[]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}, int64(3)}) {
		t.Errorf("%#v", vals)
	}
	if r.RawValues() != nil || r.Next() || r.Err() != nil {
		t.Error("after the last row")
	}
	if _, err := New(db).Query(context.Background(), "SELECT ?4", nil); err == nil {
		t.Error("an unbindable read ran")
	}
}

type src struct {
	rows [][]any
	i    int
}

func (s *src) Next() bool    { s.i++; return s.i <= len(s.rows) }
func (s *src) Values() []any { return s.rows[s.i-1] }
func (s *src) Err() error    { return nil }

func TestCopyFromBatchesRows(t *testing.T) {
	db, d := open(t)
	rows := make([][]any, maxRowsPerInsert+1)
	for i := range rows {
		rows[i] = []any{int64(i), "x"}
	}
	n, err := NewPool(db).CopyFrom(context.Background(), "t", []string{"a", "b"}, &src{rows: rows})
	if err != nil || n != int64(2*len(rows)) {
		t.Fatal(n, err)
	}
	var inserts []string
	for _, q := range d.sent {
		if strings.HasPrefix(q, "INSERT") {
			inserts = append(inserts, q)
		}
	}
	if len(inserts) != 2 || !strings.HasSuffix(inserts[1], "VALUES (?, ?)") {
		t.Errorf("%d inserts", len(inserts))
	}
	if _, err := New(db).CopyFrom(context.Background(), "t", nil, &src{}); err == nil {
		t.Error("no columns")
	}
	if _, err := New(db).CopyFrom(context.Background(), "t", []string{"a"}, &src{rows: [][]any{{1, 2}}}); err == nil {
		t.Error("a short row")
	}
}

func TestBatchRunsInTurn(t *testing.T) {
	db, d := open(t)
	d.count = 1
	var seen []int64
	err := NewPool(db).Batch(context.Background(), []runtime.BatchOp{
		{SQL: "SELECT id, n FROM t", WantRows: true},
		{SQL: `DELETE FROM "t" WHERE "a" = ?1`, Args: []any{"x"}},
	}, func(i int, r runtime.Rows, n int64, err error) error {
		seen = append(seen, n)
		return err
	})
	if err != nil || !same(seen, []int64{0, 1}) {
		t.Error(seen, err)
	}
	stop := errors.New("stop")
	if err := New(db).Batch(context.Background(), []runtime.BatchOp{{SQL: "SELECT 1", WantRows: true}},
		func(int, runtime.Rows, int64, error) error { return stop }); err != stop {
		t.Error(err)
	}
	if err := New(db).Batch(context.Background(), []runtime.BatchOp{{SQL: `INSERT INTO t VALUES (?1)`, Args: []any{1}}},
		func(int, runtime.Rows, int64, error) error { return stop }); err != stop {
		t.Error(err)
	}
	d.fail = "boom"
	if err := New(db).Batch(context.Background(), []runtime.BatchOp{{SQL: "SELECT boom", WantRows: true}}, nil); err == nil {
		t.Error("a failed read")
	}
	if err := New(db).Batch(context.Background(), []runtime.BatchOp{{SQL: "INSERT boom"}}, nil); err == nil {
		t.Error("a failed write")
	}
}

func TestAUnitOfWorkSaysItCannotRollBack(t *testing.T) {
	db, _ := open(t)
	ctx := context.Background()
	p := NewPool(db)
	tx, err := p.StartTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO "t" ("a") VALUES (?1)`, []any{"x"}); err != nil {
		t.Fatal(err)
	}
	if r, err := tx.Query(ctx, "SELECT id, n FROM t", nil); err != nil {
		t.Fatal(err)
	} else {
		r.Close()
	}
	if err := tx.Batch(ctx, []runtime.BatchOp{{SQL: "INSERT INTO t VALUES (?1)", Args: []any{1}}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.CopyFrom(ctx, "t", []string{"a"}, &src{rows: [][]any{{1}}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); !errors.Is(err, ErrNoRollback) || !strings.Contains(err.Error(), "3 write(s)") {
		t.Errorf("rollback: %v", err)
	}
	if _, err := tx.Exec(ctx, "SELECT 1", nil); err != runtime.ErrTxDone {
		t.Error("a finished unit ran a write")
	}
	if _, err := tx.Query(ctx, "SELECT 1", nil); err != runtime.ErrTxDone {
		t.Error("a finished unit ran a read")
	}
	if err := tx.Batch(ctx, nil, nil); err != runtime.ErrTxDone {
		t.Error("batch")
	}
	if _, err := tx.CopyFrom(ctx, "t", []string{"a"}, &src{}); err != runtime.ErrTxDone {
		t.Error("copy")
	}
	if tx.Commit(ctx) != runtime.ErrTxDone || tx.Rollback(ctx) != runtime.ErrTxDone {
		t.Error("finished twice")
	}

	clean, _ := p.StartTx(ctx)
	if err := clean.Rollback(ctx); err != nil {
		t.Errorf("a unit that wrote nothing: %v", err)
	}
	ok, _ := p.StartTx(ctx)
	if err := ok.Commit(ctx); err != nil {
		t.Error(err)
	}
	b := []runtime.BatchOp{{SQL: "SELECT 1", WantRows: true}}
	if err := NewPool(db).Batch(ctx, b, nil); err != nil {
		t.Error(err)
	}
}

func dec(s string) runtime.Decimal {
	d, err := runtime.ParseDecimal(s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestSplitInsert(t *testing.T) {
	ins, ok := splitInsert(`INSERT INTO "t\"x" ("id", "a b") VALUES (?1, f(?2, 'a,b')), (?3, [?4, ?5])`)
	if !ok || ins.table != `t"x` || !same(ins.cols, []string{"id", "a b"}) ||
		!same(ins.rows, [][]string{{"?1", "f(?2, 'a,b')"}, {"?3", "[?4, ?5]"}}) {
		t.Errorf("%+v %v", ins, ok)
	}
	if ins, ok := splitInsert(`INSERT INTO t (a) VALUES (?1)`); !ok || ins.table != "t" || ins.cols[0] != "a" {
		t.Errorf("%+v", ins)
	}
	for _, q := range []string{
		`INSERT INTO "t" ("a") VALUES (?)`,
		`INSERT INTO "t" ("a") SELECT 1`,
		`INSERT INTO "t"`,
		`INSERT INTO "t" ("a", "b") VALUES (?1)`,
		`INSERT INTO "t" ("a") VALUES ?1`,
		`INSERT INTO "t" (f(a)) VALUES (?1)`,
		`INSERT INTO "t (a) VALUES (?1)`,
		`INSERT INTO  ("a") VALUES (?1)`,
		`SELECT 1`,
	} {
		if _, ok := splitInsert(q); ok {
			t.Errorf("%s was taken apart", q)
		}
	}
}

func TestCheckQueries(t *testing.T) {
	fresh := "SELECT 1"
	u := checkQuery("t", key{parts: []string{`"a"`, `(lower(b))`}, pred: `"d" IS NULL`}, fresh)
	for _, want := range []string{
		`SELECT tuple("a", (lower(b))) AS _storm_k FROM "t" WHERE tuple("a", (lower(b))) IN (SELECT tuple("a", (lower(b))) FROM (SELECT 1) WHERE isNotNull("a") AND isNotNull((lower(b))) AND ifNull(("d" IS NULL), false))`,
		`GROUP BY _storm_k HAVING count() > 1 LIMIT 1`,
	} {
		if !strings.Contains(u, want) {
			t.Errorf("%s\nlacks %s", u, want)
		}
	}
	if q := checkQuery("t", key{parts: []string{`"a"`}, nullsEqual: true}, fresh); !strings.HasSuffix(q, "SETTINGS transform_null_in = 1") ||
		strings.Contains(q, "isNotNull") {
		t.Error(q)
	}
	if q := checkQuery("t", key{parts: []string{`"a"`}, nullsEqual: true, kind: "unique"}, fresh); !strings.Contains(q, "WHERE 1") {
		t.Error(q)
	}
	f := checkQuery("t", key{kind: "foreign", parts: []string{`"p"`}, ref: "par", refParts: []string{`"id"`}}, fresh)
	if f != `SELECT 1 FROM (SELECT 1) WHERE isNotNull("p") AND tuple("p") NOT IN (SELECT tuple("id") FROM "par") LIMIT 1` {
		t.Error(f)
	}
}

func TestFreshRowsFillWhatTheInsertLeavesOut(t *testing.T) {
	tk := &tableKeys{cols: [][3]string{{"id", "UUID", ""}, {"at", "DateTime64(6, 'UTC')", "now64(6)"}, {"n", "Int32", ""}}}
	got := freshRows(tk, insert{cols: []string{"id"}, rows: [][]string{{"?1"}, {"?2"}}})
	want := `SELECT CAST(?1, 'UUID') AS "id", CAST((now64(6)), 'DateTime64(6, \'UTC\')') AS "at", ` +
		`CAST(defaultValueOfTypeName('Int32'), 'Int32') AS "n" UNION ALL SELECT CAST(?2, 'UUID') AS "id", ` +
		`CAST((now64(6)), 'DateTime64(6, \'UTC\')') AS "at", CAST(defaultValueOfTypeName('Int32'), 'Int32') AS "n"`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func keyRow(tbl, name, kind string, parts []string, ref string, refParts []string, onDelete string) []driver.Value {
	return []driver.Value{tbl, name, kind, parts, "", false, ref, refParts, onDelete}
}

func TestInsertChecks(t *testing.T) {
	db, d := open(t)
	ctx := context.Background()
	d.keys = [][]driver.Value{
		keyRow("t", "t_pkey", "primary", []string{`"id"`}, "", []string{}, ""),
		keyRow("t", "fk", "foreign", []string{`"a"`}, "p", []string{`"id"`}, ""),
	}
	const q = `INSERT INTO "t" ("id", "a") VALUES (?1, ?2)`
	if _, err := NewPool(db).Exec(ctx, q, []any{[16]byte{}, "x"}); err != nil {
		t.Fatal(err)
	}
	var checks int
	for _, s := range d.sent {
		if strings.HasPrefix(s, "SELECT 1 FROM") {
			checks++
		}
	}
	if checks != 2 {
		t.Errorf("%d checks: %q", checks, d.sent)
	}
	d.hit = true
	_, err := New(db).Exec(ctx, q, []any{[16]byte{}, "x"})
	var ce *runtime.ConstraintError
	if !errors.Is(err, runtime.ErrUniqueViolation) || !errors.As(err, &ce) || ce.Constraint != "t_pkey" ||
		!strings.Contains(errors.Unwrap(err).Error(), "ClickHouse enforces no keys") {
		t.Errorf("%v", err)
	}
	d.keys = d.keys[1:]
	if _, err := (Exec{DB: db}).Exec(ctx, q, []any{[16]byte{}, "x"}); !errors.Is(err, runtime.ErrForeignKeyViolation) {
		t.Errorf("%v", err)
	}
	d.fail = "SELECT 1 FROM"
	if _, err := (Exec{DB: db}).Exec(ctx, q, []any{[16]byte{}, "x"}); err == nil {
		t.Error("a failed check let the insert through")
	}
	for _, f := range []string{"system.tables", `"_storm_keys"`, "system.columns"} {
		d.fail = f
		if _, err := (Exec{DB: db}).Exec(ctx, q, []any{[16]byte{}, "x"}); err == nil {
			t.Errorf("a failed %s read let the insert through", f)
		}
	}
	d.fail = ""
	d.keys = [][]driver.Value{{"t", "bad"}}
	if _, err := (Exec{DB: db}).Exec(ctx, q, []any{[16]byte{}, "x"}); err == nil {
		t.Error("an unreadable catalogue row")
	}
}

func TestDeleteActions(t *testing.T) {
	db, d := open(t)
	ctx := context.Background()
	d.count = 1
	d.keys = [][]driver.Value{
		keyRow("kids", "fk_c", "foreign", []string{`"p"`}, "t", []string{`"id"`}, "CASCADE"),
		keyRow("pets", "fk_n", "foreign", []string{`"p"`, `"q"`}, "t", []string{`"id"`, `"k"`}, "SET NULL"),
		keyRow("t", "fk_self", "foreign", []string{`"up"`}, "t", []string{`"id"`}, "NO ACTION"),
	}
	if _, err := NewPool(db).Exec(ctx, `DELETE FROM "t" WHERE "id" = ?1`, []any{int64(1)}); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(d.sent, "\n")
	for _, want := range []string{
		`SELECT 1 FROM "t" WHERE tuple("up") IN (SELECT tuple("id") FROM "t" WHERE "id" = ?) AND NOT ("id" = ?) LIMIT 1`,
		`DELETE FROM "kids" WHERE tuple("p") IN (SELECT tuple("id") FROM "t" WHERE "id" = ?)`,
		`UPDATE "pets" SET "p" = NULL, "q" = NULL WHERE tuple("p", "q") IN (SELECT tuple("id", "k") FROM "t" WHERE "id" = ?)`,
		`DELETE FROM "t" WHERE "id" = ?`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("lacks %s", want)
		}
	}
	d.hit = true
	if _, err := NewPool(db).Exec(ctx, `DELETE FROM "t"`, nil); !errors.Is(err, runtime.ErrForeignKeyViolation) {
		t.Errorf("%v", err)
	}
	d.hit = false
	d.fail = `DELETE FROM "kids"`
	if _, err := NewPool(db).Exec(ctx, `DELETE FROM "t"`, nil); err == nil {
		t.Error("a failed cascade let the delete through")
	}
	d.fail = "SELECT 1 FROM"
	if _, err := NewPool(db).Exec(ctx, `DELETE FROM "t"`, nil); err == nil {
		t.Error("a failed restrict check let the delete through")
	}
	d.fail = "system.tables"
	if _, err := (Exec{DB: db}).Exec(ctx, `DELETE FROM "t"`, nil); err == nil {
		t.Error("a failed catalogue read let the delete through")
	}
	d.fail = ""
	if n, err := NewPool(db).Exec(ctx, `DELETE FROM t x WHERE 1`, nil); err != nil || n != 1 {
		t.Error(n, err)
	}
}

func TestUnquote(t *testing.T) {
	for in, want := range map[string]string{`"a\\\"b"`: `a\"b`, ` t `: "t"} {
		if got, ok := unquote(in); !ok || got != want {
			t.Errorf("%s: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", `"`, `"a"b`, "a b"} {
		if _, ok := unquote(in); ok {
			t.Errorf("%q", in)
		}
	}
}

// same compares by Go syntax, which is exact for the values these tests
// hold, and keeps reflect out of runtime/.
func same(a, b any) bool { return fmt.Sprintf("%#v", a) == fmt.Sprintf("%#v", b) }
