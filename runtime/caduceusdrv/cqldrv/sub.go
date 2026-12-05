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
