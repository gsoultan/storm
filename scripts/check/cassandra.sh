#!/usr/bin/env bash
# Does storm's Cassandra target work against Cassandra (or ScyllaDB)?
#
# A package generated for -dialect cassandra sends compile/cql's statements,
# and runtime/caduceusdrv/cqldrv runs them as native CQL: keyed reads by
# partition, scans filtered at the server and finished here, inserts and
# per-row updates and deletes as lightweight transactions, and the unique and
# foreign keys compile/cqlddl recorded held on every write. Proven by running:
#
#   1. the adapter's own contract (runtime/caduceusdrv/cqldrv live_test.go);
#   2. generated packages end to end (codegen cassandralive_test.go): a
#      table's reads and writes, and a relation model's plans, many-to-many
#      loads, per-parent limits, EXISTS predicates and probes.
#
#   docker run -d -p 9042:9042 cassandra:5.0
#   STORM_CQL_DSN='cassandra://localhost:9042' scripts/check/cassandra.sh
set -uo pipefail
cd "$(dirname "$0")/../.."

if [ -z "${STORM_CQL_DSN:-}" ]; then
  if [ -n "${CI:-}" ]; then
    echo "STORM_CQL_DSN unset in CI: this gate cannot pass by not running" >&2
    exit 1
  fi
  echo "STORM_CQL_DSN unset; skipping the Cassandra check"
  exit 0
fi

fail=0
out=$(mktemp)
trap 'rm -f "$out"' EXIT

echo "== the adapter runs storm's statements as CQL and holds the rules =="
if ! go test -count=1 -v \
      -coverpkg=github.com/gsoultan/storm/v2/runtime/caduceusdrv/cqldrv \
      ./runtime/caduceusdrv/cqldrv/ >"$out" 2>&1; then
  echo "  the adapter failed:"
  grep -E "^(    )?(--- FAIL|.*\.go:[0-9]+:)" "$out" | head -40 | sed 's/^/    /'
  fail=1
fi

echo "== a generated package runs its reads and writes over Cassandra =="
if ! go test -count=1 -v -run 'TestGenerated(PackageRuns|RelationsRun)AgainstCassandra$' ./codegen/ >>"$out" 2>&1; then
  echo "  the generated package failed:"
  grep -E "(--- FAIL|_test\.go:[0-9]+:)" "$out" | head -40 | sed 's/^/    /'
  fail=1
fi

# COUNT the passes, do not trust the word ok: every test here skips without
# a DSN, and a skip prints ok too.
want=10
got=$(grep -cE '^--- PASS: (TestTheAdapterAgainstCassandra|TestAPoolNeedsTheCatalogueAgainstCassandra|TestChecksAndGeneratedColumnsAgainstCassandra|TestRelationsAgainstCassandra|TestJoinsAgainstCassandra|TestAggregatesAgainstCassandra|TestUnionsAgainstCassandra|TestTraversalsAgainstCassandra|TestGeneratedPackageRunsAgainstCassandra|TestGeneratedRelationsRunAgainstCassandra) ' "$out")
if [ "$got" -ne "$want" ]; then
  echo "  $got of $want Cassandra suites passed — a suite that skipped proved nothing"
  fail=1
fi

# The adapter's floor is measured here, where a server is, as mgdrv's is in
# scripts/check/mongo.sh: offline, only its parser and evaluator can run.
floor=80
cov=$(grep -oE 'coverage: [0-9.]+% of statements in github.com/gsoultan/storm/v2/runtime/caduceusdrv/cqldrv' "$out" | head -1 | grep -oE '[0-9.]+' | head -1)
if [ -z "$cov" ] || awk -v c="$cov" -v f="$floor" 'BEGIN { exit !(c < f) }'; then
  echo "  runtime/caduceusdrv/cqldrv coverage ${cov:-unknown}% is under its floor of ${floor}%"
  fail=1
fi

if [ "$fail" -ne 0 ]; then
  exit 1
fi
echo "OK: storm's generated packages run as native CQL over Cassandra (cqldrv ${cov}%)"
