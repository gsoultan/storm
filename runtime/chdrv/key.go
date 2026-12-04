// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chdrv

import "strings"

// key is one row of the catalogue: a primary key, a unique constraint or
// index, or a foreign key, its parts as SQL over its table's columns.
type key struct {
	table, name, kind string
	parts             []string
	pred              string
	nullsEqual        bool
	ref               string
	refParts          []string
	onDelete          string
}

// freshRows is a SELECT of the statement's rows as the table would store
// them: every column, typed as the column is, a column the INSERT leaves out
// given its default.
func freshRows(t *tableKeys, ins insert) string {
	at := make(map[string]int, len(ins.cols))
	for i, c := range ins.cols {
		at[c] = i
	}
	sel := make([]string, len(ins.rows))
	for r, row := range ins.rows {
		cols := make([]string, len(t.cols))
		for i, c := range t.cols {
			name, typ, def := c[0], c[1], c[2]
			var v string
			switch j, ok := at[name]; {
			case ok:
				v = row[j]
			case def != "":
				v = "(" + def + ")"
			default:
				v = "defaultValueOfTypeName(" + quote(typ) + ")"
			}
			cols[i] = "CAST(" + v + ", " + quote(typ) + ") AS " + ident(name)
		}
		sel[r] = "SELECT " + strings.Join(cols, ", ")
	}
	return strings.Join(sel, " UNION ALL ")
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
}

func tuple(parts []string) string { return "tuple(" + strings.Join(parts, ", ") + ")" }

// keyFilter is the rows a unique key covers: those its predicate selects,
// and, unless NULLs are equal under it, those with no NULL in the key.
func keyFilter(k key) string {
	var conds []string
	if !k.nullsEqual {
		for _, p := range k.parts {
			conds = append(conds, "isNotNull("+p+")")
		}
	}
	if k.pred != "" {
		conds = append(conds, "ifNull(("+k.pred+"), false)")
	}
	if len(conds) == 0 {
		return "1"
	}
	return strings.Join(conds, " AND ")
}

// checkQuery is the read that finds a row breaking k, given the statement's
// rows as fresh.
func checkQuery(table string, k key, fresh string) string {
	if k.kind == "foreign" {
		notNull := make([]string, len(k.parts))
		for i, p := range k.parts {
			notNull[i] = "isNotNull(" + p + ")"
		}
		return "SELECT 1 FROM (" + fresh + ") WHERE " + strings.Join(notNull, " AND ") + " AND " + tuple(k.parts) +
			" NOT IN (SELECT " + tuple(k.refParts) + " FROM " + ident(k.ref) + ") LIMIT 1"
	}
	kt, f := tuple(k.parts), keyFilter(k)
	q := "SELECT 1 FROM (SELECT " + kt + " AS _storm_k FROM " + ident(table) + " WHERE " + kt +
		" IN (SELECT " + kt + " FROM (" + fresh + ") WHERE " + f + ") AND " + f +
		" UNION ALL SELECT " + kt + " AS _storm_k FROM (" + fresh + ") WHERE " + f +
		") GROUP BY _storm_k HAVING count() > 1 LIMIT 1"
	if k.nullsEqual {
		q += " SETTINGS transform_null_in = 1"
	}
	return q
}
