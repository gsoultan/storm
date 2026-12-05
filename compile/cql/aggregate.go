// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cql

import (
	"github.com/gsoultan/storm/v2/schema"
)

// Declared aggregations, which cqldrv answers by reading the rows and
// grouping them on the client: `SELECT <groups and measures> FROM "t"
// [JOIN …] WHERE … GROUP BY … HAVING … ORDER BY <outputs>`. count, sum, avg,
// min and max run, with DISTINCT and FILTER; grouping sets, FirstOf, a
// window and a range over a JSON array's elements are refused by name.

// AggregateSelect is everything before the call-site WHERE.
func AggregateSelect(table string, agg *schema.Aggregate) (string, error) {
	w := exprWriter{agg: true}
	if agg.Sets != nil {
		w.fail("grouping sets, ROLLUP and CUBE")
	}
	w.b.WriteString("SELECT ")
	for i, g := range agg.By {
		if i > 0 {
			w.b.WriteString(", ")
		}
		w.expr(g.Expr)
		w.b.WriteString(" AS " + Ident(columnCase(g.As)))
	}
	for i, t := range agg.Terms {
		if i > 0 || len(agg.By) > 0 {
			w.b.WriteString(", ")
		}
		w.expr(t.Expr)
		w.b.WriteString(" AS " + Ident(columnCase(t.As)))
	}
	w.b.WriteString(" FROM " + Ident(table))
	for _, j := range agg.Joins {
		switch j.Kind {
		case schema.JoinElements:
			w.fail("a range over a JSON array's elements")
			continue
		case schema.JoinLeft:
			w.b.WriteString(" LEFT JOIN ")
		default:
			w.b.WriteString(" JOIN ")
		}
		w.b.WriteString(Ident(j.Table))
		if j.Alias != "" && j.Alias != j.Table {
			w.b.WriteString(" AS " + Ident(j.Alias))
		}
		w.b.WriteString(" ON ")
		w.cond(j.On)
	}
	return w.b.String(), w.err
}

// AggregateWhere is the declared predicate the rows are read through, or "".
func AggregateWhere(agg *schema.Aggregate) (string, error) {
	if agg.Where == nil {
		return "", nil
	}
	return Cond(*agg.Where)
}

// AggregateSuffix is the GROUP BY, HAVING and ORDER BY after the call-site
// predicates. The order is by output names, as on PostgreSQL: the explicit
// one with every grouping column it leaves out as a tiebreak, or the
// grouping columns.
func AggregateSuffix(agg *schema.Aggregate) (string, error) {
	w := exprWriter{agg: true}
	for i, g := range agg.By {
		if i == 0 {
			w.b.WriteString(" GROUP BY ")
		} else {
			w.b.WriteString(", ")
		}
		w.expr(g.Expr)
	}
	if agg.Having != nil {
		w.b.WriteString(" HAVING ")
		w.cond(*agg.Having)
	}
	n := 0
	term := func(as string, desc bool) {
		if n == 0 {
			w.b.WriteString(" ORDER BY ")
		} else {
			w.b.WriteString(", ")
		}
		n++
		w.b.WriteString(Ident(columnCase(as)))
		if desc {
			w.b.WriteString(" DESC")
		}
	}
	named := map[string]bool{}
	for _, o := range agg.OrderBy {
		term(o.As, o.Desc)
		named[o.As] = true
	}
	for _, g := range agg.By {
		if !named[g.As] {
			term(g.As, false)
		}
	}
	return w.b.String(), w.err
}
