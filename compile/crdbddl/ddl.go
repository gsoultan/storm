// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package crdbddl renders a schema as CockroachDB DDL.
//
// CockroachDB speaks PostgreSQL's wire protocol and most of its grammar, so
// this package is compile/pgddl with the differences written down rather than
// a second renderer: a table, a column, a foreign key and an enum are pgddl's
// own text. What differs is the index — CockroachDB has no access methods
// beyond its ordered and inverted indexes, says STORING where PostgreSQL says
// INCLUDE, and takes no storage parameters — and a list of things it does not
// have at all.
//
// The rule is the one every other back end follows. A construct whose absence
// changes ANSWERS is refused, naming the column or index and what to do
// instead. A construct whose absence changes only COST is widened and named in
// docs/DIALECTS.md:
//
//   - a hash or brin index becomes an ordinary one: it answers every query the
//     narrower kind could, at a different size;
//   - jsonb_path_ops and text_pattern_ops are dropped: the default inverted
//     index answers @> as jsonb_path_ops did, and an ordinary index on text
//     already answers a prefix LIKE, because CockroachDB compares bytes;
//   - WITH (fillfactor = …) and the other storage parameters are dropped:
//     there are no heap pages to leave room in.
//
// Measured against CockroachDB 25.2; scripts/check/cockroach.sh applies every
// statement this package emits.
package crdbddl

import (
	"fmt"
	"sort"
	"strings"

	"github.com/gsoultan/storm/v2/compile/pgddl"
	"github.com/gsoultan/storm/v2/schema"
)

// Create renders the whole schema, or refuses it with every reason at once.
//
// The order is pgddl's — enums, tables with their indexes, foreign keys last,
// then the SQL-bodied objects — and so is every statement that has no
// CockroachDB difference. No extension is installed: the trigram operator
// classes are built in.
func Create(s *schema.Schema) (string, error) {
	if err := Check(s); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range s.Enums {
		b.WriteString(pgddl.CreateEnum(e))
		b.WriteString("\n")
	}
	if len(s.Enums) > 0 {
		b.WriteString("\n")
	}
	for i, t := range s.Tables {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(CreateTable(t))
	}
	var fks strings.Builder
	for _, t := range s.Tables {
		for _, fk := range t.ForeignKeys {
			fks.WriteString(pgddl.AddForeignKey(t, fk))
			fks.WriteString("\n")
		}
	}
	if fks.Len() > 0 {
		b.WriteString("\n")
		b.WriteString(fks.String())
	}
	for _, f := range s.Functions {
		b.WriteString("\n")
		b.WriteString(pgddl.CreateFunction(f))
		b.WriteString("\n")
	}
	for _, v := range pgddl.ViewOrder(s.Views) {
		b.WriteString("\n")
		b.WriteString(pgddl.CreateView(v))
		b.WriteString("\n")
	}
	for _, t := range s.Triggers {
		b.WriteString("\n")
		b.WriteString(pgddl.CreateTrigger(t))
		b.WriteString("\n")
	}
	return b.String(), nil
}

// CreateTable renders one table and its indexes.
//
// The table itself is pgddl's text up to its first index: Check has already
// refused everything in a CREATE TABLE that CockroachDB would not take — an
// exclusion constraint, a partitioning clause, a type it lacks — so what is
// left is the same statement on both. A serial column is the one rewrite (see
// serialAsIdentity).
func CreateTable(t *schema.Table) string {
	bare := *t
	bare.Indexes = nil
	bare.Columns = make([]*schema.Column, len(t.Columns))
	for i, c := range t.Columns {
		bare.Columns[i] = serialAsIdentity(c)
	}
	var b strings.Builder
	b.WriteString(pgddl.CreateTable(&bare))
	head := b.String()
	// pgddl writes the comments after the indexes; keep them there.
	stmt, comments, _ := strings.Cut(head, ";\n")
	b.Reset()
	b.WriteString(stmt + ";\n")
	for _, ix := range t.Indexes {
		b.WriteString(CreateIndex(t, ix))
		b.WriteString("\n")
	}
	b.WriteString(comments)
	return b.String()
}

// serialAsIdentity spells a serial column as an identity column.
//
// CockroachDB accepts `serial`, and by default makes it something else: an
// INT8 filled by unique_rowid(), whatever width the model declared. A serial4
// key would come back as a different type with values that do not fit the Go
// field. An identity column is a real sequence at the declared width, which is
// what serial means on PostgreSQL.
func serialAsIdentity(c *schema.Column) *schema.Column {
	if !c.Serial {
		return c
	}
	cp := *c
	cp.Serial = false
	cp.Identity = true
	cp.Default = ""
	cp.NotNull = true
	return &cp
}

