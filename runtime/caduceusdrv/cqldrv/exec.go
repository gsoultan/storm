// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gsoultan/storm/v2/runtime"
)

// Running a parsed statement: what goes to Cassandra, and what is finished
// here.

// maxKeys caps how many keys a WHERE may name before it is read as a scan:
// an IN list of more is read whole rather than one partition at a time.
const maxKeys = 256

// maxRetries is how often a row's write is tried again after another writer
// changed the row between the read and the write.
const maxRetries = 8

func instant() string { return time.Now().UTC().Format(TimestampFormat) }

func violation(kind error, t *table, name string) error {
	return &runtime.ConstraintError{Kind: kind, Constraint: name, Table: t.name}
}

// bindCols sets every identifier's column index from t.
func bindCols(n *node, t *table) error { return bindIn(n, []*table{t}, []string{""}, nil) }

// conjuncts flattens the top-level ANDs of a WHERE.
func conjuncts(n *node, out []*node) []*node {
	if n == nil {
		return out
	}
	if n.op == opAnd {
		return conjuncts(n.kids[1], conjuncts(n.kids[0], out))
	}
	return append(out, n)
}

// constant is a parameter's or a literal's value; ok is false for anything
// that depends on the row.
func constant(n *node, args []any) (any, bool) {
	switch n.op {
	case opLit:
		return n.lit, true
	case opParam:
		if n.arg <= len(args) {
			return args[n.arg-1], true
		}
	}
	return nil, false
}

// equality reads a conjunct as column = value, or column IN list.
func equality(c *node, args []any) (col int, vals []any, ok bool) {
	switch {
	case c.op == opBinary && c.text == "=":
		l, r := c.kids[0], c.kids[1]
		if l.op != opIdent {
			l, r = r, l
		}
		if l.op != opIdent {
			return 0, nil, false
		}
		v, ok := constant(r, args)
		if !ok {
			return 0, nil, false
		}
		return l.col, []any{v}, true
	case c.op == opIn && !c.not && c.kids[0].op == opIdent:
		v, ok := constant(c.kids[1], args)
		if !ok {
			return 0, nil, false
		}
		list, isList := v.([]any)
		if !isList {
			list = []any{v}
		}
		return c.kids[0].col, list, true
	}
	return 0, nil, false
}

// plan splits a WHERE into what Cassandra can be asked. keys are the primary
// keys the WHERE pins every key column of, or nil when it does not; eq are
// the other columns it pins to one value, which a scan filters on at the
// server.
func plan(t *table, where *node, args []any) (keys [][]any, keyed bool, eq map[int]any) {
	pinned := map[int][]any{}
	for _, c := range conjuncts(where, nil) {
		col, vals, ok := equality(c, args)
		if !ok {
			continue
		}
		if prev, seen := pinned[col]; seen && len(prev) <= len(vals) {
			continue
		}
		pinned[col] = vals
	}
	// A scan is filtered at the server on regular columns only: a part of
	// the partition key alone is not something every server will filter on.
	eq = map[int]any{}
	for col, vals := range pinned {
		if len(vals) == 1 && vals[0] != nil && !t.inKey(col) {
			eq[col] = vals[0]
		}
	}
	keys = [][]any{{}}
	for _, k := range t.pk {
		vals, ok := pinned[k]
		if !ok || len(keys)*len(vals) > maxKeys {
			return nil, false, eq
		}
		var next [][]any
		seen := map[string]bool{}
		for _, prefix := range keys {
			for _, v := range vals {
				if v == nil {
					continue
				}
				sv, err := toStore(t.kinds[k], v)
				if err != nil {
					continue
				}
				kk := append(append([]any(nil), prefix...), sv)
				id := keyID(kk)
				if !seen[id] {
					seen[id] = true
					next = append(next, kk)
				}
			}
		}
		keys = next
	}
	return keys, true, eq
}

// keyID is a stored key as one comparable string.
func keyID(k []any) string {
	var b strings.Builder
	for _, v := range k {
		lv, _ := toLite(v)
		b.WriteString(strconv.Itoa(rank(lv)))
		b.WriteByte(':')
		b.WriteString(strconv.Quote(text(lv)))
		b.WriteByte(';')
	}
	return b.String()
}

