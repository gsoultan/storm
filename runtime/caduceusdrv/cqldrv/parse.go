// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

import (
	"errors"
	"strconv"
	"strings"
	"sync"
)

// parser reads the statements compile/cql writes: a small grammar, since the
// generator is its only author, and a closed one — a statement outside it is
// an error, never a guess.
type parser struct {
	src   string
	kinds []tokKind
	texts []string
	raws  []string // as written: a bare word's case
	i     int
}

type tokKind uint8

const (
	tEOF tokKind = iota
	tIdent
	tWord // an unquoted keyword or function name, upper-cased
	tNum
	tStr
	tParam
	tPunct
)

// The parsed statements, by text, bounded the way runtime's shape caches are.
var (
	parsedMu sync.RWMutex
	parsed   = map[string]*stmt{}
)

const parsedCap = 4096

func parseCached(q string) (*stmt, error) {
	parsedMu.RLock()
	st := parsed[q]
	parsedMu.RUnlock()
	if st != nil {
		return st, nil
	}
	st, err := parse(q)
	if err != nil {
		return nil, err
	}
	parsedMu.Lock()
	if len(parsed) >= parsedCap {
		parsed = map[string]*stmt{}
	}
	parsed[q] = st
	parsedMu.Unlock()
	return st, nil
}

func parse(q string) (*stmt, error) {
	p := &parser{src: q}
	if err := p.lex(); err != nil {
		return nil, err
	}
	st, err := p.statement()
	if err != nil {
		return nil, errors.New("cqldrv: " + err.Error() + " in: " + q)
	}
	return st, nil
}

// parseExpr reads one expression, a column's default.
func parseExpr(src string) (*node, error) {
	p := &parser{src: src}
	if err := p.lex(); err != nil {
		return nil, err
	}
	n, err := p.expr()
	if err == nil && p.kind() != tEOF {
		err = p.unexpected()
	}
	if err != nil {
		return nil, errors.New("cqldrv: " + err.Error() + " in: " + src)
	}
	return n, nil
}

func (p *parser) lex() error {
	s := p.src
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '"':
			j, text, err := quoted(s, i, '"')
			if err != nil {
				return err
			}
			p.push(tIdent, text)
			i = j
		case c == '\'':
			j, text, err := quoted(s, i, '\'')
			if err != nil {
				return err
			}
			p.push(tStr, text)
			i = j
		case c == '?':
			j := i + 1
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			if j == i+1 {
				return errors.New("cqldrv: a parameter without a number in: " + s)
			}
			p.push(tParam, s[i+1:j])
			i = j
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			j := i
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '.' || s[j] == 'e' || s[j] == 'E' ||
				(s[j] == '-' || s[j] == '+') && (s[j-1] == 'e' || s[j-1] == 'E')) {
				j++
			}
			p.push(tNum, s[i:j])
			i = j
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(s) && (s[j] == '_' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' ||
				s[j] >= '0' && s[j] <= '9') {
				j++
			}
			p.push(tWord, strings.ToUpper(s[i:j]))
			p.raws[len(p.raws)-1] = s[i:j]
			i = j
		default:
			n := 1
			if i+1 < len(s) {
				switch s[i : i+2] {
				case "<>", "<=", ">=", "!=", "||":
					n = 2
				}
			}
			p.push(tPunct, s[i:i+n])
			i += n
		}
	}
	p.push(tEOF, "")
	return nil
}

// quoted reads a quoted token whose quote is escaped by doubling.
func quoted(s string, i int, q byte) (int, string, error) {
	var b strings.Builder
	for j := i + 1; j < len(s); j++ {
		if s[j] != q {
			b.WriteByte(s[j])
			continue
		}
		if j+1 < len(s) && s[j+1] == q {
			b.WriteByte(q)
			j++
			continue
		}
		return j + 1, b.String(), nil
	}
	return 0, "", errors.New("cqldrv: an unterminated quote in: " + s)
}

func (p *parser) push(k tokKind, text string) {
	p.kinds = append(p.kinds, k)
	p.texts = append(p.texts, text)
	p.raws = append(p.raws, text)
}

