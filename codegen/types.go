// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package codegen

import (
	"fmt"

	"github.com/gsoultan/storm/v2/schema"
)

// kind is the shape of a column's Go representation, which decides both the
// decoder and which operators make sense on it.
type kind int

const (
	kindUnsupported kind = iota
	// kindTSVector is a full-text search column: FILTERABLE but not readable.
	// A tsvector is index support, not data — nobody wants one in a Go struct,
	// and decoding one on every read would be pure cost. It gets a column
	// handle with the match operators and is excluded from Row and from writes.
	kindTSVector
	// kindTstzRange is a tstzrange: readable, writable, and the only kind with
	// the range operators.
	kindTstzRange
	kindBool
	kindInt2
	kindInt4
	kindInt8
	kindFloat4
	kindFloat8
	kindText
	kindBytes
	kindUUID
	kindTimestamptz
	kindNumeric
	kindJSONB
	kindTextArray
	kindUUIDArray
	kindDate
	kindInterval
	kindTimeOfDay
	kindInet
	kindInt8Array
	kindInt4Array
	kindDecimalArray
)

func goKind(c *schema.Column) kind {
	if c.Type.Array {
		// Only the element types whose decoder is allocation-shaped like the
		// scalar one. A jsonb[] is a different question and stays unsupported
		// rather than half-supported.
		switch c.Type.Name {
		case schema.TypeText, schema.TypeVarchar:
			return kindTextArray
		case schema.TypeUUID:
			return kindUUIDArray
		case schema.TypeInt8:
			return kindInt8Array
		case schema.TypeInt4:
			return kindInt4Array
		case schema.TypeNumeric:
			return kindDecimalArray
		}
		return kindUnsupported
	}
	switch c.Type.Name {
	case schema.TypeTSVector:
		return kindTSVector
	case schema.TypeTstzRange:
		return kindTstzRange
	case schema.TypeBool:
		return kindBool
	case schema.TypeInt2:
		return kindInt2
	case schema.TypeInt4:
		return kindInt4
	case schema.TypeInt8:
		return kindInt8
	case schema.TypeFloat4:
		return kindFloat4
	case schema.TypeFloat8:
		return kindFloat8
	case schema.TypeText, schema.TypeVarchar:
		return kindText
	case schema.TypeBytea:
		return kindBytes
	case schema.TypeUUID:
		return kindUUID
	case schema.TypeTimestamptz, schema.TypeTimestamp:
		// A timestamp without a time zone is the same Go value, the same
		// decoder and the same operators. On PostgreSQL both are eight bytes of
		// microseconds since 2000-01-01, and the driver encodes a parameter by
		// the type the server PREPAREd it as: the instant for a timestamptz,
		// the wall clock in the time's own zone for a timestamp. Every other
		// target already decodes the two through one function (see rawscan's
		// datetime case). What differs is what the column MEANS, which is the
		// model's business. Until this case existed a timestamp column was
		// unsupported, and a NOT NULL one with no default refused the whole
		// package, because no INSERT could fill it.
		return kindTimestamptz
	case schema.TypeNumeric:
		return kindNumeric
	case schema.TypeJSONB:
		return kindJSONB
	case schema.TypeDate:
		return kindDate
	case schema.TypeInterval:
		return kindInterval
	case schema.TypeTime:
		return kindTimeOfDay
	case schema.TypeInet, schema.TypeCIDR:
		return kindInet
	}
	if c.Type.Enum {
		return kindText // an enum arrives on the wire as its label
	}
	return kindUnsupported
}

// baseGoType is the non-nullable Go type: what a predicate takes.
func baseGoType(c *schema.Column) string {
	switch goKind(c) {
	case kindTSVector:
		// The Go type of a tsvector PREDICATE's argument, which is the search
		// term — a string. The column itself has no Go type because it never
		// travels in a Row.
		return "string"
	case kindTstzRange:
		return "runtime.TstzRange"
	case kindTextArray:
		return "[]string"
	case kindUUIDArray:
		return "[][16]byte"
	case kindDate:
		return "time.Time"
	case kindInterval:
		return "runtime.Interval"
	case kindTimeOfDay:
		return "runtime.TimeOfDay"
	case kindInet:
		return "netip.Prefix"
	case kindInt8Array:
		return "[]int64"
	case kindInt4Array:
		return "[]int32"
	case kindDecimalArray:
		return "[]runtime.Decimal"
	case kindNumeric:
		return "runtime.Decimal"
	case kindJSONB:
		// Raw bytes, not a decoded value. The generator cannot know the shape
		// of a jsonb column — that is the point of the column — so it hands
		// back what the database sent and the caller unmarshals into a type it
		// declared. Decoding into map[string]any here would allocate a map per
		// row for callers who wanted a struct.
		return "runtime.JSON"
	}
	switch goKind(c) {
	case kindBool:
		return "bool"
	case kindInt2:
		return "int16"
	case kindInt4:
		return "int32"
	case kindInt8:
		return "int64"
	case kindFloat4:
		return "float32"
	case kindFloat8:
		return "float64"
	case kindText:
		return "string"
	case kindBytes:
		return "[]byte"
	case kindUUID:
		return "[16]byte"
	case kindTimestamptz:
		return "time.Time"
	}
	return "any"
}

