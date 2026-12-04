// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package clickhouse

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gsoultan/storm/v2/schema"
)

// Expression rendering for ClickHouse.
//
// compile/sqlite's renderer with ClickHouse's facts put in. Each difference
// below changes a RESULT, not a spelling:
//
//   - A decimal literal is a Float64 here, and ClickHouse refuses to compare a
//     Decimal with a Float64, so one is written toDecimal128('1.50', 2).
//   - Division is exact: the dividend is widened to a Decimal256 with six
//     guard digits, divided, rounded to the declared scale and narrowed back.
//     ClickHouse's `/` on two integers is a Float64, which is not what a
//     declared numeric means. Dividing by zero is NULL, as on SQLite.
//   - Every aggregate typed numeric is cast to its declared Decimal: avg() is
//     a Float64 here whatever it averages.
//   - lower and upper are lowerUTF8 and upperUTF8: the plain ones fold ASCII
//     only.
//   - lag, lead, first_value and last_value are their in-frame forms over a
//     NULLABLE argument, with the frame PostgreSQL's would have: ClickHouse's
//     own answer a type's default at a partition's edge, where PostgreSQL's
//     answer NULL.
//   - A first value in a declared order is argMin over the order as a tuple
//     (argMax when every term is descending). Mixed directions are refused.

// ErrNoFirstOf is why a first-value aggregate in mixed directions cannot be
// lowered.
var ErrNoFirstOf = errors.New(
	"compile/clickhouse: a first value ordered in mixed directions has no ClickHouse form storm writes; " +
		"order every term the same way")

// ErrLiteralNonFinite is why a NaN or infinite float constant is refused.
var ErrLiteralNonFinite = errors.New("compile/clickhouse: storm writes no NaN or infinite literal")

// exprWriter renders expressions, carrying the first thing it could not lower.
type exprWriter struct {
	b   strings.Builder
	err error
}

func (w *exprWriter) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// Expr renders one expression.
func Expr(e schema.Expr) (string, error) {
	var w exprWriter
	w.writeExpr(e)
	return w.b.String(), w.err
}

// Cond renders one declared predicate.
func Cond(c schema.Cond) (string, error) {
	var w exprWriter
	w.writeCond(c)
	return w.b.String(), w.err
}

// funcNames maps the IR's scalar functions to ClickHouse's where they differ.
var funcNames = map[string]string{
	"lower":  "lowerUTF8",
	"upper":  "upperUTF8",
	"nullif": "nullIf",
}

func (w *exprWriter) writeExpr(e schema.Expr) {
	switch e.Kind {
	case schema.ExprCol:
		if e.Tbl != "" {
			w.b.WriteString(Ident(e.Tbl))
			w.b.WriteByte('.')
		}
		w.b.WriteString(Ident(e.Col))

	case schema.ExprStar:
		w.b.WriteString("*")

	case schema.ExprLit:
		w.literal(e.Lit)

	case schema.ExprParam:
		w.b.WriteString(Placeholder)
		w.b.WriteString(strconv.Itoa(e.Param + 1))

	case schema.ExprFunc:
		if e.Fn == "date_trunc" {
			w.dateTrunc(e)
			return
		}
		fn := e.Fn
		if n, ok := funcNames[fn]; ok {
			fn = n
		}
		w.b.WriteString(fn)
		w.b.WriteByte('(')
		w.writeArgs(e.Args)
		w.b.WriteByte(')')

	case schema.ExprBinary:
		w.writeBinary(e)

	case schema.ExprField:
		// An element range is an ARRAY JOIN here, whose alias IS the
		// element, as raw JSON.
		w.b.WriteString(JSONField(Ident(e.Tbl), e.Col))

	case schema.ExprGrouping:
		// ClickHouse's grouping() is PostgreSQL's GROUPING(): a bit per
		// argument, set where the argument is rolled up.
		w.b.WriteString("grouping(")
		w.writeArgs(e.Args)
		w.b.WriteByte(')')

	case schema.ExprAgg:
		if e.Fn == string(schema.AggFirst) {
			w.writeFirst(e)
			return
		}
		numeric := e.Type.Name == schema.TypeNumeric && !e.Type.Array &&
			e.Fn != string(schema.AggCount)
		if numeric {
			w.b.WriteString("toDecimal128(round(")
		}
		w.b.WriteString(e.Fn)
		w.b.WriteByte('(')
		if e.Distinct {
			w.b.WriteString("DISTINCT ")
		}
		w.writeArgs(e.Args)
		w.b.WriteByte(')')
		if e.Filter != nil {
			w.b.WriteString(" FILTER (WHERE ")
			w.writeCond(*e.Filter)
			w.b.WriteByte(')')
		}
		if e.Over != nil {
			w.writeOver(*e.Over)
		}
		if numeric {
			s := strconv.Itoa(e.Type.Scale)
			w.b.WriteString(", " + s + "), " + s + ")")
		}

	case schema.ExprWindow:
		w.writeWindow(e)
	}
}

