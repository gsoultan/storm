#!/usr/bin/env bash
# Coverage floors for the packages whose correctness is not observable from
# outside — a wrong fragment table or a wrong splice produces valid SQL that
# means something else.
#
# Floors, not targets. They stop coverage falling silently; they say nothing
# about whether the tests are good, and a package at its floor with bad tests is
# worse than one below it with good ones.
set -uo pipefail
cd "$(dirname "$0")/../.."

declare -a FLOORS=(
  "github.com/gsoultan/storm/v2/runtime 95"
  # The only package that knows the PostgreSQL driver (caduceus) exists, and the home of the wire-format
  # guard: a wrong entry in its deny-list is a value decoded as the wrong type,
  # which is precisely the "not observable from outside" failure floors are for.
  # Lower than the others because a driver adapter's remaining statements are
  # error plumbing that needs a broken server to reach.
  "github.com/gsoultan/storm/v2/runtime/caduceusdrv 85"
  # The shard router. No server is needed to reach any of it — routing is
  # arithmetic and a lookup — so the floor is high, and it should be: a
  # mistake here sends a query to the wrong database, which returns rows
  # rather than an error.
  "github.com/gsoultan/storm/v2/runtime/shard 95"
  # The MySQL/MariaDB adapter, which is a wire protocol written by hand: an
  # off-by-one in a packet offset produces a plausible value, not an error.
  # Needs STORM_MYSQL_ADDR to reach anything, which is the same bargain caduceusdrv
  # makes with STORM_DSN.
  "github.com/gsoultan/storm/v2/runtime/mydrv 80"
  # The query result cache. No server needed for any of it — the Store is an
  # interface and the tests hold a map — and a mistake here is a cached answer
  # handed to the wrong caller, or to the right one after an invalidation.
  "github.com/gsoultan/storm/v2/runtime/qcache 95"
  # Statement and lifecycle hooks. No server needed: the port is faked. A
  # mistake here is an After that never fires, fires twice, or a value-shaped
  # result that stops being one behind the decorator.
  "github.com/gsoultan/storm/v2/runtime/hooks 95"
  # The Redis client: a wire protocol, like mydrv. The offline half drives a
  # fake server through every malformed reply; STORM_REDIS_URL adds the live
  # half, which CI's test job has.
  "github.com/gsoultan/storm/v2/runtime/redisdrv 85"
  "github.com/gsoultan/storm/v2/compile/mysql 80"
  "github.com/gsoultan/storm/v2/compile/mariadb 80"
  "github.com/gsoultan/storm/v2/runtime/mydec 90"
  "github.com/gsoultan/storm/v2/compile/myddl 85"
  # M10's two, at the level they landed. The SQL Server lowering has a live
  # gate too (scripts/check/mssql.sh), but that one runs in a separate module
  # and needs a server, so it contributes nothing here — which is exactly why
  # these floors matter: they are what holds when the server is not there.
  "github.com/gsoultan/storm/v2/compile/mssql 85"
  "github.com/gsoultan/storm/v2/compile/msddl 85"
  # runtime/msdrv and runtime/msdec are NOT here. Their live half needs a SQL
  # Server, which this run does not have — it would measure a suite that
  # skipped, and a floor met by a package whose tests did not run is a floor
  # that means nothing. They are enforced in scripts/check/mssql.sh, which does
  # have one.
  # The MongoDB back end's server-free half. runtime/mgdrv is NOT here, for
  # msdrv's reason: its live half needs a replica set, and its floor is in
  # scripts/check/mongo.sh, which has one.
  "github.com/gsoultan/storm/v2/compile/mongo 95"
  "github.com/gsoultan/storm/v2/compile/mgddl 95"
  "github.com/gsoultan/storm/v2/runtime/bsondec 95"
  "github.com/gsoultan/storm/v2/runtime/mgsplice 95"
  "github.com/gsoultan/storm/v2/runtime/mgcascade 95"
  "github.com/gsoultan/storm/v2/compile/mgexpr 95"
  "github.com/gsoultan/storm/v2/codegen/mongo 85"
  # ClickHouse. All three are reachable without a server: the adapter's
  # tests drive a fake database/sql driver, and the live half is in
  # scripts/check/clickhouse.sh.
  "github.com/gsoultan/storm/v2/compile/clickhouse 90"
  "github.com/gsoultan/storm/v2/compile/chddl 95"
  "github.com/gsoultan/storm/v2/runtime/chdrv 90"
  # Cassandra's statements and DDL. runtime/caduceusdrv/cqldrv is NOT here,
  # for mgdrv's reason: offline only its parser and evaluator run, and its
  # floor is in scripts/check/cassandra.sh, which has a server.
  "github.com/gsoultan/storm/v2/compile/cql 90"
  "github.com/gsoultan/storm/v2/compile/cqlddl 95"
  "github.com/gsoultan/storm/v2/compile/pgsql 80"
  "github.com/gsoultan/storm/v2/compile/pgddl 90"
  "github.com/gsoultan/storm/v2/codegen 85"
  "github.com/gsoultan/storm/v2/migrate 75"
  "github.com/gsoultan/storm/v2/schema/pg 80"
  "github.com/gsoultan/storm/v2 65"
  # 65, and the number is DRIFTING for a reason the floor does not watch for.
  #
  # The CLI, and only the PostgreSQL half of it. The SQL Server half MOVED, on
  # the third drift, as the note that used to live here said it should: it is
  # tool/mstool now, and its floor is in scripts/check/mssql.sh beside the
  # other packages that need a server to mean anything.
  #
  # If this number starts sliding again, the question to ask is which half of
  # tool the sliding code belongs to — not what the number should be.
  "github.com/gsoultan/storm/v2/tool 70"
  "github.com/gsoultan/storm/v2/tool/mytool 70"
)

prof=$(mktemp)
trap 'rm -f "$prof"' EXIT

echo "== measuring =="
# The output is KEPT. It used to go to /dev/null, so a suite that failed here
# and nowhere else — this is the only run built with -coverpkg, which compiles
# every package differently from the plain one above it — reported one line
# with no test name in it, and finding out cost a CI round trip.
out=$(mktemp)
if ! go test -count=1 -coverpkg=./... -coverprofile="$prof" ./... >"$out" 2>&1; then
  echo "FAILED: the test suite must pass before coverage means anything"
  grep -E "^(--- )?FAIL|^# |panic:" "$out" | head -20 | sed 's/^/    /'
  rm -f "$out"
  exit 1
fi
rm -f "$out"

fail=0
for entry in "${FLOORS[@]}"; do
  pkg=${entry% *}
  floor=${entry##* }
  # Average of per-function coverage for files in exactly this package.
  pct=$(go tool cover -func="$prof" \
        | awk -v p="$pkg/" '{ f=$1; sub(/:.*/,"",f); d=f; sub(/\/[^\/]*$/,"/",d);
            if (d == p) { c=$NF; sub(/%/,"",c); n++; s+=c } }
            END { if (n) printf "%.1f", s/n; else print "0" }')
  ok=$(awk -v a="$pct" -v b="$floor" 'BEGIN{print (a+0 >= b+0) ? "ok" : "low"}')
  printf '  %-42s %6s%%  floor %s%%  %s\n' "${pkg#github.com/gsoultan/}" "$pct" "$floor" "$ok"
  [ "$ok" = ok ] || fail=1
done

if [ "$fail" -eq 0 ]; then echo "OK: every package is above its floor"; else echo "FAILED"; fi
exit "$fail"