// goType is what the Row field holds: Null[T] when the column is nullable,
// because a pointer would cost an allocation per non-nil field per row.
func goType(c *schema.Column) string {
	base := baseGoType(c)
	if !isNullable(c) {
		return base
	}
	return "runtime.Null[" + base + "]"
}

// MaxNumericPrecision is how many significant digits a runtime.Decimal holds:
// its unscaled value is an int64.
//
// A column declared past this is a GENERATION error rather than a runtime one.
// The database would accept the value and the scan would refuse it, which is a
// production incident triggered by data rather than by deployment — the worst
// kind to debug. Declaring numeric(19,4) is a decision, so it gets an answer at
// the moment it is made.
const MaxNumericPrecision = 18

// checkNumeric rejects a numeric column a Decimal cannot carry.
func checkNumeric(table string, c *schema.Column) error {
	if goKind(c) != kindNumeric || c.Type.Precision == 0 {
		return nil
	}
	if c.Type.Precision > MaxNumericPrecision {
		return fmt.Errorf(
			"codegen: table %s column %s is numeric(%d,%d), but storm.Decimal holds %d "+
				"significant digits — narrow the precision, or declare the column as text "+
				"if it genuinely needs more",
			table, c.Name, c.Type.Precision, c.Type.Scale, MaxNumericPrecision)
	}
	return nil
}

// isNullable mirrors goType's test: a column whose Row field is Null[T].
//
// A slice is not wrapped: nil already means SQL NULL and an empty non-nil slice
// means '{}'. Wrapping would give two ways to say absent and a caller checking
// the wrong one.
func isNullable(c *schema.Column) bool {
	switch goKind(c) {
	case kindBytes, kindTextArray, kindUUIDArray, kindInt8Array, kindInt4Array, kindDecimalArray:
		return false
	}
	return !c.NotNull
}

// decodeExpr renders one column's decode line.
// decodeExpr emits the scan for one column, using the PostgreSQL family.
func decodeExpr(c *schema.Column, i int) string {
	return decodeExprIn(c, i, decodersFor(DialectPostgres, ""))
}

