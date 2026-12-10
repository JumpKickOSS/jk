#!/usr/bin/env bash
# The merge gate's stages a change needs, by the paths it touches. The merge tier
# (scripts/ci/gate.sh) runs only these unless --all; the batch tier always runs every stage, and is
# what makes this safe: a path the map below does not name needs every stage, and so does a change
# to the gate itself.
#
#   scripts/ci/affected.sh <base>..<tip>     the files that differ between the two commits
#   scripts/ci/affected.sh --files           the file names on stdin, one per line
#
# One line per stage needed, in the gate's order: the stage, a tab, and the first path that needs
# it. Nothing at all when nothing is needed (an empty change needs every stage: there is nothing to
# tell from it).
#
# The map, first match wins:
#   docs/**, a *.md at the top          checks (its unit tests replay from Go's test cache but for
#                                       those that read the changed file, CHANGELOG.md's version
#                                       test among them; the tracked-paths and notices checks)
#   web/**                              checks windows (the dashboard's node suites; the packages that
#                                       embed it: web, internal/httpapi, internal/front)
#   packs/java/jvm/**                   assemble guard checks suites longtmp selfhost packtests
#   packs/java/javatest/*.go            assemble checks suites longtmp windows (as below, and its
#                                       tests run on Windows)
#   packs/java/**/*.go                  assemble checks suites longtmp (the pack's Go tests and the
#                                       Java e2e tests)
#   packs/java/**/*.md                  checks (its documents)
#   internal/**, cmd/**, protocol/**,
#   packs/{node,sql,maven}/**           assemble checks suites longtmp windows selfhost (the unit
#                                       packages replay from Go's test cache but for those the change
#                                       reaches; every e2e test, the self-host build through jkd)
#   e2e/**                              assemble checks suites longtmp selfhost
#   install.sh, install.ps1             checks suites windows (the installers' tests are e2e)
#   scripts/ci/remote-windows.*         checks windows
#   scripts/ci/sandbox.sh,
#   scripts/ci/expected-skips.txt       checks suites longtmp
#   scripts/ci/java-pack-tests.sh       checks packtests
#   scripts/ci/gate.sh, affected.sh     everything (the gate itself)
#   scripts/**, .github/**              checks (shellcheck, the release scripts' fixture tests, this
#                                       map's table test)
#   anything else (go.mod, go.sum, packs/java's other files, a new top-level directory)  everything
# A change that needs suites, longtmp, selfhost, guard or packtests also needs assemble: they run
# against the pack built from this tree.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2

stages=(assemble guard checks suites longtmp windows selfhost packtests)
# why_<stage> holds the first path that needs <stage> (no associative arrays: macOS' bash is 3.2).
need() {
  local s v
  for s in "$@"; do
    v=why_$s
    [ -n "${!v:-}" ] || printf -v "$v" '%s' "$path"
  done
}
why() { local v=why_$1; printf '%s' "${!v:-}"; }

case "${1:-}" in
--files) files=$(cat) ;;
*..*) files=$(git diff --name-only --no-renames "$1") || { echo "affected: git diff $1 failed" >&2; exit 2; } ;;
*) echo "usage: affected.sh <base>..<tip> | --files" >&2; exit 2 ;;
esac

path=""
if [ -z "$files" ]; then
  path="(no changed file)"
  need "${stages[@]}"
fi
while IFS= read -r path; do
  [ -n "$path" ] || continue
  if [[ $path == docs/* || ($path == *.md && $path != */*) ]]; then
    need checks
    continue
  fi
  case "$path" in
  web/*) need checks windows ;;
  packs/java/jvm/*) need assemble guard checks suites longtmp selfhost packtests ;;
  packs/java/javatest/*.go) need assemble checks suites longtmp windows ;;
  packs/java/*.go) need assemble checks suites longtmp ;;
  packs/java/*.md) need checks ;;
  internal/* | cmd/* | protocol/* | packs/node/* | packs/sql/* | packs/maven/*) need assemble checks suites longtmp windows selfhost ;;
  e2e/*) need assemble checks suites longtmp selfhost ;;
  install.sh | install.ps1) need checks suites windows ;;
  scripts/ci/remote-windows.*) need checks windows ;;
  scripts/ci/sandbox.sh | scripts/ci/expected-skips.txt) need checks suites longtmp ;;
  scripts/ci/java-pack-tests.sh) need checks packtests ;;
  scripts/ci/gate.sh | scripts/ci/affected.sh) need "${stages[@]}" ;;
  scripts/* | .github/*) need checks ;;
  *) need "${stages[@]}" ;;
  esac
done <<<"$files"

for s in suites longtmp selfhost guard packtests; do
  if [ -n "$(why "$s")" ] && [ -z "$(why assemble)" ]; then
    path="(the pack, for $s)"
    need assemble
  fi
done
for s in "${stages[@]}"; do
  [ -z "$(why "$s")" ] || printf '%s\t%s\n' "$s" "$(why "$s")"
done
