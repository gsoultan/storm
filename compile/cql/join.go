// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cql

import (
	"errors"
	"strings"

	"github.com/gsoultan/storm/v2/schema"
)

// Declared joins, which cqldrv answers by reading each table and joining the
// rows on the client: `SELECT <outputs> FROM "t" [LEFT] JOIN "u" [AS "a"]
// ON … WHERE … ORDER BY …`. A join over an aggregation (a CTE) is refused
// until aggregates run.

// ErrJoinCTE is why a join over a declared aggregation is refused.
var ErrJoinCTE = errors.New("compile/cql: a join over a declared aggregation is not run on Cassandra yet")

// JoinSelect is everything before the call-site WHERE: the projection, the
// FROM and every JOIN.
func JoinSelect(table string, j *schema.Join, live func(table, alias string) Live) (string, error) {
	if len(j.CTEs) > 0 {
		return "", ErrJoinCTE
	}
	return joinBody(table, j, live, false)
}

// JoinPieces is JoinSelect, and the count of the same rows, each with a
// leading space; there are no CTE pieces.
func JoinPieces(table string, j *schema.Join, live func(table, alias string) Live) (ctes [][2]string, sel, count string, err error) {
	if len(j.CTEs) > 0 {
		return nil, "", "", ErrJoinCTE
	}
	if sel, err = joinBody(table, j, live, false); err != nil {
		return nil, "", "", err
	}
	count, err = joinBody(table, j, live, true)
	return nil, " " + sel, " " + count, err
}

func joinBody(table string, j *schema.Join, live func(table, alias string) Live, count bool) (string, error) {
	var w exprWriter
	w.b.WriteString("SELECT ")
	if count {
		w.b.WriteString("count(*)")
	} else {
		for i, c := range j.Select {
			if i > 0 {
				w.b.WriteString(", ")
			}
			w.expr(c.Expr)
			w.b.WriteString(" AS " + Ident(columnCase(c.As)))
		}
	}
	w.b.WriteString(" FROM " + Ident(table))
	for _, t := range j.Tables {
		if t.Table == "" {
			return "", ErrJoinCTE
		}
		if t.Kind == schema.JoinLeft {
			w.b.WriteString(" LEFT JOIN ")
		} else {
			w.b.WriteString(" JOIN ")
		}
		w.b.WriteString(Ident(t.Table))
		if t.Alias != "" && t.Alias != t.Table {
			w.b.WriteString(" AS " + Ident(t.Alias))
		}
		w.b.WriteString(" ON ")
		w.cond(t.On)
		// In the ON, so a LEFT JOIN keeps a parent whose only child is
		// deleted, NULL-extended, as it keeps one with no child at all.
		if live != nil {
			if p := live(t.Table, t.Alias); p != "" {
				w.b.WriteString(" AND " + string(p))
			}
		}
	}
	return w.b.String(), w.err
}

// JoinSuffix is the declared ORDER BY, after the call-site predicates.
func JoinSuffix(j *schema.Join) (string, error) {
	var w exprWriter
	for i, o := range j.OrderBy {
		if i == 0 {
			w.b.WriteString(" ORDER BY ")
		} else {
			w.b.WriteString(", ")
		}
		w.expr(o.Expr)
		if o.Desc {
			w.b.WriteString(" DESC")
		}
	}
	return w.b.String(), w.err
}

// JoinDeclaredWhere is the declared predicate and the driving table's live
// predicate, folded into the statement's fixed WHERE.
func JoinDeclaredWhere(j *schema.Join, driving Live) (string, error) {
	if j.Where == nil {
		return string(driving), nil
	}
	c, err := Cond(*j.Where)
	switch {
	case driving == "":
		return c, err
	case c == "":
		return string(driving), err
	}
	return "(" + c + ") AND " + string(driving), err
}

// columnCase turns an exported Go name into the snake_case the schema uses,
// as compile/pgsql's ColumnCase does: "OrderID" is order_id.
func columnCase(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 && (lower(s[i-1]) || i+1 < len(s) && lower(s[i+1])) {
				b.WriteByte('_')
			}
			b.WriteByte(c - 'A' + 'a')
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func lower(c byte) bool { return c >= 'a' && c <= 'z' }