// writeWindow renders a window-only function. The four whose PostgreSQL
// answer at a partition's edge is NULL are written over a nullable argument:
// ClickHouse would otherwise answer the type's default there.
func (w *exprWriter) writeWindow(e schema.Expr) {
	switch e.Fn {
	case "lag", "lead":
		// lagInFrame looks only inside the frame, and PostgreSQL's lag ignores
		// the frame: the whole partition is the frame here.
		w.b.WriteString(e.Fn + "InFrame(toNullable(")
		w.writeArgs(e.Args)
		w.b.WriteString("))")
		if e.Over != nil {
			win := *e.Over
			win.Frame = &schema.Frame{Kind: schema.FrameRows,
				Start: schema.FrameBound{Kind: schema.UnboundedPreceding},
				End:   schema.FrameBound{Kind: schema.UnboundedFollowing}}
			w.writeOver(win)
		}
		return
	case "first_value", "last_value":
		w.b.WriteString(e.Fn + "_respect_nulls(toNullable(")
		w.writeArgs(e.Args)
		w.b.WriteString("))")
	default:
		w.b.WriteString(e.Fn)
		w.b.WriteByte('(')
		w.writeArgs(e.Args)
		w.b.WriteByte(')')
	}
	if e.Over != nil {
		w.writeOver(*e.Over)
	}
}

// writeFirst renders a first value in a declared order: the argument at the
// smallest ordering tuple, or the largest when every term descends.
func (w *exprWriter) writeFirst(e schema.Expr) {
	desc := len(e.Within) > 0 && e.Within[0].Desc
	for _, t := range e.Within {
		if t.Desc != desc {
			w.fail(ErrNoFirstOf)
			return
		}
	}
	fn := "argMin"
	if desc {
		fn = "argMax"
	}
	w.b.WriteString(fn + "(toNullable(")
	w.writeArgs(e.Args)
	w.b.WriteString("), (")
	for i, t := range e.Within {
		if i > 0 {
			w.b.WriteString(", ")
		}
		w.writeExpr(t.Expr)
	}
	if len(e.Within) == 1 {
		// A one-element tuple needs its trailing comma.
		w.b.WriteByte(',')
	}
	w.b.WriteString("))")
	if e.Filter != nil {
		w.b.WriteString(" FILTER (WHERE ")
		w.writeCond(*e.Filter)
		w.b.WriteByte(')')
	}
}

// JSONField reads one key of a JSON object as TEXT, which is what
// PostgreSQL's ->> answers: NULL when the key is absent, the string's
// characters for a string, and the JSON spelling for anything else.
func JSONField(doc, key string) string {
	k := quote(key)
	return "if(JSONHas(" + doc + ", " + k + "), if(JSONType(" + doc + ", " + k + ") = 'String', " +
		"JSONExtractString(" + doc + ", " + k + "), if(JSONType(" + doc + ", " + k + ") = 'Null', NULL, " +
		"JSONExtractRaw(" + doc + ", " + k + "))), NULL)"
}

// dateTrunc renders PostgreSQL's date_trunc. ClickHouse has the function, and
// answers a Date for a day or longer; the cast keeps the result a timestamp,
// as the declaration typed it. A week starts on Monday in both.
func (w *exprWriter) dateTrunc(e schema.Expr) {
	if len(e.Args) != 2 || e.Args[0].Kind != schema.ExprLit {
		w.fail(errors.New("compile/clickhouse: date_trunc wants a literal unit"))
		return
	}
	switch unit := e.Args[0].Lit.S; unit {
	case "second", "minute", "hour", "day", "week", "month", "quarter", "year":
		w.b.WriteString("toDateTime64(date_trunc(" + quote(unit) + ", ")
		w.writeExpr(e.Args[1])
		w.b.WriteString("), 6, 'UTC')")
	default:
		w.fail(fmt.Errorf("compile/clickhouse: date_trunc(%q, …) has no ClickHouse form storm writes; "+
			"second, minute, hour, day, week, month, quarter and year do", unit))
	}
}

