// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqlddl

import (
	"errors"
	"strings"

	"github.com/gsoultan/storm/v2/schema"
)

// Functions are the functions runtime/caduceusdrv/cqldrv evaluates in a CHECK
// or a generated column, by their lower-case names.
var Functions = map[string]bool{
	"lower": true, "upper": true, "trim": true, "length": true, "char_length": true,
	"abs": true, "coalesce": true,
}

// keywords are the words an expression may hold besides columns and
// Functions.
var keywords = map[string]bool{
	"and": true, "or": true, "not": true, "is": true, "null": true, "in": true, "like": true,
	"ilike": true, "between": true, "true": true, "false": true, "case": true, "when": true,
	"then": true, "else": true, "end": true,
}

// Expr reports why cqldrv cannot evaluate src, a CHECK or a generated
// column's expression over t's columns, or nil. It accepts comparisons,
// IN, LIKE and ILIKE, BETWEEN, IS NULL, AND, OR, NOT, CASE, arithmetic, ||,
// literals, t's columns (bare or double-quoted) and Functions; a cast, an
// operator PostgreSQL alone has, a subquery or any other function is
// refused by name.
func Expr(t *schema.Table, src string) error {
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\'' || c == '"':
			j := i + 1
			for ; j < len(src); j++ {
				if src[j] == c {
					if j+1 < len(src) && src[j+1] == c {
						j++
						continue
					}
					break
				}
			}
			if j >= len(src) {
				return errors.New("an unterminated quote")
			}
			if c == '"' && t.Column(src[i+1:j]) == nil {
				return errors.New("no column " + src[i+1:j])
			}
			i = j + 1
		case c == ':' && i+1 < len(src) && src[i+1] == ':':
			return errors.New("a cast (::), which cqldrv does not evaluate")
		case strings.IndexByte("~@#[]$;", c) >= 0:
			return errors.New("the operator " + string(c) + ", which cqldrv does not evaluate")
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(src) && (src[j] == '_' || src[j] >= 'a' && src[j] <= 'z' || src[j] >= 'A' && src[j] <= 'Z' ||
				src[j] >= '0' && src[j] <= '9') {
				j++
			}
			w := strings.ToLower(src[i:j])
			k := j
			for k < len(src) && src[k] == ' ' {
				k++
			}
			switch {
			case k < len(src) && src[k] == '(':
				if !Functions[w] {
					return errors.New("the function " + w + ", which cqldrv does not evaluate")
				}
			case keywords[w]:
			case t.Column(w) == nil:
				return errors.New("no column " + w + " (or the keyword " + w + ", which cqldrv does not evaluate)")
			}
			i = j
		default:
			i++
		}
	}
	return nil
}
