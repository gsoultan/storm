#!/usr/bin/env bash
# Does storm's CockroachDB target work against CockroachDB?
#
# CockroachDB speaks PostgreSQL's protocol, so the runtime is caduceusdrv and
# the decoders are PostgreSQL's — what is under test is what differs: the DDL
# compile/crdbddl emits, and the SQL a package generated for -dialect
# cockroach runs, which is compile/pgsql's except where compile/cockroach says
# otherwise. Both are proven by running them:
#
#   1. the kitchen-sink model's DDL applies, statement by statement, and the
#      refusals are exactly the expected ones;
#   2. generated packages run the relation, soft-delete, set-based-write and
#      bounded-purge fixtures the other targets run.
#
#   docker run -d -p 26257:26257 cockroachdb/cockroach:v25.2.0 start-single-node --insecure
#   STORM_CRDB_DSN='postgres://root@localhost:26257/defaultdb?sslmode=disable' scripts/check/cockroach.sh
set -uo pipefail
cd "$(dirname "$0")/../.."

if [ -z "${STORM_CRDB_DSN:-}" ]; then
  if [ -n "${CI:-}" ]; then
    echo "STORM_CRDB_DSN unset in CI: this gate cannot pass by not running" >&2
    exit 1
  fi
  echo "STORM_CRDB_DSN unset; skipping the CockroachDB check"
  exit 0
fi

fail=0
out=$(mktemp)
trap 'rm -f "$out"' EXIT

echo "== the DDL storm emits for CockroachDB APPLIES =="
echo "== generated packages run the shared fixtures against CockroachDB =="
if ! go test -count=1 -v -run 'TestCockroachDDLApplies$|TestAutoRefusesCockroach$' . >"$out" 2>&1 ||
   ! go test -count=1 -v -run 'AgainstCockroach$' ./codegen/ >>"$out" 2>&1; then
  echo "  CockroachDB refused something storm emitted:"
  grep -E "^(    )?(--- FAIL|.*\.go:[0-9]+:)" "$out" | head -40 | sed 's/^/    /'
  fail=1
fi

# COUNT the passes, do not trust the word ok: every test here skips without
# a DSN, and a skip prints ok too.
want=6
got=$(grep -cE '^--- PASS: (TestCockroachDDLApplies|TestAutoRefusesCockroach|Test[A-Za-z]+AgainstCockroach) ' "$out")
if [ "$got" -ne "$want" ]; then
  echo "  $got of $want CockroachDB suites passed — a suite that skipped proved nothing"
  fail=1
fi

if [ "$fail" -ne 0 ]; then
  exit 1
fi
echo "OK: CockroachDB applies storm's DDL and runs its generated packages"
