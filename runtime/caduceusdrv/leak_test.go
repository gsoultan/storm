// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package caduceusdrv_test

import (
	"testing"

	"github.com/gsoultan/storm/v2/internal/leakcheck"
)

// TestMain fails the package's tests if they leave a goroutine blocked for
// ever; see internal/leakcheck.
func TestMain(m *testing.M) { leakcheck.Main(m) }
