#!/usr/bin/env bash
# The unit packages starved of CPU: GOMAXPROCS=2 beside one busy loop per CPU, each test three
# times in a shuffled order. A test that waits on a fixed sleep, reads a file before its writer is
# done or assumes two goroutines interleave in some order passes on an idle workstation and fails
# on a loaded runner; here it fails on the workstation. A test that fails here is fixed or deleted,
# not retried. The merge gate's batch tier runs it (gate.sh --tier batch, its starved stage),
# alone: the busy loops are the load.
#
#   scripts/ci/starved.sh [extra go test flags]
#
# The busy loops are this script's children, stopped by PID when it ends, however it ends.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2

pkgs=$(go list ./... | grep -v '/e2e$') || { echo "starved: go list failed" >&2; exit 2; }
# Built before the load starts: what is measured is the tests, not the compiles.
# shellcheck disable=SC2086 # one package per word is wanted
go test -count=1 -run '^$' $pkgs >/dev/null || { echo "starved: the packages do not build" >&2; exit 2; }

hogs=()
# shellcheck disable=SC2329 # the EXIT trap's
stop() {
  [ ${#hogs[@]} -eq 0 ] || kill "${hogs[@]}" 2>/dev/null
  wait 2>/dev/null
}
trap stop EXIT
trap 'exit 130' INT TERM
n=$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)
for _ in $(seq "$n"); do
  (while :; do :; done) &
  hogs+=($!)
done
echo "starved: $n busy loops, GOMAXPROCS=2, -count=3 -shuffle=on -short"

start=$(date +%s)
rc=0
# shellcheck disable=SC2086 # one package per word is wanted
GOMAXPROCS=2 go test -count=3 -shuffle=on -short -timeout 60m "$@" $pkgs || rc=$?
echo "starved: rc=$rc, $(($(date +%s) - start)) s wall"
exit "$rc"
