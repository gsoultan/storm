// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gsoultan/storm/v2/runtime"
)

// Evaluation, on the client, of what CQL cannot evaluate itself.
//
// A value here is held as runtime/sqlitedrv binds it, which is what the
// generated package's decoders read: nil, an int64 (a bool is 0 or 1), a
// float64, a string (a time is fixed-width UTC text, a document its JSON) or a
// []byte (a uuid is its 16 bytes). A list parameter is a []any of those. A
// predicate is SQL's three-valued logic: 1, 0, or nil for unknown.

// node is one expression of a parsed statement: a WHERE, an assignment's
// value, an ORDER BY term or a default.
type node struct {
	op   opcode
	text string // an identifier's or a function's name, or a binary operator
	lit  any    // a literal's value, as values are held here; an identifier's qualifier
	arg  int    // a parameter's number, from 1; an identifier's scope, 0 its own row, 1 the outer
	col  int    // an identifier's column index, set when bound to a table
	tab  *table // an EXISTS's table, set when bound
	not  bool   // NOT IN, NOT LIKE, IS NOT NULL
	kids []*node
}

type opcode uint8

const (
	opLit opcode = iota
	opParam
	opIdent
	opCall
	opAnd
	opOr
	opNot
	opNeg
	opBinary // = <> < <= > >= + - * / ||
	opLike   // kids[0] LIKE kids[1]; text is "LIKE" or "ILIKE"
	opIsNull
	opIn // kids[0] IN kids[1]: a parameter holding a list, or a tuple
	opTuple
	opCase // kids: when, then, when, then, …, [else]; text "else" when it has one
	opStar
	// opExists is EXISTS (SELECT 1 FROM text AS lit WHERE kids[0]), one
	// table correlated with the row it is evaluated against.
	opExists
	// opAgg is an aggregate call (text COUNT, SUM, AVG, MIN or MAX; not for
	// DISTINCT; kids[0] its argument, kids[1] its FILTER): evaluated, it is
	// its group's result, slot col of the env's results.
	opAgg
)

// walk calls f on n and every node below it.
func walk(n *node, f func(*node)) {
	if n == nil {
		return
	}
	f(n)
	for _, k := range n.kids {
		walk(k, f)
	}
}

var errEval = errors.New("cqldrv: an expression cqldrv cannot evaluate")

// env is what an expression is evaluated against: the row, the statement's
// arguments, the statement's instant (the one now() every row sees), the outer
// row of a correlated EXISTS, the EXISTS read for the statement, by node, and
// a group's aggregate results.
type env [6]any

func mkEnv(row, args []any, now string) env { return env{row, args, now} }