func (p *parser) kind() tokKind { return p.kinds[p.i] }
func (p *parser) text() string  { return p.texts[p.i] }

func (p *parser) is(k tokKind, text string) bool { return p.kinds[p.i] == k && p.texts[p.i] == text }

// word consumes keyword w if it is next.
func (p *parser) word(w string) bool {
	if p.is(tWord, w) {
		p.i++
		return true
	}
	return false
}

func (p *parser) punct(s string) bool {
	if p.is(tPunct, s) {
		p.i++
		return true
	}
	return false
}

func (p *parser) unexpected() error {
	if p.kind() == tEOF {
		return errors.New("an unexpected end")
	}
	return errors.New("unexpected " + strconv.Quote(p.text()))
}

func (p *parser) expect(ok bool) error {
	if ok {
		return nil
	}
	return p.unexpected()
}

func (p *parser) ident() (string, error) {
	if p.kind() != tIdent {
		return "", p.unexpected()
	}
	s := p.text()
	p.i++
	return s, nil
}

func (p *parser) statement() (*stmt, error) {
	var (
		st  *stmt
		err error
	)
	switch {
	case p.is(tPunct, "("):
		st, err = p.unionStmt()
	case p.word("SELECT"):
		st, err = p.selectStmt()
	case p.word("INSERT"):
		st, err = p.insertStmt()
	case p.word("UPDATE"):
		st, err = p.updateStmt()
	case p.word("DELETE"):
		st, err = p.deleteStmt()
	default:
		return nil, p.unexpected()
	}
	if err != nil {
		return nil, err
	}
	if p.kind() != tEOF {
		return nil, p.unexpected()
	}
	return st, nil
}

func (p *parser) selectStmt() (*stmt, error) {
	st := &stmt{kind: kSelect}
	switch {
	case p.is(tWord, "COUNT") && p.countAll():
		p.i++
		if err := p.expect(p.punct("(") && p.punct("*") && p.punct(")")); err != nil {
			return nil, err
		}
		st.sel = selCount
	case p.is(tNum, "1"):
		p.i++
		st.sel = selOne
	default:
		plain := true
		for {
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			name := ""
			if p.word("AS") {
				if name, err = p.ident(); err != nil {
					return nil, err
				}
			}
			plain = plain && name == "" && e.op == opIdent && e.lit == nil
			st.outs, st.outNames = append(st.outs, e), append(st.outNames, name)
			if !p.punct(",") {
				break
			}
		}
		if plain {
			for _, e := range st.outs {
				st.cols = append(st.cols, e.text)
			}
			st.outs, st.outNames = nil, nil
		}
	}
	if err := p.expect(p.word("FROM")); err != nil {
		return nil, err
	}
	var err error
	if st.table, err = p.ident(); err != nil {
		return nil, err
	}
	if p.word("AS") {
		if st.alias, err = p.ident(); err != nil {
			return nil, err
		}
	}
	for {
		left := p.word("LEFT")
		if !p.word("JOIN") {
			if left {
				return nil, p.unexpected()
			}
			break
		}
		t, err := p.ident()
		if err != nil {
			return nil, err
		}
		a := ""
		if p.word("AS") {
			if a, err = p.ident(); err != nil {
				return nil, err
			}
		}
		if err := p.expect(p.word("ON")); err != nil {
			return nil, err
		}
		on, err := p.expr()
		if err != nil {
			return nil, err
		}
		st.jtabs, st.jalias, st.jleft, st.jon = append(st.jtabs, t), append(st.jalias, a), append(st.jleft, left), append(st.jon, on)
	}
	if len(st.jtabs) > 0 && st.sel == selCols && st.outs == nil {
		// A join's plain columns are resolved across its tables too.
		for _, c := range st.cols {
			st.outs, st.outNames = append(st.outs, &node{op: opIdent, text: c, col: -1}), append(st.outNames, "")
		}
		st.cols = nil
	}
	if st.where, err = p.whereClause(); err != nil {
		return nil, err
	}
	if p.word("GROUP") {
		if err := p.expect(p.word("BY")); err != nil {
			return nil, err
		}
		for {
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			st.group = append(st.group, e)
			if !p.punct(",") {
				break
			}
		}
	}
	if p.word("HAVING") {
		if st.having, err = p.expr(); err != nil {
			return nil, err
		}
	}
	return st, p.tail(st)
}

