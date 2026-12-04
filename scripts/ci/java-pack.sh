#!/usr/bin/env bash
# Assembles the Java pack (packs/java/lib, plugins/, bin/, describe.json, THIRD_PARTY_NOTICES.md)
# for CI's Java jobs and the release, from the Java tree in packs/java/jvm.
#
#   scripts/ci/java-pack.sh
#
# packs/java/assemble.sh builds that tree with the released Java jk that packs/java/jvm/.jk/ci
# pins (version and SHA-256), which packs/java/build-home.sh downloads into a private build home
# (JK_PACK_BUILD_HOME) and verifies; no installed jk is used. JK_PACK_HOST_TREE still names
# another tree, for a one-off build of other Java.
set -euo pipefail
cd "$(dirname "$0")/../.."
home="${JK_PACK_BUILD_HOME:-${RUNNER_TEMP:-/var/tmp}/jk-pack-build}"
mkdir -p "$home"
JK_PACK_BUILD_HOME="$home" packs/java/assemble.sh
go run ./packs/java/cmd/jk-pack-notices -pack packs/java -check
printf 'java-pack.sh: %s jars in packs/java/lib\n' "$(find packs/java/lib -name '*.jar' | wc -l)"
# The Java tests' fixture packages into the same home's store, which the tests copy from
# (packs/java/test-seed.sh): on a fresh runner there is no ~/.m2 or jk store to copy from, and
# every Java test would skip. --templates: what the shipped templates resolve too, for this job's
# offline TestJavaNewEveryTemplate, which then fails on a package missing from a template the seed
# covers instead of skipping it. In CI the later steps of the job get the variables.
seed=$(packs/java/test-seed.sh "$home" --templates)
printf '%s\n' "$seed"
if [ -n "${GITHUB_ENV:-}" ]; then
  printf '%s\n' "$seed" >>"$GITHUB_ENV"
fi