func eval(n *node, e env) (any, error) {
	row, _ := e[0].([]any)
	args, _ := e[1].([]any)
	switch n.op {
	case opLit:
		return n.lit, nil
	case opParam:
		if n.arg > len(args) {
			return nil, errors.New("cqldrv: parameter ?" + strconv.Itoa(n.arg) + " was not bound")
		}
		return args[n.arg-1], nil
	case opIdent:
		if n.arg == 1 {
			row, _ = e[3].([]any)
		}
		if n.col < 0 || n.col >= len(row) {
			return nil, errors.New("cqldrv: no column " + n.text)
		}
		return row[n.col], nil
	case opAgg:
		res, _ := e[5].([]any)
		if n.col < 0 || n.col >= len(res) {
			return nil, errors.New("cqldrv: an aggregate outside an aggregation")
		}
		return res[n.col], nil
	case opExists:
		subs, _ := e[4].(map[*node]*sub)
		s := subs[n]
		if s == nil {
			return nil, errors.New("cqldrv: an EXISTS was not read before it was evaluated")
		}
		return s.match(row, e)
	case opAnd, opOr:
		l, err := eval(n.kids[0], e)
		if err != nil {
			return nil, err
		}
		lt := truth(l)
		if n.op == opAnd && lt == 0 || n.op == opOr && lt == 1 {
			return int64(lt), nil
		}
		r, err := eval(n.kids[1], e)
		if err != nil {
			return nil, err
		}
		rt := truth(r)
		switch {
		case n.op == opAnd && rt == 0, n.op == opOr && rt == 1:
			return int64(rt), nil
		case lt < 0 || rt < 0:
			return nil, nil
		}
		return int64(rt), nil
	case opNot:
		v, err := eval(n.kids[0], e)
		if err != nil {
			return nil, err
		}
		return not(truth(v)), nil
	case opNeg:
		v, err := eval(n.kids[0], e)
		if err != nil {
			return nil, err
		}
		return arith("-", int64(0), v)
	case opIsNull:
		v, err := eval(n.kids[0], e)
		if err != nil {
			return nil, err
		}
		return boolean((v == nil) != n.not), nil
	case opBinary:
		l, err := eval(n.kids[0], e)
		if err != nil {
			return nil, err
		}
		r, err := eval(n.kids[1], e)
		if err != nil {
			return nil, err
		}
		switch n.text {
		case "+", "-", "*", "/", "||":
			return arith(n.text, l, r)
		}
		if n.kids[0].op == opTuple {
			return tupleCmp(n.text, l, r), nil
		}
		return cmpOp(n.text, l, r), nil
	case opTuple:
		vs := make([]any, len(n.kids))
		for i, k := range n.kids {
			v, err := eval(k, e)
			if err != nil {
				return nil, err
			}
			vs[i] = v
		}
		return vs, nil
	case opLike:
		l, err := eval(n.kids[0], e)
		if err != nil {
			return nil, err
		}
		r, err := eval(n.kids[1], e)
		if err != nil {
			return nil, err
		}
		if l == nil || r == nil {
			return nil, nil
		}
		m := like(text(l), text(r), n.text == "ILIKE")
		return boolean(m != n.not), nil
	case opIn:
		l, err := eval(n.kids[0], e)
		if err != nil {
			return nil, err
		}
		r, err := eval(n.kids[1], e)
		if err != nil {
			return nil, err
		}
		list, ok := r.([]any)
		if !ok {
			if r == nil {
				return nil, nil
			}
			list = []any{r}
		}
		v := in(l, list)
		if n.not {
			return not(truth(v)), nil
		}
		return v, nil
	case opCase:
		for i := 0; i+1 < len(n.kids); i += 2 {
			w, err := eval(n.kids[i], e)
			if err != nil {
				return nil, err
			}
			if truth(w) == 1 {
				return eval(n.kids[i+1], e)
			}
		}
		if n.text == "else" {
			return eval(n.kids[len(n.kids)-1], e)
		}
		return nil, nil
	case opCall:
		return call(n, e)
	}
	return nil, errEval
}

// truth is 1, 0, or -1 for unknown.
func truth(v any) int {
	switch x := v.(type) {
	case nil:
		return -1
	case int64:
		if x != 0 {
			return 1
		}
		return 0
	case float64:
		if x != 0 {
			return 1
		}
		return 0
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil && f != 0 {
			return 1
		}
		return 0
	}
	return 0
}

func not(t int) any {
	if t < 0 {
		return nil
	}
	return int64(1 - t)
}

func boolean(b bool) any {
	if b {
		return int64(1)
	}
	return int64(0)
}

// number reads v as a number, if it is one or is text that spells one.
func number(v any) (i int64, f float64, isInt, ok bool) {
	switch x := v.(type) {
	case int64:
		return x, float64(x), true, true
	case float64:
		return 0, x, false, true
	case string:
		s := strings.TrimSpace(x)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, float64(n), true, true
		}
		if g, err := strconv.ParseFloat(s, 64); err == nil {
			return 0, g, false, true
		}
	}
	return 0, 0, false, false
}

func isNum(v any) bool {
	switch v.(type) {
	case int64, float64:
		return true
	}
	return false
}

