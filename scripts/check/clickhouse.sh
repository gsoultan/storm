#!/usr/bin/env bash
# Does storm's ClickHouse target work against ClickHouse?
#
# ClickHouse is an analytical engine, so most of what storm promises is
# EMULATED there — row counts for UPDATE and DELETE, primary, unique and
# foreign keys, ON DELETE actions — and an emulation is only as good as the
# server agreeing with it. Both halves are proven by running them:
#
#   1. runtime/chdrv enforces the keys compile/chddl records, against a
#      server: duplicates and dangling references refused, ON DELETE
#      performed;
#   2. a generated package runs the relation fixture every target runs.
#
#   docker run -d -p 9000:9000 clickhouse/clickhouse-server:26.8
#   STORM_CH_DSN='clickhouse://default@localhost:9000/default' scripts/check/clickhouse.sh
set -uo pipefail
cd "$(dirname "$0")/../.."

if [ -z "${STORM_CH_DSN:-}" ]; then
  if [ -n "${CI:-}" ]; then
    echo "STORM_CH_DSN unset in CI: this gate cannot pass by not running" >&2
    exit 1
  fi
  echo "STORM_CH_DSN unset; skipping the ClickHouse check"
  exit 0
fi

fail=0
out=$(mktemp)
trap 'rm -f "$out"' EXIT

echo "== runtime/chdrv enforces the keys ClickHouse does not =="
echo "== a generated package runs the relation fixture against ClickHouse =="
if ! go test -count=1 -v -run 'AgainstClickHouse$' ./runtime/chdrv/ >"$out" 2>&1 ||
   ! go test -count=1 -v -run 'AgainstClickHouse$' ./codegen/ >>"$out" 2>&1; then
  echo "  ClickHouse refused something storm emitted:"
  grep -E "^(    )?(--- FAIL|.*\.go:[0-9]+:)" "$out" | head -40 | sed 's/^/    /'
  fail=1
fi

# COUNT the passes, do not trust the word ok: every test here skips without
# a DSN, and a skip prints ok too.
want=2
got=$(grep -cE '^--- PASS: Test[A-Za-z]+AgainstClickHouse ' "$out")
if [ "$got" -ne "$want" ]; then
  echo "  $got of $want ClickHouse suites passed — a suite that skipped proved nothing"
  fail=1
fi

if [ "$fail" -ne 0 ]; then
  exit 1
fi
echo "OK: ClickHouse runs storm's generated packages, with its keys enforced"
