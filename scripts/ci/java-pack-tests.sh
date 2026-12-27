#!/usr/bin/env bash
# The Java pack's own JUnit suites, the default one, `integration`, `slow` and `tree` (the house rules that need code):
# every module of the Java tree in packs/java/jvm, built and tested by the released jk that
# packs/java/build-jk.sha256 pins, in the private build home that packs/java/build-home.sh makes
# (the one assemble.sh builds with). Exits non-zero when a test fails or the build does, after
# listing every failing test, not only the first few.
#
#   scripts/ci/java-pack-tests.sh [extra jk test flags, e.g. -m server/engine -S SomeTest]
#
#   JK_PACK_BUILD_HOME  the build home (default $RUNNER_TEMP/jk-pack-build, else
#                       /var/tmp/jk-pack-build); never the owner's ~/.jk
#   JK_PACK_TEST_LOG    jk's output (default <home>/java-pack-tests.log); every failure goes to
#                       the same name ending .results, whole messages to the one ending .failures
#
# No installed jk is used: ~/.jk/bin is taken out of PATH, and every variable jk, the JVM, Gradle
# and Maven read for a home points into the build home. The build home's daemon is stopped before
# the run and after it.
set -euo pipefail
cd "$(dirname "$0")/../.."
root=$(pwd)
home="${JK_PACK_BUILD_HOME:-${RUNNER_TEMP:-/var/tmp}/jk-pack-build}"
case "$home" in
/*) ;;
*) echo "java-pack-tests.sh: JK_PACK_BUILD_HOME must be absolute: $home" >&2; exit 2 ;;
esac
mkdir -p "$home"
PATH=$(printf '%s' "$PATH" | tr ':' '\n' | grep -v "^$HOME/\.jk" | paste -sd: -)
export PATH JK_FORGE_CLI=0
benv=$(packs/java/build-home.sh "$home")
jkhome=$(printf '%s\n' "$benv" | sed -n 's/^JK_HOME=//p')
case "$jkhome" in
"$home"/*) ;;
*) echo "java-pack-tests.sh: build home printed JK_HOME=$jkhome, not under $home" >&2; exit 2 ;;
esac
jk="$jkhome/bin/jk"
log="${JK_PACK_TEST_LOG:-$home/java-pack-tests.log}"
results="${log%.log}.results"
failures="${log%.log}.failures"
packs/java/build-home.sh "$home" --stop >/dev/null 2>&1 || true
trap 'packs/java/build-home.sh "$home" --stop >/dev/null 2>&1 || true' EXIT

# classes: the class of every failing test in $results, one line each. A line is
# "T <class>.<method>(<parameters>)", or "T <class>" for a failure of the class itself.
classes() {
  sed -n -e 's/^T \(.*\)\.[^.(]*(.*$/\1/p' -e t -e 's/^T //p' "$results"
}

# keep_failures: adds to $failures the whole messages and causes of the failures of the suite that
# just ran, without the frames (a @TempDir cleanup names the path it could not delete there), from
# the results the build keeps per member (target/<member>/test-results/results.jsonl) written since
# $failures.start. The next suite writes to the same files, so each suite's are read before it.
keep_failures() {
  find "$root/packs/java/jvm/target" -path '*/test-results/results.jsonl' -newer "$failures.start" -exec cat {} + 2>/dev/null | jq -r '
    select(.type == "test-case" or .type == "test-container") | .result
    | select(.message != null and .outcome != "passed" and .outcome != "skipped")
    | "  " + ((.test.container // .container) | join(".")) + (if .test then "." + .test.case else "" end),
      ((.message, .stack // "") | split("\n")
       | map(select(test("^\\s*(at |\\.\\.\\. [0-9]+ more|$)") | not)) | .[:12][] | "      " + .)
  ' >>"$failures" || true
}

# The pinned jk puts a class in quarantine on its own when it failed and then passed on a re-run
# often enough ([test] quarantine; its history is in the build home), by writing this file into
# the tree; a quarantined class's failures no longer fail a run. It is that tool's side effect,
# never committed: one left by an earlier run is removed before this one, so it hides nothing, and
# one this run writes is named with its classes and removed, so it is not an anonymous change to
# the working tree.
quarantine=packs/java/jvm/.jk/test/quarantine.toml
drop_quarantine() {
  [ -f "$root/$quarantine" ] || return 0
  if git -C "$root" ls-files --error-unmatch "$quarantine" >/dev/null 2>&1; then
    echo "java-pack-tests: $quarantine is committed; it is the pinned jk's own record and must not be"
    return 0
  fi
  echo "java-pack-tests: $1: $(sed -n 's/^name *= *"\(.*\)"/\1/p' "$root/$quarantine" | paste -sd' ' -); removed $quarantine, which that jk wrote (never committed)"
  rm -f "$root/$quarantine"
  rmdir "$root/packs/java/jvm/.jk/test" 2>/dev/null || true
}
drop_quarantine "an earlier run left classes in quarantine"

# The suites a whole run runs: the default one, `integration` and `slow`, and `tree`, the tests that
# scan every module's sources. A run told which tests to run runs only those.
suites=(default integration slow tree)
for a in "$@"; do [ "$a" = --rerun ] || suites=(default); done

uptime 2>/dev/null || true
: >"$log"
: >"$results"
: >"$failures"
rc=0
for suite in "${suites[@]}"; do
  start=$(date +%s)
  : >"$failures.start"
  code=0
  named=()
  [ "$suite" = default ] || named=(-s "$suite")
  # shellcheck disable=SC2086 # one VAR=value per word is wanted
  (cd "$root/packs/java/jvm" && env $benv "$jk" test -x -u ${named[@]+"${named[@]}"} "$@") >>"$log" 2>&1 || code=$?
  echo "java-pack-tests: $suite suite: $(($(date +%s) - start)) s wall, jk test rc=$code"
  [ "$code" -eq 0 ] || rc=$code
  # Every failure: jk's record of this run, read with the same environment (the record is keyed by
  # it), the failing tests counted per class.
  # shellcheck disable=SC2086
  (cd "$root/packs/java/jvm" && env $benv "$jk" results -A -u) >>"$results" 2>&1 || true
  keep_failures
done
rm -f "$failures.start"
uptime 2>/dev/null || true
grep -E '^(OK|FAIL) ' "$log" || tail -n 15 "$log"
drop_quarantine "the pinned jk quarantined flaky classes (each failed, then passed on a re-run, as often as [test] quarantine allows)"
failed=$(grep -c '^T ' "$results" || true)
if [ "$failed" -gt 0 ]; then
  echo "java-pack-tests: $failed failing tests (every one in $results)"
  classes | sort | uniq -c | sort -rn
  # Each failing test by name with the head of its failure (the message and where it failed),
  # so a CI log names them without the runner's files: the first 25 tests, 6 lines each.
  echo "failing tests:"
  awk '/^T / { n++; k = 0; if (n <= 25) print "  " substr($0, 3); next }
       /^  / && n > 0 && n <= 25 && k < 6 { k++; print "  " $0 }
       END { if (n > 25) print "  ... and " n - 25 " more" }' "$results"
  # What that summary cuts: the first 25 failures' whole messages and their causes.
  echo "failures in full (every one in $failures):"
  awk '/^  [^ ]/ { n++ } n <= 25' "$failures"
  [ "$rc" -ne 0 ] || rc=1
fi
exit "$rc"