// tail is a read's ORDER BY, LIMIT [PER] and OFFSET, each optional.
func (p *parser) tail(st *stmt) error {
	var err error
	if up := p.word("ASCEND"); up || p.word("DESCEND") {
		// A traversal: the WHERE reads the roots, then each level follows
		// the parent column, down to the rows pointing at the level's keys
		// or up to the rows the level points at, to DEPTH levels in all.
		st.rdir = 1
		if up {
			st.rdir = 2
		}
		if st.rparent, err = p.ident(); err != nil {
			return err
		}
		if err := p.expect(p.word("DEPTH")); err != nil {
			return err
		}
		if st.rdepth, err = p.primary(); err != nil {
			return err
		}
	}
	if p.word("ORDER") {
		if err := p.expect(p.word("BY")); err != nil {
			return err
		}
		for {
			e, err := p.expr()
			if err != nil {
				return err
			}
			desc := false
			if p.word("DESC") {
				desc = true
			} else {
				p.word("ASC")
			}
			// PostgreSQL's default: NULLs sort as the largest value.
			first := desc
			if p.word("NULLS") {
				switch {
				case p.word("FIRST"):
					first = true
				case p.word("LAST"):
					first = false
				default:
					return p.unexpected()
				}
			}
			st.order, st.desc, st.nulls = append(st.order, e), append(st.desc, desc), append(st.nulls, first)
			if !p.punct(",") {
				break
			}
		}
	}
	if p.word("LIMIT") {
		if st.limit, err = p.primary(); err != nil {
			return err
		}
		if p.word("PER") {
			if st.per, err = p.ident(); err != nil {
				return err
			}
		}
	}
	if p.word("OFFSET") {
		if st.offset, err = p.primary(); err != nil {
			return err
		}
	}
	return nil
}

// unionStmt is (SELECT …) UNION [ALL] (SELECT …) … [ORDER BY …] [LIMIT …]:
// each branch a SELECT of named outputs over one table.
func (p *parser) unionStmt() (*stmt, error) {
	st := &stmt{kind: kSelect}
	for {
		if err := p.expect(p.punct("(") && p.word("SELECT")); err != nil {
			return nil, err
		}
		br, err := p.selectStmt()
		if err != nil {
			return nil, err
		}
		if err := p.expect(p.punct(")")); err != nil {
			return nil, err
		}
		if br.sel != selCols || br.outs == nil || len(st.branches) > 0 && len(br.outs) != len(st.branches[0].outs) {
			return nil, errors.New("cqldrv: a UNION's branches each select the same number of named outputs")
		}
		st.branches = append(st.branches, br)
		if !p.word("UNION") {
			break
		}
		if !p.word("ALL") {
			st.distinct = true
		}
	}
	st.table, st.outNames = st.branches[0].table, st.branches[0].outNames
	return st, p.tail(st)
}

func (p *parser) whereClause() (*node, error) {
	if !p.word("WHERE") {
		return nil, nil
	}
	return p.expr()
}

func (p *parser) insertStmt() (*stmt, error) {
	st := &stmt{kind: kInsert}
	if err := p.expect(p.word("INTO")); err != nil {
		return nil, err
	}
	var err error
	if st.table, err = p.ident(); err != nil {
		return nil, err
	}
	if err := p.expect(p.punct("(")); err != nil {
		return nil, err
	}
	for {
		c, err := p.ident()
		if err != nil {
			return nil, err
		}
		st.cols = append(st.cols, c)
		if !p.punct(",") {
			break
		}
	}
	if err := p.expect(p.punct(")") && p.word("VALUES")); err != nil {
		return nil, err
	}
	for {
		if err := p.expect(p.punct("(")); err != nil {
			return nil, err
		}
		row := make([]*node, 0, len(st.cols))
		for {
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			row = append(row, e)
			if !p.punct(",") {
				break
			}
		}
		if err := p.expect(p.punct(")")); err != nil {
			return nil, err
		}
		if len(row) != len(st.cols) {
			return nil, errors.New("a VALUES row of " + strconv.Itoa(len(row)) + " for " +
				strconv.Itoa(len(st.cols)) + " columns")
		}
		st.rows = append(st.rows, row)
		if !p.punct(",") {
			break
		}
	}
	return st, nil
}