// CreateIndex renders a CREATE INDEX in CockroachDB's spelling.
//
// gin is an inverted index here, and is still spelled USING gin; every other
// method that survives Check is the ordered index, which needs no USING.
// Covering columns are STORING. An INVISIBLE index — MySQL's, and one
// CockroachDB has too — is NOT VISIBLE.
func CreateIndex(t *schema.Table, ix *schema.Index) string {
	var b strings.Builder
	b.WriteString("CREATE ")
	if ix.Unique {
		b.WriteString("UNIQUE ")
	}
	b.WriteString("INDEX " + pgddl.Ident(t.IndexName(ix)) + " ON " + pgddl.Ident(t.Name))
	// A trigram gist index is built as the inverted one, which answers the
	// same similarity and LIKE queries.
	trgmGist := ix.Method == "gist" && allTrigram(ix)
	if ix.Method == "gin" || trgmGist {
		b.WriteString(" USING gin")
	}
	keys := make([]string, len(ix.Columns))
	for i, c := range ix.Columns {
		if trgmGist {
			c.OpClass = "gin_trgm_ops"
		}
		keys[i] = indexKey(c)
	}
	b.WriteString(" (" + strings.Join(keys, ", ") + ")")
	if len(ix.Include) > 0 {
		names := make([]string, len(ix.Include))
		for i, n := range ix.Include {
			names[i] = pgddl.Ident(n)
		}
		b.WriteString(" STORING (" + strings.Join(names, ", ") + ")")
	}
	if ix.Invisible {
		b.WriteString(" NOT VISIBLE")
	}
	if ix.Where != "" {
		b.WriteString(" WHERE " + ix.Where)
	}
	b.WriteString(";")
	return b.String()
}

// indexKey is pgddl.IndexKey without what CockroachDB has no use for: an
// operator class it would not recognise (see widenedOpClass) and an operator
// class's schema qualification, which pgddl adds because PostgreSQL installs
// the trigram classes with an extension and CockroachDB builds them in.
func indexKey(c schema.IndexColumn) string {
	c.OpClass = bareClass(c.OpClass)
	if widenedOpClass(c.OpClass) {
		c.OpClass = ""
	}
	k := pgddl.Ident(c.Name)
	if c.Expr {
		k = "(" + c.Name + ")"
	}
	if c.OpClass != "" {
		k += " " + c.OpClass
	}
	if c.Desc {
		k += " DESC"
	}
	switch {
	case c.NullsFirst:
		k += " NULLS FIRST"
	case c.NullsLast:
		k += " NULLS LAST"
	}
	return k
}

// widenedOpClass reports whether an operator class is dropped rather than
// refused, because the index CockroachDB builds without it answers the same
// queries.
func widenedOpClass(class string) bool {
	switch class {
	case "jsonb_path_ops", "jsonb_ops", "array_ops",
		"text_pattern_ops", "varchar_pattern_ops", "bpchar_pattern_ops":
		return true
	}
	return false
}

// supportedOpClass is what CockroachDB recognises as the last key of an
// inverted index: the trigram classes. Anything else is refused.
func supportedOpClass(class string) bool {
	class = bareClass(class)
	switch class {
	case "gin_trgm_ops", "gist_trgm_ops":
		return true
	}
	return widenedOpClass(class)
}

// bareClass is an operator class without the schema that qualifies it.
func bareClass(class string) string {
	if i := strings.LastIndexByte(class, '.'); i >= 0 {
		return class[i+1:]
	}
	return class
}

// missingTypes are the PostgreSQL types CockroachDB does not have, with what
// to use instead.
var missingTypes = map[string]string{
	schema.TypeCIDR:      "store the network as inet, which CockroachDB has, or as text",
	schema.TypeMacaddr:   "store it as text or bytea",
	schema.TypeTstzRange: "store the bounds as two timestamptz columns",
	schema.TypeHstore:    "use jsonb",
	// json is accepted and stored as jsonb, which normalises the document:
	// key order, duplicate keys and whitespace are not kept. A model that
	// chose json over jsonb chose to keep them, so that changes answers.
	schema.TypeJSON: "use jsonb — CockroachDB stores json as jsonb, which does not keep key order, duplicate keys or whitespace",
}