// decodeExprIn emits the scan for one column against a decoder family.
//
// Which family is a GENERATE-time choice, so the emitted call names its package
// outright and no dialect test survives into the running program. The two
// families share no bytes — MySQL is little-endian and packs its temporal types
// component-wise — so this routes every name through d.q rather than spelling
// one package (ADR-0007).
func decodeExprIn(c *schema.Column, i int, d decoders) string {
	f := exportName(c.Name)
	k := goKind(c)
	guard := shapeGuard(c, i, d, k)

	if k == kindBytes {
		return fmt.Sprintf("r.%s = "+d.q("Bytes")+"(rv[%d])", f, i)
	}
	if k == kindDate {
		// FALLIBLE on a family whose date carries a length it can disagree
		// with. PostgreSQL's is a fixed width and cannot fail, so it takes the
		// single-value form and its output is unchanged.
		if d.fallible[kindDate] {
			if c.NotNull {
				return fmt.Sprintf("r.%s, decErr = "+d.q("Date")+"(rv[%d])", f, i)
			}
			return fmt.Sprintf("r.%s, decErr = "+d.q("NullDate")+"(rv[%d])", f, i)
		}
		if c.NotNull {
			return guard + fmt.Sprintf("r.%s = "+d.q("Date")+"(rv[%d])", f, i)
		}
		return guard + fmt.Sprintf("r.%s = "+d.q("Nullable")+"(rv[%d], "+d.q("Date")+")", f, i)
	}
	if k == kindInt8Array {
		return fmt.Sprintf("r.%s, decErr = "+d.q("Int8Array")+"(rv[%d])", f, i)
	}
	if k == kindInt4Array {
		return fmt.Sprintf("r.%s, decErr = "+d.q("Int4Array")+"(rv[%d])", f, i)
	}
	if k == kindDecimalArray {
		return fmt.Sprintf("r.%s, decErr = "+d.q("DecimalArray")+"(rv[%d])", f, i)
	}
	if k == kindInterval {
		if c.NotNull {
			return fmt.Sprintf("r.%s, decErr = "+d.q("IntervalErr")+"(rv[%d])", f, i)
		}
		return fmt.Sprintf("r.%s, decErr = "+d.q("NullInterval")+"(rv[%d])", f, i)
	}
	if k == kindTimeOfDay {
		if c.NotNull {
			return fmt.Sprintf("r.%s, decErr = "+d.q("TimeOfDayErr")+"(rv[%d])", f, i)
		}
		return fmt.Sprintf("r.%s, decErr = "+d.q("NullTimeOfDay")+"(rv[%d])", f, i)
	}
	if k == kindTstzRange {
		if c.NotNull {
			return fmt.Sprintf("r.%s, decErr = "+d.q("TstzRangeErr")+"(rv[%d])", f, i)
		}
		return fmt.Sprintf("r.%s, decErr = "+d.q("NullTstzRange")+"(rv[%d])", f, i)
	}
	if k == kindInet {
		if c.NotNull {
			return fmt.Sprintf("r.%s, decErr = "+d.q("InetErr")+"(rv[%d])", f, i)
		}
		return fmt.Sprintf("r.%s, decErr = "+d.q("NullInet")+"(rv[%d])", f, i)
	}
	if k == kindTextArray {
		return fmt.Sprintf("r.%s, decErr = "+d.q("TextArray")+"(rv[%d], sl)", f, i)
	}
	if k == kindUUIDArray {
		return fmt.Sprintf("r.%s, decErr = "+d.q("UUIDArray")+"(rv[%d])", f, i)
	}
	if k == kindJSONB {
		if c.NotNull {
			return fmt.Sprintf("r.%s = "+d.q("JSON")+"("+d.q("JSONB")+"(rv[%d], sl))", f, i)
		}
		return fmt.Sprintf("r.%s = "+d.q("NullJSON")+"(rv[%d], sl)", f, i)
	}
	if k == kindNumeric {
		// The error is recorded on the row rather than returned, because a
		// scanner runs per column inside a loop that has no error path. Every
		// terminal checks it before handing the rows back, so a value a
		// Decimal cannot carry never escapes as a plausible zero.
		if c.NotNull {
			return fmt.Sprintf("r.%s, decErr = "+d.q("NumericErr")+"(rv[%d])", f, i)
		}
		return fmt.Sprintf("r.%s, decErr = "+d.q("NullNumeric")+"(rv[%d])", f, i)
	}
	if k == kindText {
		if c.NotNull {
			// The one assignment that is not a decoder CALL, so a family whose
			// strings are not UTF-8 cannot be served by a rename. SQL Server's
			// nvarchar is UTF-16, and without the hook the slab copies the
			// interleaved-null bytes verbatim — which compiles, runs, and
			// produces mojibake for every row in the database.
			if d.text != nil {
				return guard + d.text(f, i)
			}
			return fmt.Sprintf("r.%s = sl.Str(rv[%d])", f, i)
		}
		return fmt.Sprintf("r.%s = "+d.q("NullText")+"(rv[%d], sl)", f, i)
	}

	dec := map[kind]string{
		kindBool:        d.q("Bool"),
		kindInt2:        d.q("Int2"),
		kindInt4:        d.q("Int4"),
		kindInt8:        d.q("Int8"),
		kindFloat4:      d.q("Float4"),
		kindFloat8:      d.q("Float8"),
		kindUUID:        d.q("UUID"),
		kindTimestamptz: d.q("Timestamptz"),
	}[k]

	if c.NotNull {
		if k == kindUUID {
			if d.uuid != nil {
				return guard + d.uuid(f, i)
			}
			return guard + fmt.Sprintf("copy(r.%s[:], rv[%d])", f, i)
		}
		// A family whose decoder for this kind returns an error has to be
		// called as one. MySQL's temporal types read a leading length and can
		// be handed one that does not match; PostgreSQL's read a fixed width
		// and cannot, so the same kind is fallible in one family and not the
		// other, and the emitter has to ask rather than assume.
		if d.fallible[k] {
			return fmt.Sprintf("r.%s, decErr = %s(rv[%d])", f, dec, i)
		}
		return guard + fmt.Sprintf("r.%s = %s(rv[%d])", f, dec, i)
	}
	// Nullable takes a decoder that cannot fail. A fallible one needs the
	// family's own Null wrapper, which pairs the NULL test with the error.
	if d.fallible[k] {
		return fmt.Sprintf("r.%s, decErr = %s(rv[%d])", f, d.q(nullName(k)), i)
	}
	return guard + fmt.Sprintf("r.%s = "+d.q("Nullable")+"(rv[%d], %s)", f, i, dec)
}

