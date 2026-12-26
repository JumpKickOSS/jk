#!/usr/bin/env bash
# internal/graphsvc's whole suite, without -short, under the race detector: the package holds the
# workspaces' locks, and in one run its longest test alone takes it near go test's 10 minutes. Two
# groups side by side, each with a limit of its own: that test, and every other one (the first group's
# complement, so no test can be in neither; TestRaceGroupsHoldEveryTest holds the name to a test
# there is). On the gate machine: 505 s and 31 s.
#
#   scripts/ci/graphsvc-race.sh
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2

long='TestAnswersEqualOnTree'
out=$(mktemp -d "${TMPDIR:-/var/tmp}/jk-graphsvc-race.XXXXXX") || exit 2
trap 'rm -rf "$out"' EXIT
start=$(date +%s)
go test -race -c -o "$out/graphsvc.test" ./internal/graphsvc || { echo "graphsvc-race: FAILED: it does not compile"; exit 1; }
cd internal/graphsvc || exit 2
"$out/graphsvc.test" -test.run "^$long\$" -test.timeout 25m >"$out/long.log" 2>&1 &
pid=$!
rc=0
"$out/graphsvc.test" -test.skip "^$long\$" -test.timeout 5m >"$out/rest.log" 2>&1 || rc=$?
[ "$rc" -eq 0 ] || cat "$out/rest.log"
echo "graphsvc-race: every test but $long: rc=$rc, $(($(date +%s) - start)) s"
long_rc=0
wait "$pid" || long_rc=$?
[ "$long_rc" -eq 0 ] || cat "$out/long.log"
echo "graphsvc-race: $long: rc=$long_rc, $(($(date +%s) - start)) s"
[ "$rc" -eq 0 ] && [ "$long_rc" -eq 0 ]
