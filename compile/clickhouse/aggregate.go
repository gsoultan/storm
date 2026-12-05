// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package clickhouse

import (
	"strings"

	"github.com/gsoultan/storm/v2/schema"
)

// AggregateSelect is a declared aggregation's SELECT … FROM, joins included.
func AggregateSelect(table string, agg *schema.Aggregate) (string, error) {
	var w exprWriter
	w.b.WriteString("SELECT ")
	for i, g := range agg.By {
		if i > 0 {
			w.b.WriteString(", ")
		}
		w.writeExpr(g.Expr)
		w.b.WriteString(" AS ")
		w.b.WriteString(Ident(ColumnCase(g.As)))
	}
	for i, t := range agg.Terms {
		if i > 0 || len(agg.By) > 0 {
			w.b.WriteString(", ")
		}
		w.writeExpr(t.Expr)
		w.b.WriteString(" AS ")
		w.b.WriteString(Ident(ColumnCase(t.As)))
	}
	w.b.WriteString(" FROM ")
	w.b.WriteString(Ident(table))
	for _, j := range agg.Joins {
		w.writeAggJoin(j)
	}
	return w.b.String(), w.err
}

func (w *exprWriter) writeAggJoin(j schema.JoinTable) {
	if j.Kind == schema.JoinElements {
		if j.Of == nil {
			return
		}
		var of exprWriter
		of.writeExpr(*j.Of)
		if of.err != nil {
			w.fail(of.err)
			return
		}
		w.b.WriteString(" ARRAY JOIN ")
		w.b.WriteString(JSONElements(of.b.String()))
		w.b.WriteString(" AS ")
		w.b.WriteString(Ident(j.Alias))
		return
	}
	if j.Kind == schema.JoinLeft {
		w.b.WriteString(" LEFT JOIN ")
	} else {
		w.b.WriteString(" JOIN ")
	}
	w.b.WriteString(Ident(j.Table))
	if j.Alias != "" && j.Alias != j.Table {
		w.b.WriteString(" AS ")
		w.b.WriteString(Ident(j.Alias))
	}
	w.b.WriteString(" ON ")
	w.writeCond(j.On)
}

// JSONElements is the element range over a document: its elements, as raw
// JSON, when it is an array, and none otherwise — as jsonb_array_elements
// over a non-array is refused in PostgreSQL and storm's own guard makes it
// empty.
func JSONElements(doc string) string {
	return "JSONExtractArrayRaw(coalesce(" + doc + ", ''))"
}

// AggregateWhere is the declared predicate an aggregation reads its rows
// through, or empty.
func AggregateWhere(agg *schema.Aggregate) (string, error) {
	if agg.Where == nil {
		return "", nil
	}
	return Cond(*agg.Where)
}

// AggregateSuffix is the GROUP BY, HAVING and ORDER BY that follow the
// predicates. The ordering is PostgreSQL's: a descending term puts NULLs
// first, and a grouping set's subtotal rows come above their detail.
func AggregateSuffix(agg *schema.Aggregate) (string, error) {
	group, err := GroupBy(agg)
	if err != nil {
		return "", err
	}
	var w exprWriter
	w.b.WriteString(group)

	if agg.Having != nil {
		w.b.WriteString(" HAVING ")
		w.writeCond(*agg.Having)
	}

	if len(agg.OrderBy) > 0 {
		w.b.WriteString(" ORDER BY ")
		for i, o := range agg.OrderBy {
			if i > 0 {
				w.b.WriteString(", ")
			}
			w.b.WriteString(Ident(ColumnCase(o.As)))
			if o.Desc {
				w.b.WriteString(" DESC")
			}
			if o.Desc || (agg.Sets != nil && isGrouping(agg, o.As)) {
				w.b.WriteString(" NULLS FIRST")
			}
		}
		for _, g := range agg.By {
			if named(agg.OrderBy, g.As) {
				continue
			}
			w.b.WriteString(", ")
			w.b.WriteString(Ident(ColumnCase(g.As)))
			if agg.Sets != nil {
				w.b.WriteString(" NULLS FIRST")
			}
		}
		return w.b.String(), w.err
	}

	if len(agg.By) > 0 {
		w.b.WriteString(" ORDER BY ")
		for i, g := range agg.By {
			if i > 0 {
				w.b.WriteString(", ")
			}
			w.b.WriteString(Ident(ColumnCase(g.As)))
			if agg.Sets != nil {
				w.b.WriteString(" NULLS FIRST")
			}
		}
	}
	return w.b.String(), w.err
}

func named(order []schema.AggOrder, as string) bool {
	for _, o := range order {
		if o.As == as {
			return true
		}
	}
	return false
}

func isGrouping(agg *schema.Aggregate, as string) bool {
	for _, g := range agg.By {
		if g.As == as {
			return true
		}
	}
	return false
}

// ColumnCase is the snake_case an output column is named in.
func ColumnCase(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 && (isLower(s[i-1]) || (i+1 < len(s) && isLower(s[i+1]))) {
				b.WriteByte('_')
			}
			b.WriteByte(c - 'A' + 'a')
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func isLower(c byte) bool { return c >= 'a' && c <= 'z' }
