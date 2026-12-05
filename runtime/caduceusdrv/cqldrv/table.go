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
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gsoultan/caduceus/cassandra"
	"github.com/gsoultan/storm/v2/runtime"
)

// table is one row of _storm_schema: how a table is stored, and the rules
// Cassandra does not hold for it.
type table struct {
	name    string
	ord     int
	cols    []string
	kinds   []string
	notnull []bool
	defs    []*node // nil where a column has no default
	gens    []*node // nil where a column is not generated
	// checks are the CHECK constraints, named by checkNames.
	checks     []*node
	checkNames []string
	index      map[string]int
	pk         []int
	uniques    []*key
	fks        []*key
	// refs are the foreign keys of every table that reference this one.
	refs []*key
}

// catalog reads _storm_schema.
func loadCatalog(ctx context.Context, s *cassandra.Session) (map[string]*table, error) {
	it := s.Query(ctx, `SELECT "tbl", "ord", "spec" FROM "_storm_schema"`)
	byName := map[string]*table{}
	specs := map[string]map[string]any{}
	for it.Next() {
		var (
			name, spec string
			ord        int32
		)
		if err := it.Scan(&name, &ord, &spec); err != nil {
			it.Close()
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(spec), &m); err != nil {
			it.Close()
			return nil, errors.New("cqldrv: _storm_schema's row for " + name + " is not a spec: " + err.Error())
		}
		t, err := newTable(name, int(ord), m)
		if err != nil {
			it.Close()
			return nil, err
		}
		byName[name], specs[name] = t, m
	}
	if err := it.Close(); err != nil {
		return nil, errors.New("cqldrv: reading _storm_schema (was storm's DDL applied?): " + err.Error())
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := byName[n].bindKeys(specs[n], byName); err != nil {
			return nil, err
		}
	}
	return byName, nil
}

func strs(v any) []string {
	xs, _ := v.([]any)
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i], _ = x.(string)
	}
	return out
}

func newTable(name string, ord int, m map[string]any) (*table, error) {
	t := &table{name: name, ord: ord, index: map[string]int{}}
	cols, _ := m["cols"].([]any)
	for i, c := range cols {
		cm, _ := c.(map[string]any)
		n, _ := cm["name"].(string)
		k, _ := cm["kind"].(string)
		nn, _ := cm["notnull"].(bool)
		d, _ := cm["default"].(string)
		g, _ := cm["gen"].(string)
		def, err := optExpr(d)
		if err != nil {
			return nil, err
		}
		gen, err := optExpr(g)
		if err != nil {
			return nil, err
		}
		t.cols, t.kinds, t.notnull = append(t.cols, n), append(t.kinds, k), append(t.notnull, nn)
		t.defs, t.gens = append(t.defs, def), append(t.gens, gen)
		t.index[n] = i
	}
	cks, _ := m["checks"].([]any)
	for _, c := range cks {
		cm, _ := c.(map[string]any)
		n, _ := cm["name"].(string)
		e, _ := cm["expr"].(string)
		x, err := parseExpr(e)
		if err != nil {
			return nil, errors.New(err.Error() + " (" + name + "'s check " + n + ")")
		}
		t.checks, t.checkNames = append(t.checks, x), append(t.checkNames, n)
	}
	for _, x := range append(append([]*node(nil), t.gens...), t.checks...) {
		if x == nil {
			continue
		}
		if err := bindCols(x, t); err != nil {
			return nil, err
		}
	}
	for _, k := range strs(m["pk"]) {
		i, ok := t.index[k]
		if !ok {
			return nil, errors.New("cqldrv: " + name + "'s key column " + k + " is not one of its columns")
		}
		t.pk = append(t.pk, i)
	}
	if len(t.pk) == 0 {
		return nil, errors.New("cqldrv: " + name + " has no primary key")
	}
	return t, nil
}

// optExpr parses src, or is nil for "".
func optExpr(src string) (*node, error) {
	if src == "" {
		return nil, nil
	}
	return parseExpr(src)
}

// derive computes row's generated columns.
func (t *table) derive(row []any, now string) error {
	for i, g := range t.gens {
		if g == nil {
			continue
		}
		v, err := eval(g, mkEnv(row, nil, now))
		if err != nil {
			return errors.New(err.Error() + " (" + t.name + "." + t.cols[i] + ")")
		}
		row[i] = v
	}
	return nil
}

