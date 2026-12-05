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
)

// sub is one EXISTS, read once for the statement that holds it: the inner
// table's rows that pass the part of its WHERE that does not look outside,
// grouped by the inner columns its WHERE sets equal to outer ones.
type sub struct {
	outer  []int // the outer row's columns, in the order of the group key
	rest   *node // what of the WHERE is left to evaluate per pair, or nil
	groups map[string][][]any
}

// match reports whether any inner row goes with outer.
func (s *sub) match(outer []any, e env) (any, error) {
	k := make([]any, len(s.outer))
	for i, c := range s.outer {
		if outer[c] == nil {
			return int64(0), nil // = NULL holds for no row
		}
		k[i] = outer[c]
	}
	for _, r := range s.groups[keyID(k)] {
		if s.rest == nil {
			return int64(1), nil
		}
		v, err := eval(s.rest, env{r, e[1], e[2], outer, nil})
		if err != nil {
			return nil, err
		}
		if truth(v) == 1 {
			return int64(1), nil
		}
	}
	return int64(0), nil
}

// outside reports whether n reads the outer row.
func outside(n *node) bool {
	found := false
	walk(n, func(x *node) { found = found || x.op == opIdent && x.arg == 1 })
	return found
}

// and joins conjuncts back into one predicate, or nil for none.
func and(ns []*node) *node {
	var out *node
	for _, n := range ns {
		if out == nil {
			out = n
		} else {
			out = &node{op: opAnd, kids: []*node{out, n}}
		}
	}
	return out
}

// subs reads every EXISTS directly in where, keyed by its node.
func (p *Pool) subs(ctx context.Context, where *node, args []any, now string) (map[*node]*sub, error) {
	var found []*node
	walk(where, func(x *node) {
		if x.op == opExists {
			found = append(found, x)
		}
	})
	if len(found) == 0 {
		return nil, nil
	}
	out := make(map[*node]*sub, len(found))
	for _, n := range found {
		s := &sub{groups: map[string][][]any{}}
		var inner []int
		var own, rest []*node
		for _, c := range conjuncts(n.kids[0], nil) {
			switch {
			case !outside(c):
				own = append(own, c)
			case c.op == opBinary && c.text == "=" && c.kids[0].op == opIdent && c.kids[1].op == opIdent &&
				c.kids[0].arg != c.kids[1].arg:
				in, out := c.kids[0], c.kids[1]
				if in.arg == 1 {
					in, out = out, in
				}
				inner, s.outer = append(inner, in.col), append(s.outer, out.col)
			default:
				rest = append(rest, c)
			}
		}
		s.rest = and(rest)
		rows, err := p.fetch(ctx, n.tab, and(own), args, now)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			k := make([]any, len(inner))
			skip := false
			for i, c := range inner {
				k[i] = r[c]
				skip = skip || r[c] == nil
			}
			if !skip {
				id := keyID(k)
				s.groups[id] = append(s.groups[id], r)
			}
		}
		out[n] = s
	}
	return out, nil
}

// bindIn sets every identifier's column from the tables in scope, innermost
// first: a qualified name is the table whose alias (or, unaliased, whose
// name) it is, an unqualified one the innermost. look finds an EXISTS's
// table, or is nil where there can be none.
func bindIn(n *node, tabs []*table, aliases []string, look func(string) (*table, error)) error {
	if n == nil {
		return nil
	}
	switch n.op {
	case opIdent:
		at := 0
		if q, _ := n.lit.(string); q != "" {
			at = -1
			for i, t := range tabs {
				if aliases[i] == q || aliases[i] == "" && t.name == q {
					at = i
					break
				}
			}
			if at < 0 {
				return errors.New("cqldrv: no table " + q + " in scope for " + q + "." + n.text)
			}
		}
		t := tabs[at]
		i, ok := t.index[n.text]
		if !ok {
			return errors.New("cqldrv: " + t.name + " has no column " + n.text)
		}
		n.col, n.arg = i, at
		return nil
	case opExists:
		if look == nil || len(tabs) > 1 {
			return errors.New("cqldrv: an EXISTS is run only in a statement's own WHERE")
		}
		t, err := look(n.text)
		if err != nil {
			return err
		}
		n.tab = t
		a, _ := n.lit.(string)
		return bindIn(n.kids[0], append([]*table{t}, tabs...), append([]string{a}, aliases...), nil)
	}
	for _, k := range n.kids {
		if err := bindIn(k, tabs, aliases, look); err != nil {
			return err
		}
	}
	return nil
}

