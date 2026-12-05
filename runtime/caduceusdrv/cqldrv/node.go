// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

// node is one expression of a parsed statement: a WHERE, an assignment's
// value, an ORDER BY term or a default.
type node struct {
	op   opcode
	text string // an identifier's or a function's name, or a binary operator
	lit  any    // a literal's value, as values are held here
	arg  int    // a parameter's number, from 1
	col  int    // an identifier's column index, set when bound to a table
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