// fetch reads the rows of t that where may match: by key where it pins every
// key column, otherwise a scan the server filters by the columns the WHERE
// sets equal to one value. Every row is then held to the whole WHERE here.
func (p *Pool) fetch(ctx context.Context, t *table, where *node, args []any, now string) ([][]any, error) {
	keys, keyed, eq := plan(t, where, args)
	subs, err := p.subs(ctx, where, args, now)
	if err != nil {
		return nil, err
	}
	var out [][]any
	keep := func(vals []any) error {
		row := make([]any, len(vals))
		for i, v := range vals {
			lv, err := toLite(v)
			if err != nil {
				return err
			}
			row[i] = lv
		}
		if where != nil {
			v, err := eval(where, env{row, args, now, nil, subs})
			if err != nil {
				return err
			}
			if truth(v) != 1 {
				return nil
			}
		}
		out = append(out, row)
		return nil
	}
	if keyed {
		q := t.selectAll() + t.byKey()
		for _, k := range keys {
			if err := p.each(ctx, q, k, keep); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	q, qargs := t.selectAll(), []any(nil)
	if len(eq) > 0 {
		cols := make([]int, 0, len(eq))
		for c := range eq {
			cols = append(cols, c)
		}
		sort.Ints(cols)
		var w []string
		for _, c := range cols {
			v, err := toStore(t.kinds[c], eq[c])
			if err != nil {
				continue
			}
			w = append(w, ident(t.cols[c])+" = ?")
			qargs = append(qargs, v)
		}
		if len(w) > 0 {
			q += " WHERE " + strings.Join(w, " AND ") + " ALLOW FILTERING"
		}
	}
	if err := p.each(ctx, q, qargs, keep); err != nil {
		return nil, err
	}
	return out, nil
}

// each runs a read and hands every row to f.
func (p *Pool) each(ctx context.Context, q string, args []any, f func([]any) error) error {
	it := p.s.Query(ctx, q, args...)
	for it.Next() {
		vals, err := it.Values()
		if err == nil {
			err = f(vals)
		}
		if err != nil {
			it.Close()
			return err
		}
	}
	return it.Close()
}

// lwt runs a lightweight transaction and reports whether it applied.
func (p *Pool) lwt(ctx context.Context, q string, args []any) (bool, error) {
	it := p.s.Query(ctx, q, args...)
	if !it.Next() {
		if err := it.Close(); err != nil {
			return false, err
		}
		return false, errors.New("cqldrv: a lightweight transaction answered nothing")
	}
	vals, err := it.Values()
	it.Close()
	if err != nil {
		return false, err
	}
	applied, _ := vals[0].(bool)
	return applied, nil
}

func (p *Pool) query(ctx context.Context, q string, args []any) (runtime.Rows, error) {
	st, t, err := p.bound(ctx, q)
	if err != nil {
		return nil, err
	}
	if st.kind != kSelect {
		return nil, errors.New("cqldrv: Query was given a write: " + q)
	}
	vals, err := p.read(ctx, st, t, liteArgs(args), instant())
	if err != nil {
		return nil, err
	}
	return &rows{vals: vals}, nil
}

// read runs a bound SELECT and returns its rows as the statement projects
// them.
func (p *Pool) read(ctx context.Context, st *stmt, t *table, args []any, now string) ([][]any, error) {
	var (
		found [][]any
		err   error
	)
	// Rows that are already the outputs: a union's, or an aggregation's.
	projected := len(st.branches) > 0 || len(st.aggs) > 0 || len(st.group) > 0 || st.having != nil
	switch {
	case len(st.branches) > 0:
		found, err = p.union(ctx, st, args, now)
	case st.rdir != 0:
		found, err = p.traverse(ctx, st, t, args, now)
	case st.outs != nil || len(st.jt) > 0:
		found, err = p.cross(ctx, st, t, args, now)
	default:
		found, err = p.fetch(ctx, t, st.where, args, now)
	}
	if err != nil {
		return nil, err
	}
	if st.sel == selCount {
		return [][]any{{int64(len(found))}}, nil
	}
	if len(st.branches) == 0 && projected {
		if found, err = group(st, found, args, now); err != nil {
			return nil, err
		}
	}
	if len(st.order) > 0 {
		if err := order(st, found, args, now); err != nil {
			return nil, err
		}
	}
	if st.per != "" {
		if found, err = perLimit(st, t, found, args); err != nil {
			return nil, err
		}
	} else {
		lo, hi, err := window(st, len(found), args)
		if err != nil {
			return nil, err
		}
		found = found[lo:hi]
	}
	out := make([][]any, len(found))
	for i, r := range found {
		switch {
		case st.sel == selOne:
			out[i] = []any{int64(1)}
		case projected:
			out[i] = r
		case st.outs != nil:
			v := make([]any, len(st.outs))
			for j, o := range st.outs {
				if v[j], err = eval(o, mkEnv(r, args, now)); err != nil {
					return nil, err
				}
			}
			out[i] = v
		default:
			v := make([]any, len(st.cols))
			for j, c := range st.cols {
				v[j] = r[t.index[c]]
			}
			out[i] = v
		}
	}
	return out, nil
}

// root is a traversal's `key IN ?n`, the conjunct that reads its roots.
func root(st *stmt) *node {
	for _, c := range conjuncts(st.where, nil) {
		if c.op == opIn && !c.not && c.kids[0].op == opIdent && c.kids[1].op == opParam {
			return c
		}
	}
	return nil
}

// traverse reads a self-reference's descendants or ancestors, as
// PostgreSQL's WITH RECURSIVE does with a path array for its cycle guard:
// the roots at depth 1, then one read per level for the rows linked to the
// level's, each kept unless its key is already on the path that reached it.
// The rest of the WHERE (the live rows) holds at every level.
func (p *Pool) traverse(ctx context.Context, st *stmt, t *table, args []any, now string) ([][]any, error) {
	in := root(st)
	var rest []*node
	for _, c := range conjuncts(st.where, nil) {
		if c != in {
			rest = append(rest, c)
		}
	}
	depth, err := eval(st.rdepth, mkEnv(nil, args, now))
	if err != nil {
		return nil, err
	}
	deepest, _, isInt, _ := number(depth)
	if !isInt || deepest < 1 {
		return nil, errors.New("cqldrv: a traversal's depth is a positive integer")
	}
	key, parent := in.kids[0].col, t.index[st.rparent]
	level, err := p.fetch(ctx, t, st.where, args, now)
	if err != nil {
		return nil, err
	}
	paths := make([]map[string]bool, len(level))
	for i, r := range level {
		paths[i] = map[string]bool{keyID([]any{r[key]}): true}
	}
	out := append([][]any(nil), level...)
	// Down, a child's parent is a level row's key; up, a level row's parent
	// is the next row's key.
	from, to := key, parent
	if st.rdir == 2 {
		from, to = parent, key
	}
	for d := int64(1); d < deepest && len(level) > 0; d++ {
		var keys []any
		seen := map[string]bool{}
		for _, r := range level {
			if k := keyID([]any{r[from]}); r[from] != nil && !seen[k] {
				seen[k] = true
				keys = append(keys, r[from])
			}
		}
		if len(keys) == 0 {
			break
		}
		link := &node{op: opIn, kids: []*node{{op: opIdent, text: t.cols[to], col: to}, {op: opLit, lit: keys}}}
		found, err := p.fetch(ctx, t, and(append(append([]*node{}, rest...), link)), args, now)
		if err != nil {
			return nil, err
		}
		by := map[string][][]any{}
		for _, r := range found {
			k := keyID([]any{r[to]})
			by[k] = append(by[k], r)
		}
		var next [][]any
		var nextPaths []map[string]bool
		for i, r := range level {
			for _, c := range by[keyID([]any{r[from]})] {
				ck := keyID([]any{c[key]})
				if paths[i][ck] {
					continue
				}
				path := make(map[string]bool, len(paths[i])+1)
				for k := range paths[i] {
					path[k] = true
				}
				path[ck] = true
				next, nextPaths = append(next, c), append(nextPaths, path)
			}
		}
		out = append(out, next...)
		level, paths = next, nextPaths
	}
	return out, nil
}

// union reads every branch of a UNION and appends their rows, in branch
// order; UNION without ALL keeps the first of each set of equal rows.
func (p *Pool) union(ctx context.Context, st *stmt, args []any, now string) ([][]any, error) {
	var out [][]any
	seen := map[string]bool{}
	for _, br := range st.branches {
		t, err := p.table(ctx, br.table)
		if err != nil {
			return nil, err
		}
		got, err := p.read(ctx, br, t, args, now)
		if err != nil {
			return nil, err
		}
		for _, r := range got {
			if st.distinct {
				k := keyID(r)
				if seen[k] {
					continue
				}
				seen[k] = true
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// group folds the rows an aggregation read into its output rows, one per
// group in the order each group is first met, with the HAVING applied. With
// no GROUP BY the whole read is one group, so there is a row however few rows
// were read.
func group(st *stmt, found [][]any, args []any, now string) ([][]any, error) {
	at := map[string]int{}
	var firsts [][]any
	var accs [][]acc
	for _, r := range found {
		e := mkEnv(r, args, now)
		keys := make([]any, len(st.group))
		for i, g := range st.group {
			v, err := eval(g, e)
			if err != nil {
				return nil, err
			}
			keys[i] = v
		}
		k := keyID(keys)
		i, ok := at[k]
		if !ok {
			i = len(firsts)
			at[k] = i
			firsts, accs = append(firsts, r), append(accs, make([]acc, len(st.aggs)))
		}
		for j, a := range st.aggs {
			if err := accs[i][j].add(a, e); err != nil {
				return nil, err
			}
		}
	}
	if len(st.group) == 0 && len(firsts) == 0 {
		firsts, accs = append(firsts, nil), append(accs, make([]acc, len(st.aggs)))
	}
	var out [][]any
	for i, r := range firsts {
		res := make([]any, len(st.aggs))
		for j, a := range st.aggs {
			res[j] = accs[i][j].result(a)
		}
		e := mkEnv(r, args, now)
		e[5] = res
		if st.having != nil {
			h, err := eval(st.having, e)
			if err != nil {
				return nil, err
			}
			if truth(h) != 1 {
				continue
			}
		}
		v := make([]any, len(st.outs))
		for j, o := range st.outs {
			var err error
			if v[j], err = eval(o, e); err != nil {
				return nil, err
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// acc is one aggregate's running result over one group.
type acc struct {
	n    int64           // the values counted
	v    any             // the sum, the least or the greatest so far
	seen map[string]bool // a DISTINCT aggregate's values so far
}

// add folds the row e holds into a, if a's FILTER passes it and its argument
// is not NULL (count(*) counts every row).
func (a *acc) add(n *node, e env) error {
	if len(n.kids) > 1 {
		f, err := eval(n.kids[1], e)
		if err != nil {
			return err
		}
		if truth(f) != 1 {
			return nil
		}
	}
	var v any = int64(1)
	if n.kids[0].op != opStar {
		var err error
		if v, err = eval(n.kids[0], e); err != nil || v == nil {
			return err
		}
	}
	if n.not {
		k := keyID([]any{v})
		if a.seen[k] {
			return nil
		}
		if a.seen == nil {
			a.seen = map[string]bool{}
		}
		a.seen[k] = true
	}
	a.n++
	switch n.text {
	case "SUM", "AVG":
		if a.v == nil {
			a.v = v
			return nil
		}
		s, err := arith("+", a.v, v)
		a.v = s
		return err
	case "MIN":
		if a.v == nil || compare(v, a.v) < 0 {
			a.v = v
		}
	case "MAX":
		if a.v == nil || compare(v, a.v) > 0 {
			a.v = v
		}
	}
	return nil
}

// result is a's value: a count is never NULL; the rest are NULL over no
// values, as in SQL; an average is a double.
func (a *acc) result(n *node) any {
	switch n.text {
	case "COUNT":
		return a.n
	case "AVG":
		if a.n == 0 {
			return nil
		}
		i, f, isInt, _ := number(a.v)
		if isInt {
			f = float64(i)
		}
		return f / float64(a.n)
	}
	return a.v
}

// perLimit keeps, in order, the first LIMIT rows for each value of st.per.
func perLimit(st *stmt, t *table, found [][]any, args []any) ([][]any, error) {
	_, n, err := window(st, int(^uint(0)>>1), args)
	if err != nil {
		return nil, err
	}
	c := t.index[st.per]
	seen := map[string]int{}
	out := found[:0]
	for _, r := range found {
		k := keyID([]any{r[c]})
		if seen[k] < n {
			seen[k]++
			out = append(out, r)
		}
	}
	return out, nil
}

func liteArgs(args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = lite(a)
	}
	return out
}

// order sorts rows by the ORDER BY, NULLs placed as each term says.
func order(st *stmt, found [][]any, args []any, now string) error {
	keys := make([][]any, len(found))
	for i, r := range found {
		keys[i] = make([]any, len(st.order))
		for j, o := range st.order {
			v, err := eval(o, mkEnv(r, args, now))
			if err != nil {
				return err
			}
			keys[i][j] = v
		}
	}
	idx := make([]int, len(found))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		ka, kb := keys[idx[a]], keys[idx[b]]
		for j := range st.order {
			x, y := ka[j], kb[j]
			var c int
			switch {
			case x == nil && y == nil:
				continue
			case x == nil, y == nil:
				c = 1
				if x == nil == st.nulls[j] {
					c = -1
				}
				return c < 0
			default:
				c = compare(x, y)
			}
			if st.desc[j] {
				c = -c
			}
			if c != 0 {
				return c < 0
			}
		}
		return false
	})
	sorted := make([][]any, len(found))
	for i, j := range idx {
		sorted[i] = found[j]
	}
	copy(found, sorted)
	return nil
}

// window is the LIMIT and OFFSET as a slice of n rows.
func window(st *stmt, n int, args []any) (lo, hi int, err error) {
	hi = n
	if st.offset != nil {
		v, err := eval(st.offset, mkEnv(nil, args, ""))
		if err != nil {
			return 0, 0, err
		}
		if o, _, isInt, ok := number(v); ok && isInt && o > 0 {
			lo = min(int(o), n)
		}
	}
	if st.limit != nil {
		v, err := eval(st.limit, mkEnv(nil, args, ""))
		if err != nil {
			return 0, 0, err
		}
		if l, _, isInt, ok := number(v); ok && isInt && l >= 0 {
			hi = min(lo+int(l), n)
		}
	}
	return lo, hi, nil
}

func (p *Pool) exec(ctx context.Context, q string, args []any) (int64, error) {
	st, t, err := p.bound(ctx, q)
	if err != nil {
		return 0, err
	}
	args = liteArgs(args)
	now := instant()
	switch st.kind {
	case kInsert:
		var n int64
		for _, r := range st.rows {
			row := make([]any, len(t.cols))
			set := make([]bool, len(t.cols))
			for i, c := range st.cols {
				v, err := eval(r[i], mkEnv(nil, args, now))
				if err != nil {
					return n, err
				}
				j := t.index[c]
				row[j], set[j] = v, true
			}
			if err := p.insert(ctx, t, row, set, now); err != nil {
				return n, err
			}
			n++
		}
		return n, nil
	case kUpdate:
		return p.update(ctx, t, st, args, now)
	case kDelete:
		found, err := p.fetch(ctx, t, st.where, args, now)
		if err != nil {
			return 0, err
		}
		var n int64
		for _, r := range found {
			ok, err := p.remove(ctx, t, r, now)
			if err != nil {
				return n, err
			}
			if ok {
				n++
			}
		}
		return n, nil
	}
	return 0, errors.New("cqldrv: Exec was given a read: " + q)
}

// insert writes one new row: its defaults filled, its keys checked, and the
// row written only if its primary key is not already taken.
func (p *Pool) insert(ctx context.Context, t *table, row []any, set []bool, now string) error {
	for i, d := range t.defs {
		if set[i] || d == nil {
			continue
		}
		v, err := eval(d, mkEnv(nil, nil, now))
		if err != nil {
			return err
		}
		row[i] = v
	}
	if err := t.derive(row, now); err != nil {
		return err
	}
	if err := t.holds(row, now); err != nil {
		return err
	}
	if err := p.check(ctx, t, row, nil); err != nil {
		return err
	}
	vals := make([]any, len(t.cols))
	marks := make([]string, len(t.cols))
	names := make([]string, len(t.cols))
	for i, v := range row {
		sv, err := toStore(t.kinds[i], v)
		if err != nil {
			return errors.New(err.Error() + " (" + t.name + "." + t.cols[i] + ")")
		}
		vals[i], marks[i], names[i] = sv, "?", ident(t.cols[i])
	}
	q := "INSERT INTO " + ident(t.name) + " (" + strings.Join(names, ", ") + ") VALUES (" +
		strings.Join(marks, ", ") + ") IF NOT EXISTS"
	applied, err := p.lwt(ctx, q, vals)
	if err != nil {
		return err
	}
	if !applied {
		return violation(runtime.ErrUniqueViolation, t, t.name+"_pkey")
	}
	return nil
}

// check holds row to t's rules: NOT NULL, its unique keys and its foreign
// keys. old is the row as it stood before an update, or nil for an insert;
// a key whose values did not change is not checked again.
func (p *Pool) check(ctx context.Context, t *table, row, old []any) error {
	for i, nn := range t.notnull {
		if nn && row[i] == nil {
			return &runtime.ConstraintError{Kind: runtime.ErrNotNullViolation, Table: t.name, Column: t.cols[i]}
		}
	}
	for _, k := range t.uniques {
		vals, ok := k.values(row)
		if !ok || t.isKey(k.cols) || old != nil && unchanged(k, row, old) {
			continue
		}
		found, err := p.lookup(ctx, t, k.cols, vals, k.live)
		if err != nil {
			return err
		}
		for _, r := range found {
			if !sameKey(t, r, row) {
				return violation(runtime.ErrUniqueViolation, t, k.name)
			}
		}
	}
	for _, k := range t.fks {
		vals, ok := k.values(row)
		if !ok || old != nil && unchanged(k, row, old) {
			continue
		}
		found, err := p.lookup(ctx, k.ref, k.refCols, vals, -1)
		if err != nil {
			return err
		}
		if len(found) == 0 && !(k.ref == t && selfMatch(k, row)) {
			return violation(runtime.ErrForeignKeyViolation, t, k.name)
		}
	}
	return nil
}

func selfMatch(k *key, row []any) bool {
	for i, c := range k.cols {
		if compare(row[c], row[k.refCols[i]]) != 0 {
			return false
		}
	}
	return true
}

func unchanged(k *key, row, old []any) bool {
	for _, c := range k.cols {
		if !same(row[c], old[c]) {
			return false
		}
	}
	if k.live >= 0 && (row[k.live] == nil) != (old[k.live] == nil) {
		return false
	}
	return true
}

func sameKey(t *table, a, b []any) bool {
	for _, k := range t.pk {
		if !same(a[k], b[k]) {
			return false
		}
	}
	return true
}

// same reports whether two held values are one value, NULL equal to NULL.
func same(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return rank(a) == rank(b) && compare(a, b) == 0
}

// lookup reads the rows of t whose cols equal vals — among the live rows only
// where live is a column.
func (p *Pool) lookup(ctx context.Context, t *table, cols []int, vals []any, live int) ([][]any, error) {
	var where *node
	args := make([]any, 0, len(cols))
	for i, c := range cols {
		var cond *node
		if vals[i] == nil {
			cond = &node{op: opIsNull, kids: []*node{{op: opIdent, col: c, text: t.cols[c]}}}
		} else {
			args = append(args, vals[i])
			cond = &node{op: opBinary, text: "=", kids: []*node{
				{op: opIdent, col: c, text: t.cols[c]}, {op: opParam, arg: len(args)}}}
		}
		if where == nil {
			where = cond
		} else {
			where = &node{op: opAnd, kids: []*node{where, cond}}
		}
	}
	if live >= 0 {
		where = &node{op: opAnd, kids: []*node{where,
			{op: opIsNull, kids: []*node{{op: opIdent, col: live, text: t.cols[live]}}}}}
	}
	return p.fetch(ctx, t, where, args, "")
}

func (p *Pool) update(ctx context.Context, t *table, st *stmt, args []any, now string) (int64, error) {
	found, err := p.fetch(ctx, t, st.where, args, now)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, old := range found {
		ok, err := p.updateRow(ctx, t, st, args, now, old)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// updateRow applies st's assignments to one row it matched, as a lightweight
// transaction conditioned on the row still holding what was read in every
// column the statement reads or writes. If another writer got there first, the
// row is read again and, if it still matches, the write is tried again.
func (p *Pool) updateRow(ctx context.Context, t *table, st *stmt, args []any, now string, old []any) (bool, error) {
	watched := map[int]bool{}
	for _, c := range st.cols {
		watched[t.index[c]] = true
	}
	walk(st.where, func(x *node) {
		if x.op == opIdent {
			watched[x.col] = true
		}
	})
	for _, s := range st.sets {
		walk(s, func(x *node) {
			if x.op == opIdent {
				watched[x.col] = true
			}
		})
	}
	for _, k := range t.pk {
		delete(watched, k)
	}
	for try := 0; ; try++ {
		row := append([]any(nil), old...)
		for i, c := range st.cols {
			v, err := eval(st.sets[i], mkEnv(old, args, now))
			if err != nil {
				return false, err
			}
			row[t.index[c]] = v
		}
		if err := t.derive(row, now); err != nil {
			return false, err
		}
		if err := t.holds(row, now); err != nil {
			return false, err
		}
		t.deps(row, old, watched)
		for _, k := range t.pk {
			delete(watched, k)
		}
		for _, k := range t.pk {
			if !same(row[k], old[k]) {
				return false, errors.New("cqldrv: " + t.name + "." + t.cols[k] +
					" is part of the primary key, which Cassandra cannot change in place")
			}
		}
		if err := p.check(ctx, t, row, old); err != nil {
			return false, err
		}
		if err := p.restrictRefs(ctx, t, row, old); err != nil {
			return false, err
		}
		var sets, conds []string
		var vals, condVals []any
		for i := range t.cols {
			if watched[i] {
				ov, err := toStore(t.kinds[i], old[i])
				if err != nil {
					return false, err
				}
				conds, condVals = append(conds, ident(t.cols[i])+" = ?"), append(condVals, ov)
			}
			if same(row[i], old[i]) {
				continue
			}
			nv, err := toStore(t.kinds[i], row[i])
			if err != nil {
				return false, errors.New(err.Error() + " (" + t.name + "." + t.cols[i] + ")")
			}
			sets, vals = append(sets, ident(t.cols[i])+" = ?"), append(vals, nv)
		}
		if len(sets) == 0 {
			return true, nil
		}
		keyVals, err := t.keyOf(old)
		if err != nil {
			return false, err
		}
		q := "UPDATE " + ident(t.name) + " SET " + strings.Join(sets, ", ") + t.byKey()
		if len(conds) > 0 {
			q += " IF " + strings.Join(conds, " AND ")
		} else {
			q += " IF EXISTS"
		}
		applied, err := p.lwt(ctx, q, append(append(vals, keyVals...), condVals...))
		if err != nil || applied {
			return applied, err
		}
		if try == maxRetries {
			return false, errors.New("cqldrv: " + t.name + ": a row kept changing under an update; gave up after " +
				strconv.Itoa(maxRetries) + " tries")
		}
		again, err := p.reread(ctx, t, old, st.where, args, now)
		if err != nil || again == nil {
			return false, err
		}
		old = again
	}
}

// reread reads a row by its key again, and returns it if it still matches
// where, or nil.
func (p *Pool) reread(ctx context.Context, t *table, old []any, where *node, args []any, now string) ([]any, error) {
	keyWhere, keyArgs := keyPredicate(t, old)
	found, err := p.fetch(ctx, t, keyWhere, keyArgs, now)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	if where != nil {
		subs, err := p.subs(ctx, where, args, now)
		if err != nil {
			return nil, err
		}
		v, err := eval(where, env{found[0], args, now, nil, subs})
		if err != nil || truth(v) != 1 {
			return nil, err
		}
	}
	return found[0], nil
}

func keyPredicate(t *table, row []any) (*node, []any) {
	var where *node
	args := make([]any, len(t.pk))
	for i, k := range t.pk {
		args[i] = row[k]
		cond := &node{op: opBinary, text: "=", kids: []*node{
			{op: opIdent, col: k, text: t.cols[k]}, {op: opParam, arg: i + 1}}}
		if where == nil {
			where = cond
		} else {
			where = &node{op: opAnd, kids: []*node{where, cond}}
		}
	}
	return where, args
}

// restrictRefs refuses an update that changes the referenced columns of a row
// another row still references: ON UPDATE NO ACTION, the only action storm
// generates for Cassandra.
func (p *Pool) restrictRefs(ctx context.Context, t *table, row, old []any) error {
	for _, k := range t.refs {
		changed := false
		vals := make([]any, len(k.refCols))
		for i, c := range k.refCols {
			vals[i] = old[c]
			if !same(row[c], old[c]) {
				changed = true
			}
			if old[c] == nil {
				changed = false
				break
			}
		}
		if !changed {
			continue
		}
		found, err := p.lookup(ctx, k.table, k.cols, vals, -1)
		if err != nil {
			return err
		}
		if len(found) > 0 {
			return violation(runtime.ErrForeignKeyViolation, k.table, k.name)
		}
	}
	return nil
}

// remove deletes one row it matched, after performing the ON DELETE action
// of every foreign key that references it. It reports whether the row was
// still there to delete.
func (p *Pool) remove(ctx context.Context, t *table, row []any, now string) (bool, error) {
	for _, k := range t.refs {
		vals := make([]any, len(k.refCols))
		skip := false
		for i, c := range k.refCols {
			vals[i] = row[c]
			skip = skip || row[c] == nil
		}
		if skip {
			continue
		}
		children, err := p.lookup(ctx, k.table, k.cols, vals, -1)
		if err != nil {
			return false, err
		}
		for _, child := range children {
			if k.table == t && sameKey(t, child, row) {
				continue
			}
			switch k.del {
			case "CASCADE":
				if _, err := p.remove(ctx, k.table, child, now); err != nil {
					return false, err
				}
			case "SET NULL":
				if err := p.setNull(ctx, k, child); err != nil {
					return false, err
				}
			default:
				return false, violation(runtime.ErrForeignKeyViolation, k.table, k.name)
			}
		}
	}
	keyVals, err := t.keyOf(row)
	if err != nil {
		return false, err
	}
	return p.lwt(ctx, "DELETE FROM "+ident(t.name)+t.byKey()+" IF EXISTS", keyVals)
}

// setNull clears a referencing row's foreign key columns.
func (p *Pool) setNull(ctx context.Context, k *key, child []any) error {
	t := k.table
	sets := make([]string, len(k.cols))
	for i, c := range k.cols {
		if t.notnull[c] {
			return &runtime.ConstraintError{Kind: runtime.ErrNotNullViolation, Table: t.name, Column: t.cols[c]}
		}
		sets[i] = ident(t.cols[c]) + " = null"
	}
	keyVals, err := t.keyOf(child)
	if err != nil {
		return err
	}
	_, err = p.lwt(ctx, "UPDATE "+ident(t.name)+" SET "+strings.Join(sets, ", ")+t.byKey()+" IF EXISTS", keyVals)
	return err
}

// copyFrom inserts each row the source yields.
func (p *Pool) copyFrom(ctx context.Context, name string, cols []string, src runtime.CopySource) (int64, error) {
	t, err := p.table(ctx, name)
	if err != nil {
		return 0, err
	}
	idx, err := t.colsOf(cols)
	if err != nil {
		return 0, err
	}
	var n int64
	for src.Next() {
		vals := src.Values()
		if len(vals) != len(cols) {
			return n, errors.New("cqldrv: CopyFrom into " + name + ": a row has " + strconv.Itoa(len(vals)) +
				" values for " + strconv.Itoa(len(cols)) + " columns")
		}
		row := make([]any, len(t.cols))
		set := make([]bool, len(t.cols))
		for i, c := range idx {
			row[c], set[c] = lite(vals[i]), true
		}
		if err := p.insert(ctx, t, row, set, instant()); err != nil {
			return n, err
		}
		n++
	}
	return n, src.Err()
}
