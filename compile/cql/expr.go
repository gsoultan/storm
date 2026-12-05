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
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gsoultan/storm/v2/schema"
)

// Declared expressions — a join's outputs, ON and WHERE — as
// runtime/caduceusdrv/cqldrv evaluates them: columns, literals, parameters,
// + - * /, comparisons, IS [NOT] NULL, NOT, AND, OR, and the functions in
// Functions. An aggregate, a window, a JSON field or any other function is
// refused by name until the stage that runs it.

// Functions are the functions cqldrv evaluates, by their names.
var Functions = map[string]bool{
	"lower": true, "upper": true, "trim": true, "length": true, "char_length": true,
	"abs": true, "coalesce": true,
}

// ErrNotYet is why a declared expression is refused: cqldrv does not
// evaluate it yet.
var ErrNotYet = errors.New("compile/cql: not run on Cassandra yet")

// TimestampFormat is how cqldrv holds a time, so a timestamp literal compares
// with a column as text.
const TimestampFormat = "2006-01-02T15:04:05.000000000Z"

type exprWriter struct {
	b   strings.Builder
	err error
}

func (w *exprWriter) fail(what string) {
	if w.err == nil {
		w.err = errors.New(ErrNotYet.Error() + ": " + what)
	}
}

// Expr renders one expression.
func Expr(e schema.Expr) (string, error) {
	var w exprWriter
	w.expr(e)
	return w.b.String(), w.err
}

// Cond renders one declared predicate.
func Cond(c schema.Cond) (string, error) {
	var w exprWriter
	w.cond(c)
	return w.b.String(), w.err
}

func (w *exprWriter) expr(e schema.Expr) {
	switch e.Kind {
	case schema.ExprCol:
		if e.Tbl != "" {
			w.b.WriteString(Ident(e.Tbl) + ".")
		}
		w.b.WriteString(Ident(e.Col))
	case schema.ExprLit:
		w.literal(e.Lit)
	case schema.ExprParam:
		w.b.WriteString(Placeholder + strconv.Itoa(e.Param+1))
	case schema.ExprFunc:
		if !Functions[e.Fn] {
			w.fail("the function " + e.Fn)
			return
		}
		w.b.WriteString(e.Fn + "(")
		for i, a := range e.Args {
			if i > 0 {
				w.b.WriteString(", ")
			}
			w.expr(a)
		}
		w.b.WriteByte(')')
	case schema.ExprBinary:
		if len(e.Args) != 2 {
			w.fail("an operator without two operands")
			return
		}
		op := map[schema.ArithOp]string{schema.ArithAdd: " + ", schema.ArithSub: " - ",
			schema.ArithMul: " * ", schema.ArithDiv: " / "}[e.Arith]
		if op == "" {
			w.fail("an arithmetic operator")
			return
		}
		w.b.WriteByte('(')
		w.expr(e.Args[0])
		w.b.WriteString(op)
		w.expr(e.Args[1])
		w.b.WriteByte(')')
	case schema.ExprAgg:
		w.fail("the aggregate " + e.Fn)
	case schema.ExprWindow:
		w.fail("the window function " + e.Fn)
	case schema.ExprField:
		w.fail("a JSON field")
	case schema.ExprGrouping:
		w.fail("GROUPING")
	default:
		w.fail("a * or an expression of an unknown kind")
	}
}

func (w *exprWriter) literal(l schema.Literal) {
	switch l.Kind {
	case schema.TypeText, schema.TypeVarchar:
		w.b.WriteString("'" + strings.ReplaceAll(l.S, "'", "''") + "'")
	case schema.TypeInt2, schema.TypeInt4, schema.TypeInt8:
		w.b.WriteString(strconv.FormatInt(l.I, 10))
	case schema.TypeFloat4, schema.TypeFloat8:
		if math.IsNaN(l.F) || math.IsInf(l.F, 0) {
			w.fail("a NaN or infinite literal")
			return
		}
		w.b.WriteString(strconv.FormatFloat(l.F, 'g', -1, 64))
	case schema.TypeBool:
		if l.B {
			w.b.WriteString("TRUE")
		} else {
			w.b.WriteString("FALSE")
		}
	case schema.TypeTimestamptz:
		ts, err := time.Parse(time.RFC3339Nano, l.S)
		if err != nil {
			w.fail("the timestamp literal " + strconv.Quote(l.S))
			return
		}
		w.b.WriteString("'" + ts.UTC().Format(TimestampFormat) + "'")
	default:
		w.fail("a " + string(l.Kind) + " literal")
	}
}

func (w *exprWriter) cond(c schema.Cond) {
	switch c.Kind {
	case schema.CondCmp:
		w.expr(c.Left)
		w.b.WriteString(" " + string(c.Op) + " ")
		w.expr(c.Right)
	case schema.CondIsNull:
		w.expr(c.Left)
		w.b.WriteString(" IS NULL")
	case schema.CondIsNotNull:
		w.expr(c.Left)
		w.b.WriteString(" IS NOT NULL")
	case schema.CondNot:
		w.b.WriteString("NOT (")
		if len(c.Args) > 0 {
			w.cond(c.Args[0])
		}
		w.b.WriteByte(')')
	case schema.CondAnd, schema.CondOr:
		sep := " AND "
		if c.Kind == schema.CondOr {
			sep = " OR "
		}
		w.b.WriteByte('(')
		for i, a := range c.Args {
			if i > 0 {
				w.b.WriteString(sep)
			}
			w.cond(a)
		}
		w.b.WriteByte(')')
	default:
		w.fail("a predicate of an unknown kind")
	}
}