func (p *parser) updateStmt() (*stmt, error) {
	st := &stmt{kind: kUpdate}
	var err error
	if st.table, err = p.ident(); err != nil {
		return nil, err
	}
	if err := p.expect(p.word("SET")); err != nil {
		return nil, err
	}
	for {
		c, err := p.ident()
		if err != nil {
			return nil, err
		}
		if err := p.expect(p.punct("=")); err != nil {
			return nil, err
		}
		e, err := p.expr()
		if err != nil {
			return nil, err
		}
		st.cols, st.sets = append(st.cols, c), append(st.sets, e)
		if !p.punct(",") {
			break
		}
	}
	if st.where, err = p.whereClause(); err != nil {
		return nil, err
	}
	return st, nil
}

func (p *parser) deleteStmt() (*stmt, error) {
	st := &stmt{kind: kDelete}
	if err := p.expect(p.word("FROM")); err != nil {
		return nil, err
	}
	var err error
	if st.table, err = p.ident(); err != nil {
		return nil, err
	}
	if st.where, err = p.whereClause(); err != nil {
		return nil, err
	}
	return st, nil
}

// expr is OR, the loosest binding.
func (p *parser) expr() (*node, error) {
	l, err := p.and()
	if err != nil {
		return nil, err
	}
	for p.word("OR") {
		r, err := p.and()
		if err != nil {
			return nil, err
		}
		l = &node{op: opOr, kids: []*node{l, r}}
	}
	return l, nil
}

func (p *parser) and() (*node, error) {
	l, err := p.not()
	if err != nil {
		return nil, err
	}
	for p.word("AND") {
		r, err := p.not()
		if err != nil {
			return nil, err
		}
		l = &node{op: opAnd, kids: []*node{l, r}}
	}
	return l, nil
}

func (p *parser) not() (*node, error) {
	if p.word("NOT") {
		n, err := p.not()
		if err != nil {
			return nil, err
		}
		return &node{op: opNot, kids: []*node{n}}, nil
	}
	return p.comparison()
}

func (p *parser) comparison() (*node, error) {
	l, err := p.additive()
	if err != nil {
		return nil, err
	}
	switch {
	case p.kind() == tPunct && isCmp(p.text()):
		op := p.text()
		if op == "!=" {
			op = "<>"
		}
		p.i++
		r, err := p.additive()
		if err != nil {
			return nil, err
		}
		return &node{op: opBinary, text: op, kids: []*node{l, r}}, nil
	case p.word("IS"):
		not := p.word("NOT")
		if err := p.expect(p.word("NULL")); err != nil {
			return nil, err
		}
		return &node{op: opIsNull, not: not, kids: []*node{l}}, nil
	}
	not := p.word("NOT")
	switch {
	case p.is(tWord, "LIKE"), p.is(tWord, "ILIKE"):
		kw := p.text()
		p.i++
		r, err := p.additive()
		if err != nil {
			return nil, err
		}
		return &node{op: opLike, text: kw, not: not, kids: []*node{l, r}}, nil
	case p.word("BETWEEN"):
		lo, err := p.additive()
		if err != nil {
			return nil, err
		}
		if err := p.expect(p.word("AND")); err != nil {
			return nil, err
		}
		hi, err := p.additive()
		if err != nil {
			return nil, err
		}
		n := &node{op: opAnd, kids: []*node{
			{op: opBinary, text: ">=", kids: []*node{l, lo}},
			{op: opBinary, text: "<=", kids: []*node{l, hi}},
		}}
		if not {
			n = &node{op: opNot, kids: []*node{n}}
		}
		return n, nil
	case p.word("IN"):
		r, err := p.primary()
		if err != nil {
			return nil, err
		}
		return &node{op: opIn, not: not, kids: []*node{l, r}}, nil
	}
	if not {
		return nil, p.unexpected()
	}
	return l, nil
}

