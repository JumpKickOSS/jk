#!/usr/bin/env bash
# Assembles the Java pack (packs/java/lib, plugins/, describe.json, THIRD_PARTY_NOTICES.md)
# for CI's Java jobs and the release, from the Java tree in packs/java/jvm.
#
#   scripts/ci/java-pack.sh [--no-seed]
#
# --no-seed: the pack alone, without the tests' fixture packages. Making those runs what the fixtures
# and the shipped templates resolve, which the job a release's files come from never does.
#
# packs/java/assemble.sh builds that tree with the released jk that packs/java/build-jk.sha256
# pins, which packs/java/build-home.sh downloads into a private build home
# (JK_PACK_BUILD_HOME) and verifies; no installed jk is used. JK_PACK_HOST_TREE still names
# another tree, for a one-off build of other Java.
set -euo pipefail
case "${1:-}" in
"") seed=1 ;;
--no-seed) seed= ;;
*) echo "usage: java-pack.sh [--no-seed]" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/../.."
home="${JK_PACK_BUILD_HOME:-${RUNNER_TEMP:-/var/tmp}/jk-pack-build}"
mkdir -p "$home"
JK_PACK_BUILD_HOME="$home" packs/java/assemble.sh
go run ./packs/java/cmd/jk-pack-notices -pack packs/java -check
printf 'java-pack.sh: %s jars in packs/java/lib\n' "$(find packs/java/lib -name '*.jar' | wc -l)"
[ -n "$seed" ] || exit 0
# The Java tests' fixture packages into the same home's store, which the tests copy from
# (packs/java/test-seed.sh): on a fresh runner there is no ~/.m2 or jk store to copy from, and
# every Java test would skip. --templates: what the shipped templates resolve too, for this job's
# offline TestJavaNewEveryTemplate, which then fails on a package missing from a template the seed
# covers instead of skipping it. In CI the later steps of the job get the variables.
vars=$(packs/java/test-seed.sh "$home" --templates)
printf '%s\n' "$vars"
if [ -n "${GITHUB_ENV:-}" ]; then
  printf '%s\n' "$vars" >>"$GITHUB_ENV"
fi