// shapeGuard is the check a scanner makes before decoding a fixed-width column,
// or "" for a kind this family reads no fixed width for.
//
// The PostgreSQL decoders read exactly their width and nothing else: a NULL
// where the model says NOT NULL, or an int4 where the model says int8, indexed
// past the slice and PANICKED inside the request that ran the query. The check
// is the bounds check the decoder was already paying for, moved one line up
// and given an error path — the compiler proves the later one away — so a row
// of the right shape costs the same as before and a drifted one is
// runtime.ErrShape naming the column.
//
// Only the WIDTH is checked. Two types of the same width — int8 and float8,
// say — still decode each other's bytes into a plausible number; that drift
// is `storm verify`'s to find, and this check does not claim otherwise.
func shapeGuard(c *schema.Column, i int, d decoders, k kind) string {
	if d.rowType == "[]any" {
		return valueGuard(c, i, k)
	}
	if w, ok := d.minWidth[k]; ok {
		if c.NotNull {
			return fmt.Sprintf("if len(rv[%d]) < %d {\n\t\treturn runtime.ShapeErr(%q, %q, %d, rv[%d])\n\t}\n\t",
				i, w, c.Name, c.Type.SQL(), w, i)
		}
		return fmt.Sprintf("if b := rv[%d]; b != nil && len(b) < %d {\n\t\treturn runtime.ShapeErr(%q, %q, %d, b)\n\t}\n\t",
			i, w, c.Name, c.Type.SQL(), w)
	}
	w, ok := d.width[k]
	if !ok {
		return ""
	}
	if c.NotNull {
		return fmt.Sprintf("if len(rv[%d]) != %d {\n\t\treturn runtime.ShapeErr(%q, %q, %d, rv[%d])\n\t}\n\t",
			i, w, c.Name, c.Type.SQL(), w, i)
	}
	return fmt.Sprintf("if b := rv[%d]; b != nil && len(b) != %d {\n\t\treturn runtime.ShapeErr(%q, %q, %d, b)\n\t}\n\t",
		i, w, c.Name, c.Type.SQL(), w)
}

// valueGuard is shapeGuard for the value family (SQLite, Oracle), whose
// decoders for these kinds cannot fail and so read a NULL, a wrong type or an
// unparseable string as a plausible zero. The check is valdec's, before the
// decode; kinds whose decoder is already fallible need none.
func valueGuard(c *schema.Column, i int, k kind) string {
	var call string
	switch k {
	case kindInt8:
		call = "WantInt(rv[%d], 64, "
	case kindInt4:
		call = "WantInt(rv[%d], 32, "
	case kindInt2:
		call = "WantInt(rv[%d], 16, "
	case kindFloat4, kindFloat8:
		call = "WantFloat(rv[%d], "
	case kindBool:
		call = "WantBool(rv[%d], "
	case kindUUID:
		call = "WantUUID(rv[%d], "
	case kindText:
		call = "WantText(rv[%d], "
	default:
		return ""
	}
	return fmt.Sprintf("if err := valdec."+call+"%t, %q, %q); err != nil {\n\t\treturn err\n\t}\n\t",
		i, c.NotNull, c.Name, c.Type.SQL())
}

// nullName is the family's nullable wrapper for a kind whose decoder is
// fallible: NullNumeric for numeric, NullTimestamptz for a timestamp, and so
// on. The name is the kind's decoder with Null in front, which is the
// convention both families already follow.
func nullName(k kind) string {
	switch k {
	case kindNumeric:
		return "NullNumeric"
	case kindTimestamptz:
		return "NullTimestamptz"
	case kindDate:
		return "NullDate"
	case kindTimeOfDay:
		return "NullTimeOfDay"
	}
	return "Nullable"
}

// colOpApplies is opApplies for a resolved column, which also knows what the
// column's indexes allow: Matches on a text column is legal only where a
// FULLTEXT index can answer it.
func colOpApplies(op string, c colInfo) bool {
	if op == "Matches" && c.fullText {
		return true
	}
	return opApplies(op, c.kind, c.col)
}