// Cross-table reads: a declared join, or a read that projects expressions.
//
// The row such a statement is evaluated against is every table's row side by
// side, in FROM-then-JOIN order; offs are where each table's columns start.

// joined is st's tables, in order, and where each one's columns start.
func joined(st *stmt, t *table) (tabs []*table, aliases []string, offs []int) {
	tabs = append([]*table{t}, st.jt...)
	aliases = append([]string{st.alias}, st.jalias...)
	at := 0
	for _, x := range tabs {
		offs = append(offs, at)
		at += len(x.cols)
	}
	return tabs, aliases, offs
}

// bindJoin sets every identifier's column in the side-by-side row: a
// qualified name is the table whose alias (or, unaliased, whose name) it is;
// an unqualified one is the one table that has the column.
func bindJoin(n *node, tabs []*table, aliases []string, offs []int) error {
	var err error
	walk(n, func(x *node) {
		if err != nil {
			return
		}
		switch x.op {
		case opExists:
			err = errors.New("cqldrv: an EXISTS is not run in a cross-table read")
		case opIdent:
			q, _ := x.lit.(string)
			at := -1
			for i, t := range tabs {
				if q != "" && (aliases[i] == q || aliases[i] == "" && t.name == q) {
					at = i
					break
				}
				if _, ok := t.index[x.text]; q == "" && ok {
					if at >= 0 {
						err = errors.New("cqldrv: the column " + x.text + " is in more than one table; qualify it")
						return
					}
					at = i
				}
			}
			if at < 0 {
				err = errors.New("cqldrv: no table in the read has " + q + "." + x.text)
				return
			}
			c, ok := tabs[at].index[x.text]
			if !ok {
				err = errors.New("cqldrv: " + tabs[at].name + " has no column " + x.text)
				return
			}
			x.col, x.arg = offs[at]+c, 0
		}
	})
	return err
}

// within reports whether n reads only the columns in [lo, hi) of the row.
func within(n *node, lo, hi int) bool {
	ok := true
	walk(n, func(x *node) {
		ok = ok && (x.op != opIdent || x.col >= lo && x.col < hi) && x.op != opExists
	})
	return ok
}

// local is n with its columns moved back by off, for a read of one table.
func local(n *node, off int) *node {
	c := cloneNode(n)
	walk(c, func(x *node) {
		if x.op == opIdent {
			x.col -= off
		}
	})
	return c
}

