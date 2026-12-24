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
#   scripts/ci/e2e.sh [--slow] [--part i/n] [extra go test flags, but -run with --part]
#
# --part runs one of n parts, for CI's jobs side by side: every n-th name of the sorted list go test
# -list gives, so each test is in exactly one part and a new one needs no pattern. The walls are
# measured in part 1.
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
part=1 parts=1
if [ "${1:-}" = --part ]; then
  if ! [[ "${2:-}" =~ ^([1-9][0-9]*)/([1-9][0-9]*)$ ]] || [ "${BASH_REMATCH[1]}" -gt "${BASH_REMATCH[2]}" ]; then
    echo "e2e: --part takes i/n, not '${2:-}'" >&2
    exit 2
  fi
  part=${BASH_REMATCH[1]} parts=${BASH_REMATCH[2]}
  shift 2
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
select=()
if [ "$parts" -gt 1 ]; then
  # tr: go test on Windows ends its lines in CR LF.
  names=$(TMPDIR="$scratch" go test ${tags[@]+"${tags[@]}"} -list . ./e2e ./packs/java/... | tr -d '\r' |
    grep -E '^(Test|Example|Fuzz)' | LC_ALL=C sort -u |
    awk -v i="$part" -v n="$parts" 'NR % n == i % n { printf "%s%s", sep, $0; sep = "|"; c++ }
      END { if (!c) exit 1 }') || { echo "e2e: no tests to divide" >&2; exit 1; }
  echo "e2e: part $part of $parts: $(tr '|' '\n' <<<"$names" | grep -c .) tests"
  select=(-run "^($names)\$")
fi
if [ "$part" = 1 ]; then
  TMPDIR="$scratch" JK_E2E_METRICS="$metrics" JK_E2E_PERF=1 go test ${tags[@]+"${tags[@]}"} ./e2e -run '^TestWall' -count=1 -v -timeout 20m || rc=$?
fi
start=$(date +%s)
TMPDIR="$scratch" JK_E2E_METRICS="$metrics" go test ${tags[@]+"${tags[@]}"} ./e2e ./packs/java/... -timeout 40m ${select[@]+"${select[@]}"} "$@" || rc=$?
echo "e2e: $(( $(date +%s) - start )) s wall"
uptime 2>/dev/null || true

if [ -s "$metrics" ]; then
  go run ./e2e/perfgate -required=false "$metrics" || rc=$?
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
    { echo "### Performance"; go run ./e2e/perfgate -required=false "$metrics" || true; } >>"$GITHUB_STEP_SUMMARY"
  fi
fi
exit "$rc"
