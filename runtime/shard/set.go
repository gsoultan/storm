// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package shard

import (
	"context"
	"fmt"

	"github.com/gsoultan/storm/v2/runtime"
)

// Set is the shard map: a locator, and the databases it places keys onto.
//
// The shards are held as a SLICE indexed by ID, not a map. A shard lookup
// happens on the path of every query against a sharded table, and the cost of
// that lookup should be a bounds check rather than a hash — which is also why
// ID is a position rather than a name. A Table locator is where names are
// allowed to live, and it pays for its map once, on the keys it was given.
type Set struct {
	loc    Locator
	shards []runtime.DB

	// bounds are the Bound values For and ForID hand back, built once.
	//
	// Not built per call, which is what this was first: a Bound is a struct
	// and returning it as an interface BOXES it, so every routed query
	// allocated 24 bytes — measured, by BenchmarkSetFor, after the package
	// documentation had already claimed routing allocates nothing. A bound is
	// immutable once the Set holds the executor, so one per shard is all
	// there ever is.
	bounds []Bound
}

// New builds a shard set. The shards are given in ID order: the first is
// shard 0.
//
// They are runtime.DB rather than runtime.Executor because a Set can start a transaction,
// and a thing that can begin a transaction is exactly what runtime.DB names.
// Taking Executor here and asserting for DB inside StartTx would be the runtime
// capability sniff ADR-0005 rejected — and would turn "this deployment cannot
// do transactions" from a compile error into a 3am one.
func New(loc Locator, shards ...runtime.DB) (*Set, error) {
	if loc == nil {
		return nil, fmt.Errorf("storm/shard: New needs a locator")
	}
	if len(shards) == 0 {
		return nil, fmt.Errorf("storm/shard: New needs at least one shard")
	}
	if loc.N() != len(shards) {
		return nil, fmt.Errorf("storm/shard: the locator places keys over %d shards and New was given %d; "+
			"a key would resolve to a shard that is not here", loc.N(), len(shards))
	}
	for i, db := range shards {
		if db == nil {
			return nil, fmt.Errorf("storm/shard: shard %d is nil", i)
		}
	}
	set := &Set{loc: loc, shards: append([]runtime.DB(nil), shards...)}
	set.bounds = make([]Bound, len(set.shards))
	for i, db := range set.shards {
		set.bounds[i] = bound{ex: db, id: ID(i)}
	}
	return set, nil
}

// N is how many shards there are.
func (s *Set) N() int { return len(s.shards) }

// For resolves a key to the shard that holds its rows.
func (s *Set) For(k Key) (Bound, error) {
	id, err := s.loc.Locate(k)
	if err != nil {
		return nil, err
	}
	return s.ForID(id)
}

// ForID returns a shard by position, for the caller who already knows which
// one they want — a backfill walking shards in order, or an admin endpoint
// answering a question about shard 3.
func (s *Set) ForID(id ID) (Bound, error) {
	if id < 0 || int(id) >= len(s.bounds) {
		return nil, fmt.Errorf("%w: shard %d, and there are %d (0 to %d)",
			ErrNoShard, id, len(s.shards), len(s.shards)-1)
	}
	return s.bounds[id], nil
}

// StartTx starts a transaction on the one shard k resolves to.
//
// There is no StartTx that spans shards. The caller who wants one wants
// atomicity across databases, which needs a durable coordinator and a
// recovery process — a deployed thing, and storm is imported rather than
// deployed. What storm does instead is refuse the write it can see crossing:
// see Unit.
func (s *Set) StartTx(ctx context.Context, k Key) (BoundTx, error) {
	id, err := s.loc.Locate(k)
	if err != nil {
		return nil, err
	}
	if id < 0 || int(id) >= len(s.shards) {
		return nil, fmt.Errorf("%w: shard %d, and there are %d (0 to %d)",
			ErrNoShard, id, len(s.shards), len(s.shards)-1)
	}
	tx, err := s.shards[id].StartTx(ctx)
	if err != nil {
		return nil, err
	}
	return boundTx{bound: bound{ex: tx, id: id}, tx: tx}, nil
}

// InTx runs fn inside one transaction on the one shard k resolves to, and
// commits it — or rolls back and returns why, including when fn panics. It is
// runtime.InTx with the routing done first.
func (s *Set) InTx(ctx context.Context, k Key, fn func(ex Bound) error) error {
	tx, err := s.StartTx(ctx, k)
	if err != nil {
		return err
	}

	committed := false
	defer func() {
		if p := recover(); p != nil {
			rollback(ctx, tx)
			panic(p)
		}
		if !committed {
			rollback(ctx, tx)
		}
	}()

	if err := fn(tx); err != nil {
		return err
	}
	committed = true
	return tx.Commit(ctx)
}

// Each calls fn once per shard, in ID order, and stops at the first error.
//
// This is the honest version of fan-out, and the name is deliberately not
// Query or All. storm will not run one query across every shard and merge the
// results, because a correct merge has to re-apply ORDER BY, LIMIT and keyset
// pagination across streams — and has no correct answer at all for AVG, for a
// window function, or for a COUNT DISTINCT. An ORM that returned one anyway
// would be returning a wrong number that looks exactly like a right one.
//
// So combining is the caller's, and the shape of the combination says whether
// it is sound. Summing a per-shard COUNT is sound. Averaging per-shard AVGs is
// not, and writing it out is where you notice.
//
// Serial rather than concurrent, on purpose: a backfill that opens every shard
// at once is a thundering herd, and a caller who wants concurrency has
// errgroup and the shard count from N.
func (s *Set) Each(ctx context.Context, fn func(ctx context.Context, id ID, ex Bound) error) error {
	for i := range s.shards {
		if err := ctx.Err(); err != nil {
			return err
		}
		id := ID(i)
		if err := fn(ctx, id, s.bounds[i]); err != nil {
			return fmt.Errorf("shard %d: %w", id, err)
		}
	}
	return nil
}

// rollback is runtime.InTx's: on a context of its own, because ctx is most
// often why fn failed, and a ROLLBACK sent on it would never leave the client.
func rollback(ctx context.Context, tx BoundTx) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runtime.RollbackTimeout)
	defer cancel()
	_ = tx.Rollback(ctx)
}