// Check refuses what the model says that CockroachDB cannot, every reason at
// once, sorted so the message is deterministic.
//
// pgddl.Check comes first: anything PostgreSQL refuses — a MySQL prefix or
// FULLTEXT index, two relations with one name — CockroachDB refuses too.
func Check(s *schema.Schema) error {
	var problems []string
	if err := pgddl.Check(s); err != nil {
		_, rest, _ := strings.Cut(err.Error(), "\n")
		for _, line := range strings.Split(rest, "\n") {
			if line != "" {
				problems = append(problems, line)
			}
		}
	}
	for _, t := range s.Tables {
		for _, c := range t.Columns {
			if why, ok := missingTypes[c.Type.Name]; ok && !c.Type.Enum {
				problems = append(problems, fmt.Sprintf("  %s%s.%s is %s, which CockroachDB does not have — %s",
					at(c.Pos), t.Name, c.Name, c.Type.SQL(), why))
			}
		}
		for _, ex := range t.Excludes {
			problems = append(problems, fmt.Sprintf(
				"  %s%s: exclusion constraint %s — CockroachDB has no EXCLUDE constraint; "+
					"enforce the overlap rule in a transaction that reads before it writes",
				at(t.Pos), t.Name, ex.Name))
		}
		if t.Partition != nil {
			problems = append(problems, fmt.Sprintf(
				"  %s%s: PARTITION BY %s — CockroachDB splits a table into ranges itself and has no "+
					"declarative partitioning of PostgreSQL's kind; drop the partitioning from the model",
				at(t.Pos), t.Name, t.Partition.Strategy))
		}
		for _, fk := range t.ForeignKeys {
			if fk.Deferrable {
				problems = append(problems, fmt.Sprintf(
					"  %s%s: foreign key %s is DEFERRABLE — CockroachDB checks every foreign key at the "+
						"end of its statement and cannot defer one to commit",
					at(t.Pos), t.Name, fk.Name))
			}
		}
		for _, ix := range t.Indexes {
			problems = append(problems, indexProblems(t, ix)...)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return fmt.Errorf("this model does not port to CockroachDB:\n%s", strings.Join(problems, "\n"))
}

// indexProblems is what CockroachDB cannot build of one index.
func indexProblems(t *schema.Table, ix *schema.Index) []string {
	var out []string
	name := t.IndexName(ix)
	where := at(indexPos(t, ix)) + t.Name + ": index " + name
	switch ix.Method {
	case "", "btree", "hash", "brin", "gin":
		// btree and gin are CockroachDB's two kinds; hash and brin widen to
		// the ordered index, which answers everything they did.
	case "gist":
		// A trigram gist index is the one gist CockroachDB builds — as an
		// inverted index, which answers the same similarity queries.
		if !allTrigram(ix) {
			out = append(out, "  "+where+" is a gist index, which CockroachDB has only for trigrams and "+
				"geometry — use an ordinary index, or a gin index on jsonb or an array")
		}
	default:
		out = append(out, fmt.Sprintf("  %s uses %s, which CockroachDB does not have — use an ordinary index",
			where, ix.Method))
	}
	if ix.NullsNotDistinct {
		out = append(out, "  "+where+" is NULLS NOT DISTINCT, which CockroachDB does not have: "+
			"its unique index admits any number of NULL keys — make the column NOT NULL, "+
			"or drop NullsNotDistinct and accept many NULLs")
	}
	for _, c := range ix.Columns {
		if c.Collate != "" {
			out = append(out, fmt.Sprintf("  %s orders %s by collation %s, which a CockroachDB index key cannot — "+
				"declare the column's own type with that collation, or drop it from the index",
				where, c.Name, c.Collate))
		}
		if c.OpClass != "" && !supportedOpClass(c.OpClass) {
			out = append(out, fmt.Sprintf("  %s uses operator class %s, which CockroachDB does not have",
				where, c.OpClass))
		}
	}
	return out
}

// allTrigram reports whether every key of an index is a trigram key.
func allTrigram(ix *schema.Index) bool {
	for _, c := range ix.Columns {
		if !strings.HasSuffix(bareClass(c.OpClass), "_trgm_ops") {
			return false
		}
	}
	return len(ix.Columns) > 0
}

// at is a declaration's position as a message prefix, or nothing.
func at(pos string) string {
	if pos == "" {
		return ""
	}
	return pos + ": "
}

// indexPos is the best position for a problem about an index: the first
// column it names, or the table.
func indexPos(t *schema.Table, ix *schema.Index) string {
	if len(ix.Columns) > 0 {
		if c := t.Column(ix.Columns[0].Name); c != nil && c.Pos != "" {
			return c.Pos
		}
	}
	return t.Pos
}