// compare orders two non-NULL values: numbers by value — text that spells a
// number against a number by its value, as a column's affinity would read it
// — text and bytes by their bytes, and otherwise by kind.
func compare(a, b any) int {
	if isNum(a) || isNum(b) {
		ai, af, aInt, aok := number(a)
		bi, bf, bInt, bok := number(b)
		if aok && bok {
			if aInt && bInt {
				switch {
				case ai < bi:
					return -1
				case ai > bi:
					return 1
				}
				return 0
			}
			switch {
			case af < bf:
				return -1
			case af > bf:
				return 1
			}
			return 0
		}
	}
	ab, aBytes := bytesOf(a)
	bb, bBytes := bytesOf(b)
	if aBytes && bBytes {
		return bytes.Compare(ab, bb)
	}
	return rank(a) - rank(b)
}

func bytesOf(v any) ([]byte, bool) {
	switch x := v.(type) {
	case string:
		return []byte(x), true
	case []byte:
		return x, true
	}
	return nil, false
}

func rank(v any) int {
	switch v.(type) {
	case nil:
		return 0
	case int64, float64:
		return 1
	case string:
		return 2
	case []byte:
		return 3
	}
	return 4
}

func cmpOp(op string, l, r any) any {
	if l == nil || r == nil {
		return nil
	}
	c := compare(l, r)
	switch op {
	case "=":
		return boolean(c == 0)
	case "<>":
		return boolean(c != 0)
	case "<":
		return boolean(c < 0)
	case "<=":
		return boolean(c <= 0)
	case ">":
		return boolean(c > 0)
	case ">=":
		return boolean(c >= 0)
	}
	return nil
}

// tupleCmp is a row comparison, lexicographic: unknown once a NULL is reached
// before the rows differ.
func tupleCmp(op string, l, r any) any {
	a, aok := l.([]any)
	b, bok := r.([]any)
	if !aok || !bok || len(a) != len(b) {
		return nil
	}
	for i := range a {
		if a[i] == nil || b[i] == nil {
			return nil
		}
		if c := compare(a[i], b[i]); c != 0 {
			return cmpOp(op, int64(c), int64(0))
		}
	}
	return cmpOp(op, int64(0), int64(0))
}

func in(v any, list []any) any {
	if v == nil {
		return nil
	}
	sawNull := false
	for _, x := range list {
		if x == nil {
			sawNull = true
			continue
		}
		if compare(v, x) == 0 {
			return int64(1)
		}
	}
	if sawNull {
		return nil
	}
	return int64(0)
}

func arith(op string, l, r any) (any, error) {
	if l == nil || r == nil {
		return nil, nil
	}
	if op == "||" {
		return text(l) + text(r), nil
	}
	ai, af, aInt, aok := number(l)
	bi, bf, bInt, bok := number(r)
	if !aok || !bok {
		return nil, errors.New("cqldrv: arithmetic on a value that is not a number")
	}
	if aInt && bInt {
		switch op {
		case "+":
			return ai + bi, nil
		case "-":
			return ai - bi, nil
		case "*":
			return ai * bi, nil
		case "/":
			if bi == 0 {
				return nil, errors.New("cqldrv: division by zero")
			}
			return ai / bi, nil
		}
	}
	switch op {
	case "+":
		return af + bf, nil
	case "-":
		return af - bf, nil
	case "*":
		return af * bf, nil
	case "/":
		if bf == 0 {
			return nil, errors.New("cqldrv: division by zero")
		}
		return af / bf, nil
	}
	return nil, errEval
}

// text is v as text.
func text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	return ""
}

// like is PostgreSQL's LIKE: % any run, _ one character, a backslash escapes
// the next; ILIKE folds case first.
func like(s, pat string, fold bool) bool {
	if fold {
		s, pat = strings.ToLower(s), strings.ToLower(pat)
	}
	return likeAt(s, pat)
}