// cross runs a cross-table read: the FROM table read by the WHERE's own
// predicates on it, then each JOIN in turn, its table read by the keys the
// rows so far hold where the ON sets one of its columns equal to one of
// theirs, and hash-joined on that pair; then the WHERE, the ORDER BY and the
// window over the joined rows.
func (p *Pool) cross(ctx context.Context, st *stmt, t *table, args []any, now string) ([][]any, error) {
	tabs, _, offs := joined(st, t)
	width := offs[len(offs)-1] + len(tabs[len(tabs)-1].cols)
	var own []*node
	for _, c := range conjuncts(st.where, nil) {
		if within(c, 0, len(t.cols)) {
			own = append(own, c)
		}
	}
	base, err := p.fetch(ctx, t, and(own), args, now)
	if err != nil {
		return nil, err
	}
	rows := make([][]any, len(base))
	for i, r := range base {
		rows[i] = make([]any, width)
		copy(rows[i], r)
	}
	for j, u := range st.jt {
		lo, hi := offs[j+1], offs[j+1]+len(u.cols)
		var mine []*node
		inner, outer := -1, -1
		for _, c := range conjuncts(st.jon[j], nil) {
			switch {
			case within(c, lo, hi):
				mine = append(mine, local(c, lo))
			case inner < 0 && c.op == opBinary && c.text == "=" && c.kids[0].op == opIdent && c.kids[1].op == opIdent:
				a, b := c.kids[0].col, c.kids[1].col
				if b >= lo && b < hi {
					a, b = b, a
				}
				if a >= lo && a < hi && b < lo {
					inner, outer = a-lo, b
				}
			}
		}
		groups := map[string][][]any{}
		if inner >= 0 {
			var keys []any
			seen := map[string]bool{}
			for _, r := range rows {
				if v := r[outer]; v != nil && !seen[keyID([]any{v})] {
					seen[keyID([]any{v})] = true
					keys = append(keys, v)
				}
			}
			if len(keys) > 0 {
				in := &node{op: opIn, kids: []*node{{op: opIdent, text: u.cols[inner], col: inner}, {op: opLit, lit: keys}}}
				found, err := p.fetch(ctx, u, and(append(mine, in)), args, now)
				if err != nil {
					return nil, err
				}
				for _, r := range found {
					k := keyID([]any{r[inner]})
					groups[k] = append(groups[k], r)
				}
			}
		} else {
			found, err := p.fetch(ctx, u, and(mine), args, now)
			if err != nil {
				return nil, err
			}
			groups[""] = found
		}
		var next [][]any
		for _, l := range rows {
			k := ""
			if inner >= 0 {
				if l[outer] == nil {
					k = "\x00none"
				} else {
					k = keyID([]any{l[outer]})
				}
			}
			matched := false
			for _, r := range groups[k] {
				c := append([]any(nil), l...)
				copy(c[lo:hi], r)
				v, err := eval(st.jon[j], mkEnv(c, args, now))
				if err != nil {
					return nil, err
				}
				if truth(v) == 1 {
					next, matched = append(next, c), true
				}
			}
			if !matched && st.jleft[j] {
				next = append(next, l)
			}
		}
		rows = next
	}
	out := rows[:0]
	for _, r := range rows {
		if st.where != nil {
			v, err := eval(st.where, mkEnv(r, args, now))
			if err != nil {
				return nil, err
			}
			if truth(v) != 1 {
				continue
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// bindGroup numbers an aggregation's aggregate calls, among its outputs and
// in its HAVING, and binds its ORDER BY to the outputs it names.
func bindGroup(st *stmt) error {
	var err error
	for _, n := range append(append([]*node{}, st.outs...), st.having) {
		walk(n, func(x *node) {
			if x.op != opAgg || err != nil {
				return
			}
			for _, k := range x.kids {
				walk(k, func(y *node) {
					if y.op == opAgg {
						err = errors.New("cqldrv: an aggregate inside an aggregate")
					}
				})
			}
			x.col = len(st.aggs)
			st.aggs = append(st.aggs, x)
		})
	}
	if err != nil {
		return err
	}
	return bindOrder(st.order, st.outNames)
}

// bindOrder binds an ORDER BY over a read's outputs, by their names: an
// aggregation's or a union's.
func bindOrder(order []*node, names []string) error {
	var err error
	for _, o := range order {
		walk(o, func(x *node) {
			switch {
			case err != nil:
			case x.op == opAgg, x.op == opExists:
				err = errors.New("cqldrv: an aggregation or a union is ordered by its outputs' names")
			case x.op == opIdent:
				x.col = -1
				for i, name := range names {
					if name == x.text {
						x.col, x.arg = i, 0
					}
				}
				if x.col < 0 {
					err = errors.New("cqldrv: the read has no output " + x.text + " to order by")
				}
			}
		})
	}
	return err
}
