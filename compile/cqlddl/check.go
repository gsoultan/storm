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
	"fmt"
	"sort"
	"strings"

	"github.com/gsoultan/storm/v2/compile/cql"
	"github.com/gsoultan/storm/v2/compile/liteddl"
	"github.com/gsoultan/storm/v2/schema"
)

// Check reports everything in s that Cassandra cannot hold, or that storm does
// not generate for it yet, every reason at once, or nil.
//
// Values are bound and stored as runtime/sqlitedrv binds them, so a column
// type SQLite cannot hold — an array, a range, a numeric wider than fifteen
// digits — is refused for the reason compile/liteddl gives.
//
// A CHECK or a generated column is accepted when cqldrv can evaluate its
// expression (see Expr), and refused naming what it cannot.
//
// Relations, fetch plans, child Top-N reads and the EXISTS predicates and
// probes they bring are run by cqldrv over the tables they name.
//
// A declared join is run by cqldrv when compile/cql can write it: one over a
// declared aggregation, or with an expression cqldrv does not evaluate, is
// refused naming it.
//
// A declared aggregation is run by cqldrv when compile/cql can write it:
// grouping sets, FirstOf, a window or an expression cqldrv does not evaluate
// is refused naming it.
//
// A declared union is run by cqldrv when compile/cql can write each branch.
//
// Not generated yet, each refused naming the construct: arcs, a self-reference (its recursive read), a unique key over an expression or with a WHERE of the model's
// own, ON UPDATE actions, row locks and the claim, counter steps and
// INSERT … SELECT.
func Check(s *schema.Schema) error {
	var problems []string
	if err := liteddl.Check(s); err != nil {
		for _, line := range strings.Split(err.Error(), "\n")[1:] {
			if line != "" {
				problems = append(problems, line)
			}
		}
	}
	later := func(t *schema.Table, what string) {
		problems = append(problems, fmt.Sprintf("  %s%s: %s is not generated for Cassandra yet", at(t.Pos), t.Name, what))
	}
	for _, u := range s.Unions {
		_, err := cql.UnionSelect(u, nil)
		if err == nil {
			_, err = cql.UnionSuffix(u)
		}
		if err != nil {
			problems = append(problems, "  union "+u.Name+": "+err.Error())
		}
	}
	for _, t := range s.Tables {
		for what, used := range map[string]bool{
			"a polymorphic reference": len(t.Arcs) > 0 || len(t.AnyRefs) > 0,
			"a projection":            len(t.Projections) > 0,
			"Takes":                   t.Takes,
			"Tallies":                 t.Tallies, "InsertSelect": len(t.InsertSelects) > 0,
			"Lockable": t.Lockable, "Turns": t.Turns != "",
			"a shard key": t.ShardKey != "",
		} {
			if used {
				later(t, what)
			}
		}
		for _, j := range t.Joins {
			_, err := cql.JoinSelect(t.Name, j, nil)
			if err == nil {
				_, err = cql.JoinSuffix(j)
			}
			if err == nil {
				_, err = cql.JoinDeclaredWhere(j, "")
			}
			if err != nil {
				problems = append(problems, "  "+at(t.Pos)+t.Name+": join "+j.Name+": "+err.Error())
			}
		}
		for _, a := range t.Aggregates {
			_, err := cql.AggregateSelect(t.Name, a)
			if err == nil {
				_, err = cql.AggregateSuffix(a)
			}
			if err == nil {
				_, err = cql.AggregateWhere(a)
			}
			if err != nil {
				problems = append(problems, "  "+at(t.Pos)+t.Name+": aggregate "+a.Name+": "+err.Error())
			}
		}
		for _, rel := range t.Relations {
			if rel.Target == t.Name && !rel.ToMany && rel.Column != "" {
				later(t, "the self-reference "+rel.Field+" (its recursive read)")
			}
		}
		for _, c := range t.Columns {
			if c.Generated != "" {
				if err := Expr(t, c.Generated); err != nil {
					problems = append(problems, "  "+at(c.Pos)+t.Name+"."+c.Name+"'s generated expression: "+err.Error())
				}
			}
			if _, ok := Default(c); !ok {
				problems = append(problems, "  "+at(c.Pos)+errDefault(t, c).Error())
			}
		}
		for _, c := range t.Checks {
			if len(c.Arc) > 0 {
				continue
			}
			if err := Expr(t, c.Expr); err != nil {
				problems = append(problems, "  "+at(t.Pos)+t.Name+"'s check "+c.Name+": "+err.Error())
			}
		}
		for _, u := range t.Uniques {
			for _, c := range u.Columns {
				if t.Column(c) == nil {
					later(t, "unique key "+u.Name+" over an expression")
					break
				}
			}
		}
		for _, ix := range t.Indexes {
			if !ix.Unique {
				continue
			}
			if ix.Where != "" && ix.LiveCol == "" {
				later(t, "unique index "+t.IndexName(ix)+" with a WHERE")
			}
			for _, c := range ix.Columns {
				if c.Expr {
					later(t, "unique index "+t.IndexName(ix)+" over an expression")
					break
				}
			}
		}
		for _, fk := range t.ForeignKeys {
			if fk.OnDelete == schema.SetDefault {
				later(t, fk.Name+"'s ON DELETE SET DEFAULT")
			}
			if fk.OnUpdate != schema.NoAction && fk.OnUpdate != schema.Restrict {
				later(t, fk.Name+"'s ON UPDATE action")
			}
			if fk.Deferrable {
				later(t, "deferrable foreign key "+fk.Name)
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return errors.New("cqlddl: the schema uses what storm's Cassandra back end cannot hold:\n" +
		strings.Join(problems, "\n"))
}

func errDefault(t *schema.Table, c *schema.Column) error {
	return fmt.Errorf("%s.%s: default %s is not a constant, now() or a uuid, which is all cqldrv evaluates",
		t.Name, c.Name, c.Default)
}

func at(pos string) string {
	if pos == "" {
		return ""
	}
	return pos + ": "
}
