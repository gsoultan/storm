// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package cqldrv

import "strings"

// stmt is one CQL statement of a write-back.
type stmt struct {
	cql  string
	args []any
}

// tablesIn lists the catalogue tables a statement names, quoted or bare —
// storm quotes every identifier it writes, and a hand-written statement may
// not. A column or a word that shares a table's name loads that table too,
// which costs a read and changes no answer.
func tablesIn(q string, known map[string]*table) []string {
	seen := map[string]bool{}
	var out []string
	add := func(name string) {
		if _, ok := known[name]; !ok {
			// SQLite matches an identifier without regard to ASCII case.
			for k := range known {
				if strings.EqualFold(k, name) {
					name, ok = k, true
					break
				}
			}
			if !ok {
				return
			}
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for i := 0; i < len(q); i++ {
		switch c := q[i]; {
		case c == '\'':
			i = skipQuoted(q, i)
		case c == '"' || c == '`':
			j := skipQuoted(q, i)
			if j >= len(q) {
				return out
			}
			add(strings.ReplaceAll(q[i+1:j], string([]byte{c, c}), string(c)))
			i = j
		case c == '[':
			j := strings.IndexByte(q[i:], ']')
			if j < 0 {
				return out
			}
			add(q[i+1 : i+j])
			i += j
		case isWord(c) && (i == 0 || !isWord(q[i-1])):
			j := i
			for j < len(q) && isWord(q[j]) {
				j++
			}
			add(q[i:j])
			i = j - 1
		}
	}
	return out
}

// skipQuoted is the index of the quote closing the run that opens at i, a
// doubled quote being one character of it.
func skipQuoted(q string, i int) int {
	c := q[i]
	for j := i + 1; j < len(q); j++ {
		if q[j] == c {
			if j+1 < len(q) && q[j+1] == c {
				j++
				continue
			}
			return j
		}
	}
	return len(q)
}

// writes reports whether a statement changes rows: whether INSERT, UPDATE,
// DELETE or REPLACE appears in it as a word, outside quotes. A read in
// SQLite has no other place to say one.
func writes(q string) bool {
	for i := 0; i < len(q); i++ {
		switch c := q[i]; {
		case c == '\'' || c == '"':
			i = skipQuoted(q, i)
		case isWord(c) && (i == 0 || !isWord(q[i-1])):
			j := i
			for j < len(q) && isWord(q[j]) {
				j++
			}
			switch strings.ToUpper(q[i:j]) {
			case "INSERT", "UPDATE", "DELETE", "REPLACE":
				return true
			}
			i = j - 1
		}
	}
	return false
}

func isWord(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
