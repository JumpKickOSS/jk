#!/usr/bin/env bash
# The unit packages (every package but the end-to-end one) in full: without -short and without the
# race detector, so the tests that -short skips run (whole-tree graph answers, the syntactic tier's
# recall on this repository, the long overlay and mapped-base runs, the real package CAS). CI's
# daily units job and the merge gate's batch tier run it; checks.sh runs the same packages under
# -race -short on every push. The Java pack's Go tests (packs/java) are left out: they need the
# assembled pack and the packages of packs/java/test-seed.sh, and the gate's suites stage and CI's
# java-e2e jobs run them with both.
#
#   scripts/ci/units.sh [extra go test flags]
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2

pkgs=$(go list ./... | grep -vE '/(e2e|packs/java)$') || { echo "units: go list failed" >&2; exit 2; }
start=$(date +%s)
rc=0
# shellcheck disable=SC2086 # one package per word is wanted
go test -count=1 -timeout 30m "$@" $pkgs || rc=$?
echo "units: rc=$rc, $(($(date +%s) - start)) s wall"
exit "$rc"