// writeBinary renders arithmetic, always parenthesised: the IR is a tree, so
// the grouping is already decided.
func (w *exprWriter) writeBinary(e schema.Expr) {
	if len(e.Args) != 2 {
		return
	}
	if e.Arith == schema.ArithDiv {
		s := strconv.Itoa(e.Type.Scale)
		w.b.WriteString("toDecimal128(round(toDecimal256(")
		w.writeExpr(e.Args[0])
		w.b.WriteString(", " + strconv.Itoa(e.Type.Scale+6) + ") / nullIf(")
		w.writeExpr(e.Args[1])
		w.b.WriteString(", 0), " + s + "), " + s + ")")
		return
	}
	w.b.WriteByte('(')
	w.writeExpr(e.Args[0])
	switch e.Arith {
	case schema.ArithAdd:
		w.b.WriteString(" + ")
	case schema.ArithSub:
		w.b.WriteString(" - ")
	case schema.ArithMul:
		w.b.WriteString(" * ")
	default:
		w.fail(fmt.Errorf("compile/clickhouse: no lowering for arithmetic operator %v", e.Arith))
	}
	w.writeExpr(e.Args[1])
	w.b.WriteByte(')')
}

func (w *exprWriter) writeArgs(args []schema.Expr) {
	for i, a := range args {
		if i > 0 {
			w.b.WriteString(", ")
		}
		w.writeExpr(a)
	}
}

// writeOrderBy renders a window's ORDER BY. NULL placement is spelled out
// where ClickHouse's default differs from PostgreSQL's: descending.
func (w *exprWriter) writeOrderBy(terms []schema.OrderTerm) {
	w.b.WriteString("ORDER BY ")
	for i, t := range terms {
		if i > 0 {
			w.b.WriteString(", ")
		}
		w.writeExpr(t.Expr)
		if t.Desc {
			w.b.WriteString(" DESC")
		}
		switch {
		case t.NullsFirst != nil && *t.NullsFirst:
			w.b.WriteString(" NULLS FIRST")
		case t.NullsFirst != nil:
			w.b.WriteString(" NULLS LAST")
		case t.Desc:
			w.b.WriteString(" NULLS FIRST")
		}
	}
}

func (w *exprWriter) writeOver(win schema.Window) {
	w.b.WriteString(" OVER (")
	if len(win.PartitionBy) > 0 {
		w.b.WriteString("PARTITION BY ")
		w.writeArgs(win.PartitionBy)
	}
	if len(win.OrderBy) > 0 {
		if len(win.PartitionBy) > 0 {
			w.b.WriteByte(' ')
		}
		w.writeOrderBy(win.OrderBy)
	}
	if win.Frame != nil {
		if len(win.PartitionBy) > 0 || len(win.OrderBy) > 0 {
			w.b.WriteByte(' ')
		}
		if win.Frame.Kind == schema.FrameRange {
			w.b.WriteString("RANGE BETWEEN ")
		} else {
			w.b.WriteString("ROWS BETWEEN ")
		}
		w.writeBound(win.Frame.Start)
		w.b.WriteString(" AND ")
		w.writeBound(win.Frame.End)
	}
	w.b.WriteByte(')')
}

func (w *exprWriter) writeBound(bound schema.FrameBound) {
	switch bound.Kind {
	case schema.UnboundedPreceding:
		w.b.WriteString("UNBOUNDED PRECEDING")
	case schema.Preceding:
		w.b.WriteString(strconv.Itoa(bound.N))
		w.b.WriteString(" PRECEDING")
	case schema.CurrentRow:
		w.b.WriteString("CURRENT ROW")
	case schema.Following:
		w.b.WriteString(strconv.Itoa(bound.N))
		w.b.WriteString(" FOLLOWING")
	case schema.UnboundedFollowing:
		w.b.WriteString("UNBOUNDED FOLLOWING")
	}
}