func likeAt(s, p string) bool {
	for len(p) > 0 {
		c, n := utf8.DecodeRuneInString(p)
		switch c {
		case '%':
			p = p[n:]
			for len(p) > 0 && p[0] == '%' {
				p = p[1:]
			}
			if p == "" {
				return true
			}
			for i := 0; i <= len(s); {
				if likeAt(s[i:], p) {
					return true
				}
				if i == len(s) {
					break
				}
				_, m := utf8.DecodeRuneInString(s[i:])
				i += m
			}
			return false
		case '_':
			if s == "" {
				return false
			}
			_, m := utf8.DecodeRuneInString(s)
			s, p = s[m:], p[n:]
		default:
			if c == '\\' && len(p) > n {
				p = p[n:]
				c, n = utf8.DecodeRuneInString(p)
			}
			d, m := utf8.DecodeRuneInString(s)
			if s == "" || d != c {
				return false
			}
			s, p = s[m:], p[n:]
		}
	}
	return s == ""
}

func call(n *node, e env) (any, error) {
	now, _ := e[2].(string)
	switch n.text {
	case "NOW":
		return now, nil
	case "UUID":
		u := runtime.NewUUIDv7()
		return u[:], nil
	}
	vs := make([]any, len(n.kids))
	for i, k := range n.kids {
		v, err := eval(k, e)
		if err != nil {
			return nil, err
		}
		vs[i] = v
	}
	arg := func(i int) any {
		if i < len(vs) {
			return vs[i]
		}
		return nil
	}
	switch n.text {
	case "COALESCE":
		for _, v := range vs {
			if v != nil {
				return v, nil
			}
		}
		return nil, nil
	case "UPPER", "TRIM":
		if arg(0) == nil {
			return nil, nil
		}
		if n.text == "TRIM" {
			return strings.TrimSpace(text(arg(0))), nil
		}
		return strings.ToUpper(text(arg(0))), nil
	case "LENGTH", "CHAR_LENGTH":
		if arg(0) == nil {
			return nil, nil
		}
		if b, ok := arg(0).([]byte); ok {
			return int64(len(b)), nil
		}
		return int64(utf8.RuneCountInString(text(arg(0)))), nil
	case "NULLIF":
		if arg(0) != nil && arg(1) != nil && compare(arg(0), arg(1)) == 0 {
			return nil, nil
		}
		return arg(0), nil
	case "ROUND":
		places, _, _, _ := number(arg(1))
		switch x := arg(0).(type) {
		case int64, nil:
			return x, nil
		case float64:
			m := math.Pow(10, float64(places))
			return math.Round(x*m) / m, nil
		}
		return nil, errors.New("cqldrv: round of a non-number")
	case "DATE_TRUNC":
		if arg(0) == nil || arg(1) == nil {
			return nil, nil
		}
		return dateTrunc(strings.ToLower(text(arg(0))), text(arg(1)))
	case "ABS":
		switch x := arg(0).(type) {
		case int64:
			if x < 0 {
				return -x, nil
			}
			return x, nil
		case float64:
			return math.Abs(x), nil
		case nil:
			return nil, nil
		}
		return nil, errors.New("cqldrv: abs of a non-number")
	case "LOWER":
		if arg(0) == nil {
			return nil, nil
		}
		return strings.ToLower(text(arg(0))), nil
	case "STARTS_WITH", "ENDS_WITH", "HAS_SUBSTRING":
		if arg(0) == nil || arg(1) == nil {
			return nil, nil
		}
		s, sub := text(arg(0)), text(arg(1))
		switch n.text {
		case "STARTS_WITH":
			return boolean(strings.HasPrefix(s, sub)), nil
		case "ENDS_WITH":
			return boolean(strings.HasSuffix(s, sub)), nil
		}
		return boolean(strings.Contains(s, sub)), nil
	case "LIKE_ANY":
		list, _ := arg(1).([]any)
		s := text(arg(0))
		for _, p := range list {
			if p != nil && like(s, text(p), false) {
				return int64(1), nil
			}
		}
		return int64(0), nil
	case "JSON_IS_EMPTY":
		if arg(0) == nil {
			return int64(1), nil
		}
		d, err := doc(arg(0))
		if err != nil {
			return nil, err
		}
		switch x := d.(type) {
		case nil:
			return int64(1), nil
		case []any:
			return boolean(len(x) == 0), nil
		case map[string]any:
			return boolean(len(x) == 0), nil
		}
		return int64(0), nil
	case "JSON_HAS_ANY_KEY", "JSON_HAS_ALL_KEYS":
		if arg(0) == nil {
			return nil, nil
		}
		d, err := doc(arg(0))
		if err != nil {
			return nil, err
		}
		obj, isObj := d.(map[string]any)
		keys, _ := arg(1).([]any)
		all := n.text == "JSON_HAS_ALL_KEYS"
		if !isObj {
			return int64(0), nil
		}
		for _, k := range keys {
			_, has := obj[text(k)]
			if has != all {
				return boolean(has), nil
			}
		}
		return boolean(all), nil
	case "JSON_CONTAINS", "JSON_CONTAINED_BY":
		if arg(0) == nil || arg(1) == nil {
			return nil, nil
		}
		a, err := doc(arg(0))
		if err != nil {
			return nil, err
		}
		b, err := doc(arg(1))
		if err != nil {
			return nil, err
		}
		if n.text == "JSON_CONTAINED_BY" {
			a, b = b, a
		}
		return boolean(contains(a, b, true)), nil
	}
	return nil, errors.New("cqldrv: no function " + strings.ToLower(n.text))
}

