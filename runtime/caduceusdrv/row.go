// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package caduceusdrv

import (
	"errors"

	"github.com/gsoultan/caduceus"
)

// Row is the result of Pool.QueryRow.
type Row struct {
	r       *caduceus.Row
	release ender
	err     error
}

// errRowScanned is a Row scanned a second time.
var errRowScanned = errors.New("caduceusdrv: the row was already scanned, and its connection given back")

// Scan reads the row into dest, as caduceus's Row.Scan does, and gives the
// connection back. A query that returned no row is caduceus.ErrNoRows.
//
// A second Scan returns an error and touches nothing: by then the connection
// is back in the pool, possibly serving another goroutine, and giving it back
// again would free a slot the pool never took.
func (r *Row) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if r.release == nil {
		return errRowScanned
	}
	release := r.release
	r.release = nil
	// Deferred, so a Scan that panics (a destination caduceus cannot write
	// to, say) still gives the connection back rather than leaking its slot.
	defer release.end()
	return classify(r.r.Scan(dest...))
}
