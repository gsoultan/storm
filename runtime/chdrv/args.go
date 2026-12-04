// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chdrv

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gsoultan/storm/v2/runtime"
)

// Bind rewrites a statement's numbered parameters into the bare `?` the
// server binds, and returns the arguments in the order those now appear: a
// number written twice binds its value twice. A Decimal's placeholder becomes
// a cast at the Decimal's own scale, so it compares with a Decimal column as
// one rather than as a String.
//
// A `?` inside a quoted literal or identifier is text, not a parameter. A
// statement with no numbered parameter is passed through as it is.
func Bind(query string, args []any) (string, []any, error) {
	if !strings.Contains(query, "?") {
		return query, bindValues(args), nil
	}
	var (
		b    strings.Builder
		out  = make([]any, 0, len(args))
		seen bool
	)
	b.Grow(len(query) + 16)
	for i := 0; i < len(query); i++ {
		c := query[i]
		switch c {
		case '\'', '"', '`':
			j := closeQuote(query, i)
			b.WriteString(query[i:j])
			i = j - 1
			continue
		case '?':
			j := i + 1
			for j < len(query) && query[j] >= '0' && query[j] <= '9' {
				j++
			}
			if j == i+1 {
				b.WriteByte(c)
				continue
			}
			n, err := strconv.Atoi(query[i+1 : j])
			if err != nil || n < 1 || n > len(args) {
				return "", nil, fmt.Errorf("chdrv: parameter ?%s has no argument (%d given)", query[i+1:j], len(args))
			}
			seen = true
			v := value(args[n-1])
			if d, ok := v.(decimalArg); ok {
				b.WriteString("toDecimal256(?, " + strconv.Itoa(d.scale) + ")")
				out = append(out, d.text)
			} else {
				b.WriteByte('?')
				out = append(out, v)
			}
			i = j - 1
			continue
		}
		b.WriteByte(c)
	}
	if !seen {
		return query, bindValues(args), nil
	}
	return b.String(), out, nil
}

// closeQuote is the index just past the quoted run that opens at i. A
// backslash escapes inside ClickHouse's quotes, and a doubled quote is one.
func closeQuote(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case q:
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j + 1
		}
	}
	return len(s)
}

func bindValues(args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		v := value(a)
		if d, ok := v.(decimalArg); ok {
			v = d.text
		}
		out[i] = v
	}
	return out
}

// decimalArg is a Decimal on its way to a cast at its own scale.
type decimalArg struct {
	text  string
	scale int
}

func decimal(d runtime.Decimal) decimalArg {
	s := d.String()
	scale := 0
	if i := strings.IndexByte(s, '.'); i >= 0 {
		scale = len(s) - i - 1
	}
	return decimalArg{text: s, scale: scale}
}

// value is one argument in the shape the driver binds as the column's type.
func value(a any) any {
	switch x := a.(type) {
	case nil, bool, int64, float64, string, [16]byte:
		return a
	case time.Time:
		return instant(x)
	case []byte:
		if x == nil {
			return nil
		}
		return string(x)
	case runtime.Decimal:
		return decimal(x)
	case *runtime.Decimal:
		if x == nil {
			return nil
		}
		return decimal(*x)
	case runtime.TimeOfDay:
		return TimeOfDayText(x)
	case *runtime.TimeOfDay:
		if x == nil {
			return nil
		}
		return TimeOfDayText(*x)
	case runtime.JSON:
		if x == nil {
			return nil
		}
		return string(x)
	case *runtime.JSON:
		if x == nil || *x == nil {
			return nil
		}
		return string(*x)
	case *[16]byte:
		if x == nil {
			return nil
		}
		return *x
	case *time.Time:
		if x == nil {
			return nil
		}
		return instant(*x)
	case *string:
		if x == nil {
			return nil
		}
		return *x
	case *bool:
		if x == nil {
			return nil
		}
		return *x
	case *int64:
		if x == nil {
			return nil
		}
		return *x
	case *int32:
		if x == nil {
			return nil
		}
		return int64(*x)
	case *int16:
		if x == nil {
			return nil
		}
		return int64(*x)
	case *float64:
		if x == nil {
			return nil
		}
		return *x
	case *float32:
		if x == nil {
			return nil
		}
		return float64(*x)
	case int32:
		return int64(x)
	case int16:
		return int64(x)
	case int:
		return int64(x)
	case float32:
		return float64(x)
	case []runtime.Decimal:
		s := make([]string, len(x))
		for i, d := range x {
			s[i] = d.String()
		}
		return s
	}
	return a
}

// ZeroInstant is what Go's zero time.Time is stored as.
//
// DateTime64 holds 1900 to 2299, and Go's zero instant is the year 1. A model
// whose timestamp the caller left unset writes its zero value on every other
// target, so rather than refuse every such insert the zero instant is stored
// as the first one ClickHouse holds, and read back as zero. No other instant
// before 1900 is accepted: the server refuses it, naming the value.
var ZeroInstant = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)

func instant(t time.Time) time.Time {
	if t.IsZero() {
		return ZeroInstant
	}
	return t
}

// TimeOfDayText is a time of day as compile/chddl stores one: fixed-width
// text that orders as it compares.
func TimeOfDayText(t runtime.TimeOfDay) string {
	h, m, s, us := t.Parts()
	b := make([]byte, 0, 15)
	b = append2(b, h)
	b = append(b, ':')
	b = append2(b, m)
	b = append(b, ':')
	b = append2(b, s)
	b = append(b, '.')
	for d := 100000; d > 0; d /= 10 {
		b = append(b, byte('0'+us/d%10))
	}
	return string(b)
}

func append2(b []byte, n int) []byte { return append(b, byte('0'+n/10%10), byte('0'+n%10)) }

// insertRows is a multi-row INSERT of rows rows.
func insertRows(table string, cols []string, rows int) string {
	var b strings.Builder
	b.WriteString("INSERT INTO ")
	b.WriteString(ident(table))
	b.WriteString(" (")
	for i, c := range cols {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(ident(c))
	}
	b.WriteString(") VALUES ")
	ord := 0
	for r := 0; r < rows; r++ {
		if r > 0 {
			b.WriteString(", ")
		}
		b.WriteByte('(')
		for i := range cols {
			if i > 0 {
				b.WriteString(", ")
			}
			ord++
			b.WriteByte('?')
			b.WriteString(strconv.Itoa(ord))
		}
		b.WriteByte(')')
	}
	return b.String()
}

// ident quotes an identifier as compile/clickhouse does.
func ident(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}
