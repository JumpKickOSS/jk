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
#   web/**                              assemble web checks longtmp windows browser (the dashboard's
#                                       build and tests; the packages that embed it: web,
#                                       internal/httpapi, internal/front, and through the daemon
#                                       cmd/jk, which longtmp tests; the page in a real browser)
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
#   e2e/{jvmtree,perfgate}/**           assemble checks suites longtmp windows selfhost (as below, and
#                                       their unit tests run on Windows)
#   e2e/browser_test.go,
#   scripts/ci/browser.sh               assemble web checks browser (no other stage builds the test)
#   e2e/**                              assemble checks suites longtmp selfhost
#   install.sh, install.ps1             checks suites windows (the installers' tests are e2e)
#   scripts/ci/remote-windows.*         checks windows
#   scripts/ci/sandbox.sh,
#   scripts/ci/expected-skips.txt       checks suites longtmp
#   scripts/ci/java-pack-tests.sh       checks packtests
#   scripts/ci/web.sh, jk.toml,
#   jk-lock.toml                        web checks (the root workspace, which builds the dashboard)
#   scripts/ci/gate.sh, affected.sh,
#   run-tmp.sh                          everything (the gate itself)
#   scripts/**, .github/**              checks (shellcheck, the release scripts' fixture tests, this
#                                       map's table test)
#   anything else (go.mod, go.sum, packs/java's other files, a new top-level directory)  everything
# A change that needs suites, longtmp, selfhost, guard, packtests or perf also needs assemble: they
# run against the pack built from this tree.
#
# perf (scripts/ci/selfhost-perf.sh: the self-host walls and peaks held to e2e/perf-budgets.toml;
# the gate runs it in place of selfhost, whose legs it runs too) is also needed by a change to the
# product code on the self-host build's hot path, matched before the map above. What the timed
# steps run, from a jk command to the compiled classes:
#   cmd/jk, internal/daemoncmd           the client every step starts, the daemon
#   internal/rpc, internal/transport     the socket between them, and the pack host's wire
#   internal/daemon                      sessions, the job and its events
#   internal/pipeline, internal/workspace  the workspace, members and plan, the plan cache (no-op)
#   internal/pack, internal/sched, internal/proc   the plan to actions, scheduling, host processes,
#                                        leases and admission
#   internal/action, internal/cas, internal/fstamp   action keys, the action cache and store, the
#                                        file stamps every key and no-op reads
#   internal/journal                     the build record each step writes
#   packs/java/jvm: server/{pack-host,engine,io,resolver}, shared/{host,core,wire,toolchain-jdk},
#     plugins/java-compiler (their src/main), and the tree's jk.toml and jk-lock.toml
#                                        the pack host and the workers that compile, and the
#                                        tree the run builds
# Tests and testdata there do not (they change no build's speed); the graph, the dashboard, MCP,
# the other packs and the rest of internal/ are off the timed steps' path and wait for the batch
# tier.
#
# browser (scripts/ci/browser.sh) is also needed, with the web stage that builds the page it opens,
# by a change to what the page is answered from: internal/{front,httpapi,daemon,pipeline,journal} and
# protocol/, but for their tests.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2

stages=(assemble web guard checks suites longtmp windows selfhost packtests browser perf)
# why_<stage> holds the first path that needs <stage> (no associative arrays: macOS' bash is 3.2).
need() {
  local s v
  for s in "$@"; do
    v=why_$s
    [ -n "${!v:-}" ] || printf -v "$v" '%s' "$path"
  done
}
why() { local v=why_$1; printf '%s' "${!v:-}"; }

# hot <path>: whether the path is product code on the self-host build's hot path (the list above).
hot() {
  case "$1" in
  */testdata/* | *_test.go | packs/java/jvm/*/src/test/*) return 1 ;;
  cmd/jk/* | internal/daemoncmd/* | internal/rpc/* | internal/transport/* | internal/daemon/* | internal/pipeline/* | \
    internal/workspace/* | internal/pack/* | internal/sched/* | internal/proc/* | internal/action/* | \
    internal/cas/* | internal/fstamp/* | internal/journal/*) [[ $1 == *.go ]] ;;
  packs/java/jvm/server/pack-host/src/main/* | packs/java/jvm/server/engine/src/main/* | \
    packs/java/jvm/server/io/src/main/* | packs/java/jvm/server/resolver/src/main/* | \
    packs/java/jvm/shared/host/src/main/* | packs/java/jvm/shared/core/src/main/* | \
    packs/java/jvm/shared/wire/src/main/* | packs/java/jvm/shared/toolchain-jdk/src/main/* | \
    packs/java/jvm/plugins/java-compiler/src/main/* | packs/java/jvm/jk.toml | packs/java/jvm/jk-lock.toml) return 0 ;;
  *) return 1 ;;
  esac
}

# answers <path>: the file is part of what answers the dashboard's page.
answers() {
  case "$1" in
  */testdata/* | *_test.go) return 1 ;;
  internal/front/* | internal/httpapi/* | internal/daemon/* | internal/pipeline/* | internal/journal/* | protocol/*) [[ $1 == *.go ]] ;;
  *) return 1 ;;
  esac
}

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
  if hot "$path"; then need perf; fi
  if answers "$path"; then need web browser; fi
  if [[ $path == docs/* || ($path == *.md && $path != */*) ]]; then
    need checks
    continue
  fi
  case "$path" in
  web/*) need assemble web checks longtmp windows browser ;;
  e2e/browser_test.go | scripts/ci/browser.sh) need assemble web checks browser ;;
  packs/java/jvm/*) need assemble guard checks suites longtmp selfhost packtests ;;
  packs/java/javatest/*.go) need assemble checks suites longtmp windows ;;
  packs/java/*.go) need assemble checks suites longtmp ;;
  packs/java/*.md) need checks ;;
  internal/* | cmd/* | protocol/* | packs/node/* | packs/sql/* | packs/maven/*) need assemble checks suites longtmp windows selfhost ;;
  e2e/jvmtree/* | e2e/perfgate/*) need assemble checks suites longtmp windows selfhost ;;
  e2e/*) need assemble checks suites longtmp selfhost ;;
  install.sh | install.ps1) need checks suites windows ;;
  scripts/ci/remote-windows.*) need checks windows ;;
  scripts/ci/sandbox.sh | scripts/ci/expected-skips.txt) need checks suites longtmp ;;
  scripts/ci/java-pack-tests.sh) need checks packtests ;;
  scripts/ci/web.sh | jk.toml | jk-lock.toml) need web checks ;;
  scripts/ci/gate.sh | scripts/ci/affected.sh | scripts/ci/run-tmp.sh) need "${stages[@]}" ;;
  scripts/* | .github/*) need checks ;;
  *) need "${stages[@]}" ;;
  esac
done <<<"$files"

for s in suites longtmp selfhost guard packtests browser perf; do
  if [ -n "$(why "$s")" ] && [ -z "$(why assemble)" ]; then
    path="(the pack, for $s)"
    need assemble
  fi
done
for s in "${stages[@]}"; do
  [ -z "$(why "$s")" ] || printf '%s\t%s\n' "$s" "$(why "$s")"
done