// reserved are the words that are never a bare column name.
var reserved = map[string]bool{
	"AND": true, "OR": true, "NOT": true, "IS": true, "IN": true, "LIKE": true, "ILIKE": true,
	"BETWEEN": true, "WHEN": true, "THEN": true, "ELSE": true, "END": true, "SELECT": true, "FROM": true,
	"WHERE": true, "ORDER": true, "BY": true, "LIMIT": true, "OFFSET": true, "SET": true, "VALUES": true,
	"ASC": true, "DESC": true, "NULLS": true, "PER": true, "AS": true, "JOIN": true, "LEFT": true, "ON": true,
	"GROUP": true, "HAVING": true, "DISTINCT": true, "FILTER": true, "UNION": true, "ALL": true, "ASCEND": true, "DESCEND": true, "DEPTH": true,
}

func isCmp(s string) bool {
	switch s {
	case "=", "<>", "!=", "<", "<=", ">", ">=":
		return true
	}
	return false
}

func (p *parser) additive() (*node, error) {
	l, err := p.multiplicative()
	if err != nil {
		return nil, err
	}
	for p.is(tPunct, "+") || p.is(tPunct, "-") || p.is(tPunct, "||") {
		op := p.text()
		p.i++
		r, err := p.multiplicative()
		if err != nil {
			return nil, err
		}
		l = &node{op: opBinary, text: op, kids: []*node{l, r}}
	}
	return l, nil
}

func (p *parser) multiplicative() (*node, error) {
	l, err := p.unary()
	if err != nil {
		return nil, err
	}
	for p.is(tPunct, "*") || p.is(tPunct, "/") {
		op := p.text()
		p.i++
		r, err := p.unary()
		if err != nil {
			return nil, err
		}
		l = &node{op: opBinary, text: op, kids: []*node{l, r}}
	}
	return l, nil
}

func (p *parser) unary() (*node, error) {
	if p.punct("-") {
		n, err := p.unary()
		if err != nil {
			return nil, err
		}
		return &node{op: opNeg, kids: []*node{n}}, nil
	}
	return p.primary()
}

func (p *parser) primary() (*node, error) {
	switch p.kind() {
	case tParam:
		n, err := strconv.Atoi(p.text())
		if err != nil || n < 1 {
			return nil, p.unexpected()
		}
		p.i++
		return &node{op: opParam, arg: n}, nil
	case tNum:
		t := p.text()
		p.i++
		if v, err := strconv.ParseInt(t, 10, 64); err == nil {
			return &node{op: opLit, lit: v}, nil
		}
		v, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return nil, errors.New("a malformed number " + t)
		}
		return &node{op: opLit, lit: v}, nil
	case tStr:
		t := p.text()
		p.i++
		return &node{op: opLit, lit: t}, nil
	case tIdent:
		name := p.text()
		p.i++
		if p.punct(".") {
			// A qualified name: name is the table or its alias.
			col, err := p.ident()
			if err != nil {
				return nil, err
			}
			return &node{op: opIdent, text: col, lit: name, col: -1}, nil
		}
		return &node{op: opIdent, text: name, col: -1}, nil
	case tPunct:
		if p.punct("*") {
			return &node{op: opStar}, nil
		}
		if !p.punct("(") {
			return nil, p.unexpected()
		}
		var kids []*node
		for {
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			kids = append(kids, e)
			if !p.punct(",") {
				break
			}
		}
		if err := p.expect(p.punct(")")); err != nil {
			return nil, err
		}
		if len(kids) == 1 {
			return kids[0], nil
		}
		return &node{op: opTuple, kids: kids}, nil
	case tWord:
		w := p.text()
		p.i++
		switch w {
		case "NULL":
			return &node{op: opLit}, nil
		case "TRUE":
			return &node{op: opLit, lit: int64(1)}, nil
		case "FALSE":
			return &node{op: opLit, lit: int64(0)}, nil
		case "CASE":
			return p.caseExpr()
		case "EXISTS":
			return p.exists()
		}
		if !p.punct("(") {
			if reserved[w] {
				return nil, errors.New("unexpected " + strconv.Quote(w))
			}
			// A bare name is a column, folded to lower case as PostgreSQL
			// folds it: a model's CHECK and generated expressions are
			// written that way.
			return &node{op: opIdent, text: strings.ToLower(p.raws[p.i-1]), col: -1}, nil
		}
		if aggregates[w] {
			return p.aggregate(w)
		}
		n := &node{op: opCall, text: w}
		if p.punct(")") {
			return n, nil
		}
		for {
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			n.kids = append(n.kids, e)
			if !p.punct(",") {
				break
			}
		}
		return n, p.expect(p.punct(")"))
	}
	return nil, p.unexpected()
}

