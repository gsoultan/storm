// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

// Package mytool is the MySQL and MariaDB half of the storm CLI.
//
// A package of its own for the reason tool/mstool is one: the code here needs
// a MySQL or MariaDB server to exercise, and that server is in the mysql and
// mariadb CI jobs, not the PostgreSQL one whose coverage floor tool/ is held to.
package mytool

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/gsoultan/storm/v2/runtime/mydrv"
)

// ParseDSN reads a connection URL into a mydrv.Config:
//
//	mysql://user:password@host:3306/database?tls=preferred
//	mariadb://user:password@host:3306/database
//	mysql://user:password@/database?socket=/tmp/mysql.sock
//
// tls is preferred (the default), required or disabled.
// allow-cleartext-password=true sets AllowCleartextPasswordOverPlaintext, which
// a server that has never seen the account needs on a socket with no TLS; see
// that field for what it costs.
func ParseDSN(dsn string) (mydrv.Config, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return mydrv.Config{}, fmt.Errorf("reading the MySQL DSN: %w", err)
	}
	if u.Scheme != "mysql" && u.Scheme != "mariadb" {
		return mydrv.Config{}, fmt.Errorf(
			"a MySQL or MariaDB DSN starts mysql:// or mariadb://, not %q", u.Scheme+"://")
	}
	var cfg mydrv.Config
	if u.User != nil {
		cfg.User = u.User.Username()
		cfg.Password, _ = u.User.Password()
	}
	cfg.Database = strings.TrimPrefix(u.Path, "/")
	q := u.Query()
	switch {
	case q.Get("socket") != "":
		cfg.Addr = q.Get("socket")
	case u.Host == "":
		return mydrv.Config{}, fmt.Errorf("the MySQL DSN names no host: %s", redact(u))
	case u.Port() == "":
		cfg.Addr = u.Host + ":3306"
	default:
		cfg.Addr = u.Host
	}
	switch q.Get("tls") {
	case "", "preferred":
		cfg.TLS = mydrv.TLSPreferred
	case "required":
		cfg.TLS = mydrv.TLSRequired
	case "disabled":
		cfg.TLS = mydrv.TLSDisabled
	default:
		return mydrv.Config{}, fmt.Errorf(
			"tls=%q: the MySQL DSN takes tls=preferred, required or disabled", q.Get("tls"))
	}
	if v := q.Get("allow-cleartext-password"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return mydrv.Config{}, fmt.Errorf("allow-cleartext-password=%q: %w", v, err)
		}
		cfg.AllowCleartextPasswordOverPlaintext = b
	}
	return cfg, nil
}

// redact is the DSN with its password removed, for an error message.
func redact(u *url.URL) string {
	c := *u
	if c.User != nil {
		c.User = url.User(c.User.Username())
	}
	return c.String()
}