// opApplies decides whether an operator is legal on a column, so the generated
// API only ever offers predicates that make sense. Ordering on a uuid or a
// LIKE on an integer are compile errors rather than runtime surprises.
func opApplies(op string, k kind, c *schema.Column) bool {
	switch op {
	case "In", "NotIn":
		// `= ANY($1)` binds a whole list to ONE placeholder, so list length
		// never changes the statement — the property relation loading needs.
		// NotIn is `<> ALL($1)` for the same reason.
		switch k {
		case kindUUID, kindText, kindInt2, kindInt4, kindInt8:
			return true
		}
		return false
	case "IsNull", "IsNotNull":
		return !c.NotNull
	case "NullOrEmpty":
		return k == kindText && !c.NotNull
	case "Matches", "WebSearch":
		return k == kindTSVector
	case "Overlaps", "ContainsRange", "ContainedBy":
		return k == kindTstzRange
	case "JSONContains", "JSONContainedBy", "HasAnyKey", "HasAllKeys",
		"JSONTextLikeAny", "JSONIsEmpty":
		// What makes a jsonb column queryable. It used to offer only
		// IS [NOT] NULL — storable, not filterable — so any question about the
		// document went through raw SQL.
		//
		// Still not equality: `doc = '{"a":1}'` compares whole documents, and
		// jsonb normalises key order and drops duplicates, so two documents a
		// caller thinks differ can be equal and two they think match can
		// differ by whitespace they never wrote. @> is the question people
		// have, and it is what a GIN index answers.
		return k == kindJSONB
	case "ArrayContains", "ArrayContainedBy", "ArrayOverlaps":
		// The three operators that make an array column queryable. Until they
		// existed, an array round-tripped and could only be tested for NULL:
		// storable, not filterable, which is the shape of gap that sends a
		// caller to raw SQL for something the model already describes.
		//
		// Deliberately NOT equality. `tags = '{a,b}'` is order- and
		// duplicate-sensitive, which almost nobody means; @> and && are the
		// questions people actually have, and they are the ones GIN indexes.
		switch k {
		case kindTextArray, kindUUIDArray, kindInt8Array, kindInt4Array, kindDecimalArray:
			return true
		}
		return false
	case "Like", "ILike", "TextHasPrefix", "TextHasSuffix", "TextContains":
		return k == kindText
	case "EqLower":
		// Text only. lower() on anything else is either a no-op the planner
		// has to see through or a cast nobody asked for.
		return k == kindText
	case "Gt", "Gte", "Lt", "Lte":
		// A range has no useful < or >: PostgreSQL defines one for sorting, and
		// almost every caller who reaches for it means Overlaps.
		switch k {
		case kindInt2, kindInt4, kindInt8, kindFloat4, kindFloat8, kindText,
			kindTimestamptz, kindNumeric, kindDate, kindTimeOfDay:
			// A time of day has an unambiguous total order — 09:00 really is
			// before 17:00 — which is exactly what a schedule query asks for,
			// and is why it gets the comparisons an interval cannot have.
			return true
		}
		return false
	case "Eq", "NotEq":
		// jsonb equality is whole-document equality, which is almost never
		// what a caller means and is a trap dressed as a feature. Filtering
		// jsonb needs ->> and @>, which the operator set does not have yet;
		// until it does, the only predicates offered are IS [NOT] NULL, so a
		// caller reaches for raw SQL knowingly rather than getting a
		// surprising answer.
		// An array offers no value predicates either: containment and overlap
		// need @> and &&, which the operator set does not have, and equality
		// on an array is order-sensitive in a way almost nobody means.
		// Comparing a tsvector for equality asks whether two documents have
		// identical lexeme vectors, which nobody means; the match operators
		// are the whole reason the column exists.
		// bytea is NOT in this list, and used to be. The reasons above are
		// about comparisons that surprise — a whole-document jsonb match, an
		// order-sensitive array match — and none of them is true of bytea,
		// where equality is byte for byte and is exactly what a hash lookup
		// means. Excluding it made every digest-keyed table unreachable from
		// a builder: refresh tokens, one-time tokens and session cookies are
		// all looked up by hash and by nothing else.
		switch k {
		case kindTSVector, kindJSONB, kindTextArray, kindUUIDArray, kindInt8Array, kindInt4Array,
			kindDecimalArray:
			return false
		case kindInterval:
			// Interval equality compares normalised values ('24:00' = '1 day'),
			// which surprises in both directions. Until an operator can say
			// which comparison it means, offering none beats offering a trap.
			return false
		}
		return true
	}
	return false
}

// readable reports whether a column travels in a Row.
//
// A tsvector does not: it is index support, and decoding one on every read
// would be pure cost for a value nobody wants in a Go struct. It is still
// FILTERABLE — that is the whole point of having it — which is why this is a
// separate question from goKind.
func readable(c *schema.Column) bool {
	k := goKind(c)
	return k != kindUnsupported && k != kindTSVector
}