func (w *exprWriter) writeCond(c schema.Cond) {
	switch c.Kind {
	case schema.CondCmp:
		w.writeExpr(c.Left)
		w.b.WriteByte(' ')
		w.b.WriteString(string(c.Op))
		w.b.WriteByte(' ')
		w.writeExpr(c.Right)

	case schema.CondIsNull:
		w.writeExpr(c.Left)
		w.b.WriteString(" IS NULL")

	case schema.CondIsNotNull:
		w.writeExpr(c.Left)
		w.b.WriteString(" IS NOT NULL")

	case schema.CondNot:
		w.b.WriteString("NOT (")
		if len(c.Args) > 0 {
			w.writeCond(c.Args[0])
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
			w.writeCond(a)
		}
		w.b.WriteByte(')')
	}
}

// literal renders a declaration-time constant in ClickHouse's spelling.
func (w *exprWriter) literal(l schema.Literal) {
	switch l.Kind {
	case schema.TypeText, schema.TypeVarchar:
		w.b.WriteString(quote(l.S))
	case schema.TypeInt2, schema.TypeInt4, schema.TypeInt8:
		w.b.WriteString(strconv.FormatInt(l.I, 10))
	case schema.TypeFloat4, schema.TypeFloat8:
		if math.IsNaN(l.F) || math.IsInf(l.F, 0) {
			w.fail(ErrLiteralNonFinite)
			return
		}
		w.b.WriteString(strconv.FormatFloat(l.F, 'e', -1, 64))
	case schema.TypeNumeric:
		if !isDecimalText(l.S) {
			w.fail(fmt.Errorf("compile/clickhouse: decimal literal %q", l.S))
			return
		}
		scale := 0
		if i := strings.IndexByte(l.S, '.'); i >= 0 {
			scale = len(l.S) - i - 1
		}
		w.b.WriteString("toDecimal128(" + quote(l.S) + ", " + strconv.Itoa(scale) + ")")
	case schema.TypeTimestamptz:
		ts, err := time.Parse(time.RFC3339Nano, l.S)
		if err != nil {
			w.fail(fmt.Errorf("compile/clickhouse: timestamp literal %q: %w", l.S, err))
			return
		}
		w.b.WriteString("toDateTime64(" + quote(ts.UTC().Format("2006-01-02 15:04:05.999999")) + ", 6, 'UTC')")
	case schema.TypeBool:
		if l.B {
			w.b.WriteString("true")
		} else {
			w.b.WriteString("false")
		}
	default:
		w.fail(fmt.Errorf("compile/clickhouse: a %s literal has no ClickHouse spelling storm writes", l.Kind))
	}
}

// quote writes a string literal. A backslash is an escape inside ClickHouse's
// quotes, so it is doubled along with the quote.
func quote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
}

// isDecimalText reports whether s is an optionally signed decimal numeral.
func isDecimalText(s string) bool {
	if s != "" && s[0] == '-' {
		s = s[1:]
	}
	digits, dot := 0, false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return digits > 0
}

// GroupBy renders the grouping clause, ROLLUP, CUBE and GROUPING SETS
// included: ClickHouse has all three, and with group_by_use_nulls a
// rolled-up column is NULL in a subtotal row, as it is in PostgreSQL.
func GroupBy(agg *schema.Aggregate) (string, error) {
	if len(agg.By) == 0 {
		return "", nil
	}
	var w exprWriter
	w.b.WriteString(" GROUP BY ")
	list := func() {
		for i, g := range agg.By {
			if i > 0 {
				w.b.WriteString(", ")
			}
			w.writeExpr(g.Expr)
		}
	}
	if agg.Sets == nil {
		list()
		return w.b.String(), w.err
	}
	switch agg.Sets.Kind {
	case schema.SetsRollup:
		w.b.WriteString("ROLLUP(")
		list()
		w.b.WriteByte(')')
	case schema.SetsCube:
		w.b.WriteString("CUBE(")
		list()
		w.b.WriteByte(')')
	default:
		w.b.WriteString("GROUPING SETS (")
		for i, set := range agg.Sets.Sets {
			if i > 0 {
				w.b.WriteString(", ")
			}
			w.b.WriteByte('(')
			for j, idx := range set {
				if j > 0 {
					w.b.WriteString(", ")
				}
				w.writeExpr(agg.By[idx].Expr)
			}
			w.b.WriteByte(')')
		}
		w.b.WriteByte(')')
	}
	return w.b.String(), w.err
}
