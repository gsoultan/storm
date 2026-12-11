// Copyright (c) 2026 Gembit Soultan Shirazi
// SPDX-License-Identifier: MIT

package leakcheck

import (
	"strings"
	"testing"
	"time"
)

// TestLeakedFindsABlockedGoroutine pins that the profile does see a goroutine
// nothing can ever wake, so a Main that reports nothing means something.
func TestLeakedFindsABlockedGoroutine(t *testing.T) {
	_, before := Leaked()
	func() {
		ch := make(chan int)
		go func() { ch <- 1 }()
	}()
	// The goroutine has to reach its send before it is leaked.
	var report string
	var after int
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if report, after = Leaked(); after > before {
			break
		}
	}
	if after <= before {
		t.Fatalf("a goroutine blocked on an unreachable channel was not reported (before %d, after %d)", before, after)
	}
	if !strings.Contains(report, "TestLeakedFindsABlockedGoroutine") {
		t.Fatalf("the report does not name the leaking test:\n%s", report)
	}
}
