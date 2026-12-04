// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package chdrv

import "strings"

// insert is an INSERT … VALUES taken apart.
type insert struct {
	table string // unquoted
	cols  []string
	rows  [][]string // each row's value expressions, as written
}

// splitInsert recognises the INSERT … VALUES compile/clickhouse and CopyFrom
// write. One with bare `?` binds by position, which the checks below cannot
// repeat, so it is not taken.
func splitInsert(q string) (insert, bool) {
	const pre = "INSERT INTO "
	if !strings.HasPrefix(q, pre) || bare(q) > 0 {
		return insert{}, false
	}
	open := topLevel(q, " (", len(pre))
	if open < 0 {
		return insert{}, false
	}
	table, ok := unquote(q[len(pre):open])
	vals := topLevel(q, " VALUES ", open)
	if !ok || vals < 0 || q[vals-1] != ')' {
		return insert{}, false
	}
	ins := insert{table: table}
	for _, c := range splitTop(q[open+2 : vals-1]) {
		name, ok := unquote(c)
		if !ok {
			return insert{}, false
		}
		ins.cols = append(ins.cols, name)
	}
	for _, tuple := range splitTop(q[vals+len(" VALUES "):]) {
		if len(tuple) < 2 || tuple[0] != '(' || tuple[len(tuple)-1] != ')' {
			return insert{}, false
		}
		row := splitTop(tuple[1 : len(tuple)-1])
		if len(row) != len(ins.cols) {
			return insert{}, false
		}
		ins.rows = append(ins.rows, row)
	}
	return ins, len(ins.rows) > 0
}

// splitTop splits s at its top-level commas, trimming each part.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'', '"', '`':
			i = closeQuote(s, i) - 1
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// unquote reads a double-quoted identifier, or a bare one.
func unquote(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	if s[0] != '"' {
		return s, !strings.ContainsAny(s, " ()'`")
	}
	if len(s) < 2 || closeQuote(s, 0) != len(s) {
		return "", false
	}
	return strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(s[1 : len(s)-1]), true
}
