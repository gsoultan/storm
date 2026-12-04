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
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/gsoultan/caduceus/cassandra"
)

// table is one row of _storm_schema: how a table is stored in Cassandra and
// built in the mirror.
type table struct {
	name  string
	ord   int
	ddl   []string // the mirror's statements: CREATE TABLE, then its indexes
	cols  []string
	kinds []string
	pk    []int // indexes into cols
	// near are the tables a foreign key joins this one to, either way.
	near []string
}

var references = regexp.MustCompile(`REFERENCES "((?:[^"]|"")+)"`)

// loadCatalog reads _storm_schema.
func loadCatalog(ctx context.Context, s *cassandra.Session) (map[string]*table, []*table, error) {
	it := s.Query(ctx, `SELECT "tbl", "ord", "ddl", "cols", "kinds", "pk" FROM "_storm_schema"`)
	byName := map[string]*table{}
	for it.Next() {
		var (
			t    table
			ord  int32
			keys []string
		)
		if err := it.Scan(&t.name, &ord, &t.ddl, &t.cols, &t.kinds, &keys); err != nil {
			it.Close()
			return nil, nil, err
		}
		t.ord = int(ord)
		if len(t.cols) != len(t.kinds) || len(t.ddl) == 0 {
			it.Close()
			return nil, nil, fmt.Errorf("cqldrv: _storm_schema's row for %s is malformed", t.name)
		}
		for _, k := range keys {
			i := indexOf(t.cols, k)
			if i < 0 {
				it.Close()
				return nil, nil, fmt.Errorf("cqldrv: %s's key column %s is not one of its columns", t.name, k)
			}
			t.pk = append(t.pk, i)
		}
		byName[t.name] = &t
	}
	if err := it.Close(); err != nil {
		return nil, nil, fmt.Errorf("cqldrv: reading _storm_schema (was storm's DDL applied?): %w", err)
	}
	ordered := make([]*table, 0, len(byName))
	for _, t := range byName {
		ordered = append(ordered, t)
		for _, m := range references.FindAllStringSubmatch(t.ddl[0], -1) {
			ref := strings.ReplaceAll(m[1], `""`, `"`)
			if r, ok := byName[ref]; ok && ref != t.name {
				t.near = append(t.near, ref)
				r.near = append(r.near, t.name)
			}
		}
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ord < ordered[j].ord })
	return byName, ordered, nil
}

func indexOf(xs []string, x string) int {
	for i, y := range xs {
		if y == x {
			return i
		}
	}
	return -1
}

// select reads every row of t from Cassandra.
func (t *table) selectAll() string {
	q := make([]string, len(t.cols))
	for i, c := range t.cols {
		q[i] = ident(c)
	}
	return "SELECT " + strings.Join(q, ", ") + " FROM " + ident(t.name)
}

// selectMirror reads every row of t back out of the mirror. A column stored
// as text is read as text, whatever its declared type: a driver may parse a
// TIMESTAMP column's text into a time, and the text is what is stored.
func (t *table) selectMirror() string {
	q := make([]string, len(t.cols))
	for i, c := range t.cols {
		q[i] = ident(c)
		if t.kinds[i] == "text" {
			q[i] = "CAST(" + q[i] + " AS TEXT)"
		}
	}
	return "SELECT " + strings.Join(q, ", ") + " FROM " + ident(t.name)
}

// insert writes a whole row, to either store: CQL's INSERT is an upsert, and
// the mirror's is loaded into an empty table.
func (t *table) insert() string {
	q := make([]string, len(t.cols))
	marks := make([]string, len(t.cols))
	for i, c := range t.cols {
		q[i], marks[i] = ident(c), "?"
	}
	return "INSERT INTO " + ident(t.name) + " (" + strings.Join(q, ", ") + ") VALUES (" + strings.Join(marks, ", ") + ")"
}

// remove deletes one row of the Cassandra table by its key.
func (t *table) remove() string {
	w := make([]string, len(t.pk))
	for i, k := range t.pk {
		w[i] = ident(t.cols[k]) + " = ?"
	}
	return "DELETE FROM " + ident(t.name) + " WHERE " + strings.Join(w, " AND ")
}

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
