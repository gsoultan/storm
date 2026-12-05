// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cql

import (
	"strconv"

	"github.com/gsoultan/storm/v2/schema"
)

// Declared unions, which cqldrv answers by reading each branch and merging
// the rows on the client: `(SELECT … FROM "t" WHERE …) UNION [ALL] (…)
// ORDER BY <outputs> LIMIT ?n`.

// UnionSelect is every branch, each with its own declared predicate and its
// table's live rows.
func UnionSelect(u *schema.Union, live func(table string) Live) (string, error) {
	var w exprWriter
	sep := " UNION ALL "
	if u.Distinct {
		sep = " UNION "
	}
	for i, br := range u.Branches {
		if i > 0 {
			w.b.WriteString(sep)
		}
		w.b.WriteString("(SELECT ")
		for j, e := range br.Exprs {
			if j > 0 {
				w.b.WriteString(", ")
			}
			w.expr(e)
			if j < len(u.Cols) {
				w.b.WriteString(" AS " + Ident(columnCase(u.Cols[j].As)))
			}
		}
		w.b.WriteString(" FROM " + Ident(br.Table))
		var l Live
		if live != nil {
			l = live(br.Table)
		}
		switch {
		case br.Where != nil && l != "":
			w.b.WriteString(" WHERE (")
			w.cond(*br.Where)
			w.b.WriteString(") AND " + string(l))
		case br.Where != nil:
			w.b.WriteString(" WHERE ")
			w.cond(*br.Where)
		case l != "":
			w.b.WriteString(" WHERE " + string(l))
		}
		w.b.WriteByte(')')
	}
	return w.b.String(), w.err
}

// UnionSuffix is the order over the merged rows, by output names, and the
// row cap, the placeholder after every declared parameter.
func UnionSuffix(u *schema.Union) (string, error) {
	var w exprWriter
	for i, o := range u.OrderBy {
		if i == 0 {
			w.b.WriteString(" ORDER BY ")
		} else {
			w.b.WriteString(", ")
		}
		w.b.WriteString(Ident(columnCase(o.Col)))
		if o.Desc {
			w.b.WriteString(" DESC")
		}
		if o.NullsFirst != nil {
			if *o.NullsFirst {
				w.b.WriteString(" NULLS FIRST")
			} else {
				w.b.WriteString(" NULLS LAST")
			}
		}
	}
	w.b.WriteString(" LIMIT " + Placeholder + strconv.Itoa(len(u.Params)+1))
	return w.b.String(), w.err
}