// holds reports the first CHECK row fails: FALSE fails, NULL passes.
func (t *table) holds(row []any, now string) error {
	for i, c := range t.checks {
		v, err := eval(c, mkEnv(row, nil, now))
		if err != nil {
			return errors.New(err.Error() + " (" + t.name + "'s check " + t.checkNames[i] + ")")
		}
		if truth(v) == 0 {
			return violation(runtime.ErrCheckViolation, t, t.checkNames[i])
		}
	}
	return nil
}

// deps adds to watched every column a generated column or CHECK reads when
// it reads a column row changed from old: a concurrent change to one of
// them would make the derived value or the passed check stale.
func (t *table) deps(row, old []any, watched map[int]bool) {
	for _, x := range append(append([]*node(nil), t.gens...), t.checks...) {
		if x == nil {
			continue
		}
		var reads []int
		touched := false
		walk(x, func(n *node) {
			if n.op == opIdent {
				reads = append(reads, n.col)
				touched = touched || !same(row[n.col], old[n.col])
			}
		})
		if touched {
			for _, c := range reads {
				watched[c] = true
			}
		}
	}
}

func (t *table) colsOf(names []string) ([]int, error) {
	out := make([]int, len(names))
	for i, n := range names {
		c, ok := t.index[n]
		if !ok {
			return nil, errors.New("cqldrv: " + t.name + " has no column " + n)
		}
		out[i] = c
	}
	return out, nil
}

func (t *table) bindKeys(m map[string]any, byName map[string]*table) error {
	us, _ := m["uniques"].([]any)
	for _, u := range us {
		um, _ := u.(map[string]any)
		cols, err := t.colsOf(strs(um["cols"]))
		if err != nil {
			return err
		}
		k := &key{table: t, cols: cols, live: -1}
		k.name, _ = um["name"].(string)
		k.nnd, _ = um["nnd"].(bool)
		if l, _ := um["live"].(string); l != "" {
			if k.live, err = t.colsOf1(l); err != nil {
				return err
			}
		}
		t.uniques = append(t.uniques, k)
	}
	fs, _ := m["fks"].([]any)
	for _, f := range fs {
		fm, _ := f.(map[string]any)
		cols, err := t.colsOf(strs(fm["cols"]))
		if err != nil {
			return err
		}
		refName, _ := fm["ref"].(string)
		ref, ok := byName[refName]
		if !ok {
			return errors.New("cqldrv: " + t.name + " references " + refName + ", which _storm_schema does not hold")
		}
		refCols, err := ref.colsOf(strs(fm["refcols"]))
		if err != nil {
			return err
		}
		k := &key{table: t, cols: cols, ref: ref, refCols: refCols, live: -1}
		k.name, _ = fm["name"].(string)
		k.del, _ = fm["del"].(string)
		t.fks = append(t.fks, k)
		ref.refs = append(ref.refs, k)
	}
	return nil
}

func (t *table) colsOf1(n string) (int, error) {
	c, err := t.colsOf([]string{n})
	if err != nil {
		return 0, err
	}
	return c[0], nil
}

func (t *table) inKey(col int) bool {
	for _, k := range t.pk {
		if k == col {
			return true
		}
	}
	return false
}

// isKey reports whether the columns are exactly the primary key, in order.
func (t *table) isKey(cols []int) bool {
	if len(cols) != len(t.pk) {
		return false
	}
	for i, c := range cols {
		if t.pk[i] != c {
			return false
		}
	}
	return true
}

// The CQL a table is read and written by. Identifiers are quoted, so the
// model's spelling is kept.

func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (t *table) selectAll() string {
	q := make([]string, len(t.cols))
	for i, c := range t.cols {
		q[i] = ident(c)
	}
	return "SELECT " + strings.Join(q, ", ") + " FROM " + ident(t.name)
}

func (t *table) byKey() string {
	w := make([]string, len(t.pk))
	for i, k := range t.pk {
		w[i] = ident(t.cols[k]) + " = ?"
	}
	return " WHERE " + strings.Join(w, " AND ")
}

