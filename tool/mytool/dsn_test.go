// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mytool

import (
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/runtime/mydrv"
)

func TestParseDSN(t *testing.T) {
	cfg, err := ParseDSN("mysql://u:p%40ss@db.local/app?tls=required&allow-cleartext-password=true")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "db.local:3306" || cfg.User != "u" || cfg.Password != "p@ss" ||
		cfg.Database != "app" || cfg.TLS != mydrv.TLSRequired || !cfg.AllowCleartextPasswordOverPlaintext {
		t.Errorf("parsed %+v", cfg)
	}
	cfg, err = ParseDSN("mariadb://root@/app?socket=/tmp/my.sock&tls=disabled")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "/tmp/my.sock" || cfg.TLS != mydrv.TLSDisabled {
		t.Errorf("socket: %+v", cfg)
	}
	for _, bad := range []string{
		"postgres://u:p@h/db",
		"mysql://u:secret@/db",
		"mysql://h/db?tls=sometimes",
		"mysql://h/db?allow-cleartext-password=maybe",
	} {
		_, err := ParseDSN(bad)
		if err == nil {
			t.Errorf("%s was accepted", bad)
			continue
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("an error quoted the password: %v", err)
		}
	}
}

// The spelling is what the codegen mapping reads; each name it relies on is
// pinned here, server or not.
func TestTypeNameSpellsWhatTheMappingReads(t *testing.T) {
	for _, c := range []struct {
		col  mydrv.Column
		want string
	}{
		{mydrv.Column{Type: 0x01, Length: 1}, "tinyint(1)"},
		{mydrv.Column{Type: 0x01, Length: 4}, "tinyint"},
		{mydrv.Column{Type: 0x08, Flags: mydrv.FlagUnsigned}, "bigint unsigned"},
		{mydrv.Column{Type: 0xfe, Charset: mydrv.CharsetBinary, Length: 16}, "binary(16)"},
		{mydrv.Column{Type: 0xfe, Flags: mydrv.FlagEnum}, "enum"},
		{mydrv.Column{Type: 0xfd, Charset: 255}, "varchar"},
		{mydrv.Column{Type: 0xfd, Charset: mydrv.CharsetBinary}, "varbinary"},
		{mydrv.Column{Type: 0xfc, Charset: 255}, "text"},
		{mydrv.Column{Type: 0xfc, Charset: mydrv.CharsetBinary}, "blob"},
		{mydrv.Column{Type: 0xf6}, "decimal"},
		{mydrv.Column{Type: 0x0c}, "datetime"},
		{mydrv.Column{Type: 0xf5}, "json"},
		{mydrv.Column{Type: 0x42}, "type 0x42"},
	} {
		if got := TypeName(c.col); got != c.want {
			t.Errorf("%+v: %q, want %q", c.col, got, c.want)
		}
	}
}
