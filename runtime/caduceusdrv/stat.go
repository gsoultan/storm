// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package caduceusdrv

import "time"

// PoolStat is a Pool's state at one moment, for metrics. The counts are the
// ones pgxpool.Stat reports, under the same names, so a dashboard built on
// those keeps its meaning.
type PoolStat struct {
	// AcquiredConns are in use: lent to a statement whose result is not yet
	// read, a transaction not yet settled, or an Acquire callback.
	AcquiredConns int
	// IdleConns are open and waiting to be handed out.
	IdleConns int
	// ConstructingConns are being opened for a caller.
	ConstructingConns int
	// MaxConns is the most the pool opens at once.
	MaxConns int

	// AcquireCount is every connection handed out.
	AcquireCount int64
	// EmptyAcquireCount is the acquires that found no idle connection and
	// waited: for one to be given back, or for a new one to be opened.
	EmptyAcquireCount int64
	// EmptyAcquireWaitTime is the time those acquires spent waiting.
	EmptyAcquireWaitTime time.Duration
	// CanceledAcquireCount is the acquires given up before a connection
	// came: the caller's context ended, or AcquireTimeout passed.
	CanceledAcquireCount int64
}

// Stat reports the pool's state. It takes the pool's lock only to count the
// idle connections.
func (p *Pool) Stat() PoolStat {
	p.mu.Lock()
	idle := len(p.idle)
	p.mu.Unlock()
	constructing := int(p.constructing.Load())
	// A slot is held from acquire to release, including while a connection
	// is being opened for it.
	acquired := max(len(p.slots)-constructing, 0)
	return PoolStat{
		AcquiredConns:        acquired,
		IdleConns:            idle,
		ConstructingConns:    constructing,
		MaxConns:             p.config.MaxConns,
		AcquireCount:         p.acquires.Load(),
		EmptyAcquireCount:    p.emptyAcquires.Load(),
		EmptyAcquireWaitTime: time.Duration(p.emptyAcquireWait.Load()),
		CanceledAcquireCount: p.canceledAcquires.Load(),
	}
}