// countAll reports SELECT count(*) FROM, the count of a read's rows, as
// against a count among an aggregation's outputs.
func (p *parser) countAll() bool {
	at := p.i + 1
	for _, want := range []string{"(", "*", ")"} {
		if at >= len(p.kinds) || p.kinds[at] != tPunct || p.texts[at] != want {
			return false
		}
		at++
	}
	return at < len(p.kinds) && p.kinds[at] == tWord && p.texts[at] == "FROM"
}

// aggregates are the aggregate functions an aggregation's outputs, HAVING
// and FILTER may use.
var aggregates = map[string]bool{"COUNT": true, "SUM": true, "AVG": true, "MIN": true, "MAX": true}

// aggregate is fn([DISTINCT] arg | *) [FILTER (WHERE cond)], after its name
// and the opening parenthesis: kids[0] is the argument, kids[1] the filter.
func (p *parser) aggregate(fn string) (*node, error) {
	n := &node{op: opAgg, text: fn, not: p.word("DISTINCT")}
	arg, err := p.expr()
	if err != nil {
		return nil, err
	}
	n.kids = []*node{arg}
	if err := p.expect(p.punct(")")); err != nil {
		return nil, err
	}
	if p.word("FILTER") {
		if err := p.expect(p.punct("(") && p.word("WHERE")); err != nil {
			return nil, err
		}
		f, err := p.expr()
		if err != nil {
			return nil, err
		}
		n.kids = append(n.kids, f)
		if err := p.expect(p.punct(")")); err != nil {
			return nil, err
		}
	}
	return n, nil
}

// exists is EXISTS (SELECT 1 FROM "t" [AS "a"] WHERE …), after its word.
func (p *parser) exists() (*node, error) {
	if err := p.expect(p.punct("(") && p.word("SELECT") && p.is(tNum, "1")); err != nil {
		return nil, err
	}
	p.i++
	if err := p.expect(p.word("FROM")); err != nil {
		return nil, err
	}
	t, err := p.ident()
	if err != nil {
		return nil, err
	}
	n := &node{op: opExists, text: t, lit: ""}
	if p.word("AS") {
		a, err := p.ident()
		if err != nil {
			return nil, err
		}
		n.lit = a
	}
	w, err := p.whereClause()
	if err != nil {
		return nil, err
	}
	n.kids = []*node{w}
	return n, p.expect(p.punct(")"))
}

func (p *parser) caseExpr() (*node, error) {
	n := &node{op: opCase}
	for p.word("WHEN") {
		w, err := p.expr()
		if err != nil {
			return nil, err
		}
		if err := p.expect(p.word("THEN")); err != nil {
			return nil, err
		}
		t, err := p.expr()
		if err != nil {
			return nil, err
		}
		n.kids = append(n.kids, w, t)
	}
	if len(n.kids) == 0 {
		return nil, p.unexpected()
	}
	if p.word("ELSE") {
		e, err := p.expr()
		if err != nil {
			return nil, err
		}
		n.kids, n.text = append(n.kids, e), "else"
	}
	return n, p.expect(p.word("END"))
}
