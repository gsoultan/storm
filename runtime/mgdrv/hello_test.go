// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT
//
// This file is part of storm, a compile-time ORM for PostgreSQL and Go,
// created and owned by Gembit Soultan Shirazi.
// Use of this source code is governed by the MIT License that can be
// found in the LICENSE file at the root of this repository.

package mgdrv

import (
	"strings"
	"testing"

	"github.com/gsoultan/storm/v2/runtime/bsondec"
)

// An appName in the URI used to make every handshake malformed: the
// application sub-document was written to a shadowed slice, so the hello
// carried an "application" element with no body and the server refused it.
func TestHelloIsWellFormedWithAppName(t *testing.T) {
	for _, app := range []string{"", "billing-api"} {
		b, at := startDoc(nil)
		b = appendHello(b, &Config{AppName: app})
		b = endDoc(b, at)
		doc, err := bsondec.JSON(append([]byte{tDocument}, b...))
		if err != nil {
			t.Fatalf("appName %q: hello is not valid BSON: %v", app, err)
		}
		if app != "" && !strings.Contains(string(doc), app) {
			t.Fatalf("appName %q is missing from the hello: %s", app, doc)
		}
		if !strings.Contains(string(doc), `"$db"`) {
			t.Fatalf("appName %q: $db lost from the hello: %s", app, doc)
		}
	}
}
