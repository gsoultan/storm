// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package oratool

// PrepareRaw's refusals before a server answers. Its live half — the scratch
// user, the checks, the generated scanners run — is internal/oraclespike's.

import (
	"context"
	"strings"
	"testing"
)

func TestPrepareRawRefusesAnEmptyDSNWithTheFlagToPass(t *testing.T) {
	_, _, _, err := PrepareRaw(context.Background(), "", nil, nil, true)
	if err == nil || !strings.Contains(err.Error(), "-dsn oracle://") {
		t.Errorf("want the flag to pass, got %v", err)
	}
}

// No Oracle driver is linked into this module, so the open is refused, and
// the refusal says what to import rather than repeating database/sql.
func TestPrepareRawWithNoDriverSaysWhatToImport(t *testing.T) {
	_, _, _, err := PrepareRaw(context.Background(), "oracle://u:p@127.0.0.1:1/X", nil, nil, true)
	if err == nil || !strings.Contains(err.Error(), "go-ora") {
		t.Errorf("want the driver to import, got %v", err)
	}
}

func TestFirstLineShortensAStatement(t *testing.T) {
	if got := firstLine("  CREATE TABLE t (\n  a NUMBER\n)"); got != "CREATE TABLE t ( ..." {
		t.Errorf("got %q", got)
	}
	if got := firstLine("DROP TABLE t"); got != "DROP TABLE t" {
		t.Errorf("got %q", got)
	}
}
