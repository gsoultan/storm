// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

// stmt is a statement compile/cql wrote, parsed once per text.
type stmt struct {
	kind  stmtKind
	table string
	// cols are a SELECT's columns, an INSERT's column list, or an UPDATE's
	// assigned columns, in order.
	cols []string
	// sel is what a SELECT projects: its columns, or count(*) or 1.
	sel   selKind
	where *node
	// order is the ORDER BY terms: the expression, descending, nulls first.
	order  []*node
	desc   []bool
	nulls  []bool
	limit  *node
	offset *node
	// A cross-table read: its outputs (expressions, named by outNames), the
	// FROM table's alias, and each JOIN's table, alias, kind and ON. outs is
	// nil for a read of plain columns of one table.
	outs     []*node
	outNames []string
	alias    string
	jtabs    []string
	jalias   []string
	jleft    []bool
	jon      []*node
	// jt are jtabs' tables, set when bound.
	jt []*table
	// per is the column a LIMIT counts within (`LIMIT n PER "c"`): at most
	// n rows for each of its values, or "".
	per string
	// group and having are an aggregation's GROUP BY and HAVING; aggs are
	// its aggregate calls, each node's col its slot among the results.
	group  []*node
	having *node
	aggs   []*node
	// branches are a UNION's SELECTs, each bound to its own table; distinct
	// is UNION rather than UNION ALL. The union's ORDER BY names outputs.
	branches []*stmt
	distinct bool
	// rdir is a traversal's direction, 0 for none, 1 down to the children, 2
	// up to the parents; rparent its parent column, rdepth its level bound.
	rdir    int
	rparent string
	rdepth  *node
	// rows are an INSERT's VALUES; sets an UPDATE's assigned values, one per
	// column of cols.
	rows [][]*node
	sets []*node
}

type stmtKind uint8

const (
	kSelect stmtKind = iota
	kInsert
	kUpdate
	kDelete
)

type selKind uint8

const (
	selCols selKind = iota
	selCount
	selOne
)

// clone copies st with every expression copied, so binding one copy's
// columns leaves the others alone.
func (st *stmt) clone() *stmt {
	c := *st
	c.where, c.limit, c.offset = cloneNode(st.where), cloneNode(st.limit), cloneNode(st.offset)
	c.rdepth = cloneNode(st.rdepth)
	c.order = cloneNodes(st.order)
	c.outs, c.jon = cloneNodes(st.outs), cloneNodes(st.jon)
	c.sets = cloneNodes(st.sets)
	c.group, c.having, c.aggs = cloneNodes(st.group), cloneNode(st.having), nil
	if st.branches != nil {
		c.branches = make([]*stmt, len(st.branches))
		for i, b := range st.branches {
			c.branches[i] = b.clone()
		}
	}
	c.rows = make([][]*node, len(st.rows))
	for i, r := range st.rows {
		c.rows[i] = cloneNodes(r)
	}
	return &c
}

// nodes are every expression of st.
func (st *stmt) nodes() []*node {
	out := []*node{st.where, st.limit, st.offset, st.rdepth}
	out = append(out, st.order...)
	out = append(out, st.outs...)
	out = append(out, st.jon...)
	out = append(out, st.sets...)
	out = append(out, st.group...)
	out = append(out, st.having)
	for _, r := range st.rows {
		out = append(out, r...)
	}
	return out
}

// grouped reports an aggregation: a GROUP BY, or an aggregate among the
// outputs, which makes the whole read one group.
func (st *stmt) grouped() bool {
	if len(st.group) > 0 || st.having != nil {
		return true
	}
	for _, o := range st.outs {
		found := false
		walk(o, func(x *node) { found = found || x.op == opAgg })
		if found {
			return true
		}
	}
	return false
}

func cloneNode(n *node) *node {
	if n == nil {
		return nil
	}
	c := *n
	c.kids = cloneNodes(n.kids)
	return &c
}

func cloneNodes(ns []*node) []*node {
	if ns == nil {
		return nil
	}
	out := make([]*node, len(ns))
	for i, n := range ns {
		out[i] = cloneNode(n)
	}
	return out
}