func (t *table) keyOf(row []any) ([]any, error) {
	out := make([]any, len(t.pk))
	for i, k := range t.pk {
		v, err := toStore(t.kinds[k], row[k])
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// Values cross in two directions, by the kind compile/cqlddl stored a column
// as.

// toLite is a value read from Cassandra as this package holds it.
func toLite(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case cassandra.UUID:
		return append([]byte(nil), x[:]...), nil
	case bool:
		return boolean(x), nil
	case int8:
		return int64(x), nil
	case int16:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case int64, float64, string, []byte:
		return x, nil
	case float32:
		return float64(x), nil
	}
	return nil, errors.New("cqldrv: Cassandra returned a value of a type storm does not store")
}

// toStore is a value as its Cassandra column takes it.
func toStore(kind string, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch kind {
	case "uuid":
		if b, ok := v.([]byte); ok && len(b) == 16 {
			var u cassandra.UUID
			copy(u[:], b)
			return u, nil
		}
	case "boolean":
		if i, f, _, ok := number(v); ok {
			return i != 0 || f != 0, nil
		}
	case "smallint", "int", "bigint":
		if i, f, isInt, ok := number(v); ok {
			if !isInt {
				if f != math.Trunc(f) || math.Abs(f) >= 1<<63 {
					break
				}
				i = int64(f)
			}
			switch kind {
			case "smallint":
				if i < math.MinInt16 || i > math.MaxInt16 {
					return nil, errors.New("cqldrv: " + strconv.FormatInt(i, 10) + " is out of range for a smallint")
				}
				return int16(i), nil
			case "int":
				if i < math.MinInt32 || i > math.MaxInt32 {
					return nil, errors.New("cqldrv: " + strconv.FormatInt(i, 10) + " is out of range for an int")
				}
				return int32(i), nil
			}
			return i, nil
		}
	case "double":
		if _, f, _, ok := number(v); ok {
			return f, nil
		}
	case "blob":
		if b, ok := bytesOf(v); ok {
			return append([]byte(nil), b...), nil
		}
	case "text":
		return text(v), nil
	}
	return nil, errors.New("cqldrv: a value cannot be stored as " + kind)
}

// TimestampFormat is how a time is held and bound: runtime/sqlitedrv's, so
// the generated package's decoders read it.
const TimestampFormat = "2006-01-02T15:04:05.000000000Z"

// lite is an argument the generated package bound, as this package holds it.
func lite(a any) any {
	switch x := a.(type) {
	case nil, int64, float64, string:
		return a
	case []byte:
		return x
	case bool:
		return boolean(x)
	case int:
		return int64(x)
	case int8:
		return int64(x)
	case int16:
		return int64(x)
	case int32:
		return int64(x)
	case uint8:
		return int64(x)
	case uint16:
		return int64(x)
	case uint32:
		return int64(x)
	case float32:
		return float64(x)
	case [16]byte:
		return append([]byte(nil), x[:]...)
	case time.Time:
		return x.UTC().Format(TimestampFormat)
	case runtime.JSON:
		if x == nil {
			return nil
		}
		return string(x)
	case runtime.Decimal:
		return x.String()
	case runtime.TimeOfDay:
		return x.String()
	case *bool:
		return deref(x)
	case *int16:
		return deref(x)
	case *int32:
		return deref(x)
	case *int64:
		return deref(x)
	case *float32:
		return deref(x)
	case *float64:
		return deref(x)
	case *string:
		return deref(x)
	case *[]byte:
		return deref(x)
	case *[16]byte:
		return deref(x)
	case *time.Time:
		return deref(x)
	case *runtime.JSON:
		return deref(x)
	case *runtime.Decimal:
		return deref(x)
	case *runtime.TimeOfDay:
		return deref(x)
	case *[]int64:
		return list(x)
	case *[]int32:
		return list(x)
	case *[]int16:
		return list(x)
	case *[]float64:
		return list(x)
	case *[]string:
		return list(x)
	case *[][16]byte:
		return list(x)
	case *[][]byte:
		return list(x)
	case *[]time.Time:
		return list(x)
	case *[]bool:
		return list(x)
	case []int64:
		return list(&x)
	case []string:
		return list(&x)
	case [][16]byte:
		return list(&x)
	case []any:
		return list(&x)
	}
	return a
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return lite(*p)
}

func list[T any](p *[]T) any {
	if p == nil {
		return []any(nil)
	}
	out := make([]any, len(*p))
	for i, v := range *p {
		out[i] = lite(v)
	}
	return out
}
