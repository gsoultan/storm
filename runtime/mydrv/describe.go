// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mydrv

import (
	"context"
	"encoding/binary"
)

// Describing a statement without running it.
//
// COM_STMT_PREPARE answers two questions in one round trip: how many
// parameters the statement takes, and what each result column is. That is the
// same pair PostgreSQL's prepared-statement descriptor answers, and it is what
// `storm generate` needs to validate a storm.SQL declaration against a real
// server. Nothing is executed: the statement is prepared, read, and closed.

// Column is one result column as the server describes it at prepare time.
type Column struct {
	// Name is the column's label: its alias when it has one.
	Name string
	// Type is the MySQL protocol type code (MYSQL_TYPE_*).
	Type byte
	// Flags is the column-definition flag word. Unsigned, NotNull and
	// Binary have helpers below.
	Flags uint16
	// Charset is the collation id the server reports. 63 is `binary`: a
	// string type in that collation holds bytes, not text.
	Charset uint16
	// Length is the column's maximum display length in bytes.
	Length uint32
	// Decimals is the scale of a DECIMAL and the fractional-second precision
	// of a temporal type.
	Decimals byte
}

// Column-definition flags, from the protocol.
const (
	FlagNotNull  = 0x0001
	FlagUnsigned = 0x0020
	FlagBinary   = 0x0080
	FlagEnum     = 0x0100
	FlagSet      = 0x0800
)

// CharsetBinary is the collation id of `binary`.
const CharsetBinary = 63

// Unsigned reports whether an integer column is UNSIGNED.
func (c Column) Unsigned() bool { return c.Flags&FlagUnsigned != 0 }

// NotNull reports whether the server knows the column cannot be NULL. A
// server answers conservatively for expressions, so false is not proof that
// NULL can occur.
func (c Column) NotNull() bool { return c.Flags&FlagNotNull != 0 }

// Describe prepares sql, reports its parameter count and result columns, and
// closes the statement again. It runs nothing.
func (x *Conn) Describe(ctx context.Context, sql string) (Description, error) {
	if x.busy {
		return Description{}, ErrRowsOpen
	}
	x.watch(ctx)
	d, err := x.c.describe(sql)
	if uerr := x.unwatch(ctx); uerr != nil {
		return Description{}, uerr
	}
	if err != nil {
		return Description{}, classify(x.settle(err))
	}
	return d, nil
}

func (c *conn) describe(sql string) (Description, error) {
	c.seq = 0
	body := make([]byte, 0, len(sql)+1)
	body = append(body, comStmtPrepare)
	body = append(body, sql...)
	if err := c.writePacket(body); err != nil {
		return Description{}, err
	}
	p, err := c.readPacket()
	if err != nil {
		return Description{}, err
	}
	if len(p) > 0 && p[0] == 0xff {
		return Description{}, parseError(p)
	}
	if len(p) < 9 {
		return Description{}, errShortRow
	}
	id := binary.LittleEndian.Uint32(p[1:])
	nCols := binary.LittleEndian.Uint16(p[5:])
	nParams := binary.LittleEndian.Uint16(p[7:])
	d := Description{Params: int(nParams)}
	if nParams > 0 {
		for i := uint16(0); i < nParams; i++ {
			if _, err := c.readPacket(); err != nil {
				return Description{}, err
			}
		}
		if _, err := c.readPacket(); err != nil { // EOF
			return Description{}, err
		}
	}
	if nCols > 0 {
		d.Columns = make([]Column, 0, nCols)
		for i := uint16(0); i < nCols; i++ {
			def, err := c.readPacket()
			if err != nil {
				return Description{}, err
			}
			col, ok := parseColumnDef(def)
			if !ok {
				return Description{}, errShortRow
			}
			d.Columns = append(d.Columns, col)
		}
		if _, err := c.readPacket(); err != nil { // EOF
			return Description{}, err
		}
	}
	// The handle is the server's until it is closed, and a describe that
	// leaked one per declaration would be the unbounded growth the statement
	// cache exists to prevent.
	s := &stmt{c: c, id: id}
	if err := s.close(); err != nil {
		return Description{}, err
	}
	return d, nil
}

// parseColumnDef reads a ColumnDefinition41 packet: six length-encoded
// strings (catalog, schema, table, org_table, name, org_name), a
// length-encoded 0x0c, then charset, length, type, flags and decimals.
//
// Every offset comes from the server and is checked, as columnType's are.
func parseColumnDef(p []byte) (Column, bool) {
	var col Column
	off := 0
	for i := 0; i < 7; i++ {
		if off >= len(p) {
			return Column{}, false
		}
		n, w, ok := lenEncInt(p[off:])
		if !ok {
			return Column{}, false
		}
		if i == 6 {
			n = 0 // the 0x0c marker is a length with no payload
		}
		if n > uint64(len(p)-off-w) {
			return Column{}, false
		}
		if i == 4 {
			col.Name = string(p[off+w : off+w+int(n)])
		}
		off += w + int(n)
	}
	// charset(2) length(4) type(1) flags(2) decimals(1)
	if off+10 > len(p) {
		return Column{}, false
	}
	col.Charset = binary.LittleEndian.Uint16(p[off:])
	col.Length = binary.LittleEndian.Uint32(p[off+2:])
	col.Type = p[off+6]
	col.Flags = binary.LittleEndian.Uint16(p[off+7:])
	col.Decimals = p[off+9]
	return col, true
}
