// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package storm_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/gsoultan/caduceus"
	"github.com/gsoultan/storm/v2"
	"github.com/gsoultan/storm/v2/compile/crdbddl"
	"github.com/gsoultan/storm/v2/internal/testmodel"
	"github.com/gsoultan/storm/v2/migrate"
	"github.com/gsoultan/storm/v2/schema"
)

// The kitchen-sink model's DDL, APPLIED to CockroachDB.
//
// The model declares every construct storm has, PostgreSQL-only ones
// included, so the test does two things: it pins what compile/crdbddl refuses
// of it — exactly that list, so a refusal can neither appear nor vanish
// without this changing — and it applies everything else, one statement at a
// time, so a widening that CockroachDB does not in fact accept fails here
// naming the statement.
func TestCockroachDDLApplies(t *testing.T) {
	dsn := os.Getenv("STORM_CRDB_DSN")
	if dsn == "" {
		t.Skip("STORM_CRDB_DSN unset")
	}
	s, err := storm.Build(testmodel.All()...)
	if err != nil {
		t.Fatal(err)
	}
	err = crdbddl.Check(s)
	if err == nil {
		t.Fatal("the kitchen-sink model ported whole; it declares constructs CockroachDB lacks")
	}
	for _, want := range []string{
		"bookings: exclusion constraint",
		"index ix_documents_ref is NULLS NOT DISTINCT",
		"index ix_documents_slug_c orders slug by collation C",
		"events.net is cidr",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not mention %q:\n%v", want, err)
		}
	}
	if n := strings.Count(err.Error(), "\n"); n != 4 {
		t.Errorf("%d refusals, want 4:\n%v", n, err)
	}

	// What is left once the refused constructs are taken out must port and
	// apply.
	kept := &schema.Schema{Enums: s.Enums}
	for _, tb := range s.Tables {
		switch tb.Name {
		case "bookings", "events":
			continue
		}
		cp := *tb
		cp.Indexes = nil
		for _, ix := range tb.Indexes {
			if name := tb.IndexName(ix); name == "ix_documents_ref" || name == "ix_documents_slug_c" {
				continue
			}
			cp.Indexes = append(cp.Indexes, ix)
		}
		kept.Tables = append(kept.Tables, &cp)
	}
	for _, tb := range kept.Tables {
		var fks []*schema.ForeignKey
		for _, fk := range tb.ForeignKeys {
			if fk.RefTable != "bookings" && fk.RefTable != "events" {
				fks = append(fks, fk)
			}
		}
		tb.ForeignKeys = fks
	}
	ddl, err := crdbddl.Create(kept)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	c, err := caduceus.Connect(ctx, dsn, caduceus.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	const db = "storm_crdb_ddl"
	for _, st := range []string{"DROP DATABASE IF EXISTS " + db + " CASCADE", "CREATE DATABASE " + db, "USE " + db} {
		if _, err := c.Exec(ctx, st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	n := 0
	for _, st := range strings.Split(ddl, ";\n") {
		if st = strings.TrimSpace(st); st == "" {
			continue
		}
		n++
		if _, err := c.Exec(ctx, st); err != nil {
			t.Errorf("CockroachDB refused a statement crdbddl emitted: %v\n%s", err, st)
		}
	}
	if n < 20 {
		t.Errorf("applied %d statements; the model should produce far more", n)
	}
}

// migrate.Auto refuses CockroachDB before it touches anything: the advisory
// lock it relies on is a no-op there.
func TestAutoRefusesCockroach(t *testing.T) {
	dsn := os.Getenv("STORM_CRDB_DSN")
	if dsn == "" {
		t.Skip("STORM_CRDB_DSN unset")
	}
	ctx := context.Background()
	c, err := caduceus.Connect(ctx, dsn, caduceus.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	s, err := storm.Build(testmodel.All()...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Auto(ctx, c, s, migrate.AutoOptions{}); !errors.Is(err, migrate.ErrCockroach) {
		t.Fatalf("Auto against CockroachDB returned %v, want ErrCockroach", err)
	}
}
