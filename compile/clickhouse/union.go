// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package clickhouse

import (
	"strconv"
	"strings"

	"github.com/gsoultan/storm/v2/schema"
)

// UnionSelect is a declared union's branches, inside the derived table
// UnionSuffix closes.
//
// The derived table is not decoration. ClickHouse binds an ORDER BY and LIMIT
// written after the last branch to that branch ALONE, where PostgreSQL binds
// them to the union; ordered and capped from outside, the union is one
// relation again. A plain UNION is UNION DISTINCT spelled out, because a bare
// UNION is an error unless the session names a default mode.
func UnionSelect(u *schema.Union, live func(table string) Live) (string, error) {
	var w exprWriter
	sep := " UNION ALL "
	if u.Distinct {
		sep = " UNION DISTINCT "
	}
	w.b.WriteString("SELECT * FROM (")
	for i := range u.Branches {
		if i > 0 {
			w.b.WriteString(sep)
		}
		w.writeUnionBranch(u, &u.Branches[i], live)
	}
	return w.b.String(), w.err
}

func (w *exprWriter) writeUnionBranch(u *schema.Union, br *schema.UnionBranch, live func(table string) Live) {
	w.b.WriteString("SELECT ")
	for i, e := range br.Exprs {
		if i > 0 {
			w.b.WriteString(", ")
		}
		w.writeExpr(e)
		w.b.WriteString(" AS ")
		w.b.WriteString(Ident(ColumnCase(u.Cols[i].As)))
	}
	w.b.WriteString(" FROM ")
	w.b.WriteString(Ident(br.Table))
	hasWhere := br.Where != nil
	if hasWhere {
		w.b.WriteString(" WHERE ")
		w.writeCond(*br.Where)
	}
	if live != nil {
		live(br.Table).AndInto(&w.b, hasWhere)
	}
}

// UnionSuffix closes the derived table, then orders and caps the union.
func UnionSuffix(u *schema.Union) string {
	var b strings.Builder
	b.WriteString(") AS ")
	b.WriteString(Ident(unionAlias))
	if len(u.OrderBy) > 0 {
		b.WriteString(" ORDER BY ")
		for i, o := range u.OrderBy {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(Ident(ColumnCase(o.Col)))
			if o.Desc {
				b.WriteString(" DESC")
			}
			switch {
			case o.NullsFirst != nil && *o.NullsFirst:
				b.WriteString(" NULLS FIRST")
			case o.NullsFirst != nil:
				b.WriteString(" NULLS LAST")
			case o.Desc:
				b.WriteString(" NULLS FIRST")
			}
		}
	}
	b.WriteString(" LIMIT " + Placeholder + strconv.Itoa(len(u.Params)+1))
	return b.String()
}

const unionAlias = "_storm_u"