func doc(v any) (any, error) {
	var d any
	if err := json.Unmarshal([]byte(text(v)), &d); err != nil {
		return nil, errors.New("cqldrv: a document that is not JSON: " + err.Error())
	}
	return d, nil
}

// contains is jsonb's @>: an object contains another whose every key it has
// with a contained value, an array one whose every element is contained in one
// of its own, a scalar only an equal scalar — and, at the top, an array a
// scalar it holds.
func contains(a, b any, top bool) bool {
	switch y := b.(type) {
	case map[string]any:
		x, ok := a.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range y {
			w, has := x[k]
			if !has || !contains(w, v, false) {
				return false
			}
		}
		return true
	case []any:
		x, ok := a.([]any)
		if !ok {
			return false
		}
		for _, v := range y {
			found := false
			for _, w := range x {
				if contains(w, v, false) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	if x, ok := a.([]any); ok && top {
		for _, w := range x {
			if scalarEq(w, b) {
				return true
			}
		}
		return false
	}
	return scalarEq(a, b)
}

func scalarEq(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		return ok && (x == y || math.IsNaN(x) && math.IsNaN(y))
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case nil:
		return b == nil
	}
	return false
}

// dateTrunc is PostgreSQL's date_trunc over a time held as text, in UTC: a
// week starts on Monday, and a century or a millennium on its year 1.
func dateTrunc(unit, v string) (any, error) {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		if t, err = time.Parse("2006-01-02", v); err != nil {
			return nil, errors.New("cqldrv: date_trunc of " + strconv.Quote(v) + ", not a time")
		}
	}
	t = t.UTC()
	y, m, d := t.Date()
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	switch unit {
	case "microseconds":
		t = t.Truncate(time.Microsecond)
	case "milliseconds":
		t = t.Truncate(time.Millisecond)
	case "second":
		t = t.Truncate(time.Second)
	case "minute":
		t = t.Truncate(time.Minute)
	case "hour":
		t = t.Truncate(time.Hour)
	case "day":
		t = day(y, m, d)
	case "week":
		t = day(y, m, d-(int(t.Weekday())+6)%7)
	case "month":
		t = day(y, m, 1)
	case "quarter":
		t = day(y, (m-1)/3*3+1, 1)
	case "year":
		t = day(y, 1, 1)
	case "decade":
		t = day(y-y%10, 1, 1)
	case "century":
		t = day((y-1)/100*100+1, 1, 1)
	case "millennium":
		t = day((y-1)/1000*1000+1, 1, 1)
	default:
		return nil, errors.New("cqldrv: date_trunc has no unit " + strconv.Quote(unit))
	}
	return t.Format(TimestampFormat), nil
}
