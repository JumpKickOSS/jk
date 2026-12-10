#!/usr/bin/env bash
# The end-to-end suite (CI's e2e job): the real jk (and the daemon it spawns) against fixtures, each
# test with a private jk home, then the performance gate over what it measured. The Java tests
# run when the Java pack is assembled in packs/java (CI's java job does that first) and skip
# otherwise, saying why.
#
# The budgeted walls (e2e/walls_test.go: the small builds' first and second builds, and go alone
# doing the first build's work) are measured first, in a step of their own with every test alone
# (JK_E2E_PERF=1): beside the parallel suite on a four-CPU runner they measured the load.
#
#   scripts/ci/e2e.sh [--slow] [extra go test flags]
#
# --slow also runs the tests behind -tags slow (minutes each: this repository built and graphed
# by jk, a release shipped with the Java pack). Scratch goes to $RUNNER_TEMP, else /var/tmp.
set -euo pipefail
cd "$(dirname "$0")/../.."

tags=()
if [ "${1:-}" = --slow ]; then
  tags=(-tags slow)
  shift
fi
scratch="${RUNNER_TEMP:-/var/tmp}/jk-e2e.$$"
mkdir -p "$scratch"
trap 'rm -rf "$scratch"' EXIT
metrics="${JK_E2E_METRICS:-$scratch/metrics.jsonl}"

# ${tags[@]+...}: macOS's bash 3.2 takes an empty array as unset under set -u, and an expansion
# error there ended the script before go test ran, and the daily macOS e2e job passed having run
# nothing.
uptime 2>/dev/null || true
rc=0
TMPDIR="$scratch" JK_E2E_METRICS="$metrics" JK_E2E_PERF=1 go test ${tags[@]+"${tags[@]}"} ./e2e -run '^TestWall' -count=1 -v -timeout 20m || rc=$?
start=$(date +%s)
TMPDIR="$scratch" JK_E2E_METRICS="$metrics" go test ${tags[@]+"${tags[@]}"} ./e2e ./packs/java/... -timeout 40m "$@" || rc=$?
echo "e2e: $(( $(date +%s) - start )) s wall"
uptime 2>/dev/null || true

if [ -s "$metrics" ]; then
  go run ./e2e/perfgate -required=false "$metrics" || rc=$?
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    { echo "### Performance"; go run ./e2e/perfgate -required=false "$metrics" || true; } >>"$GITHUB_STEP_SUMMARY"
  fi
fi
exit "$rc"
