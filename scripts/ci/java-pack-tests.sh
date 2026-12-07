#!/usr/bin/env bash
# The Java pack's own JUnit suite: every module of the Java tree in packs/java/jvm, built and tested
# by the released Java jk that packs/java/jvm/.jk/ci pins, in the private build home that
# packs/java/build-home.sh makes (the one assemble.sh builds with). Exits non-zero when a test
# fails or the build does, after listing every failing test, not only the first few.
#
#   scripts/ci/java-pack-tests.sh [extra jk test flags, e.g. -m server/engine -S SomeTest]
#
#   JK_PACK_BUILD_HOME  the build home (default $RUNNER_TEMP/jk-pack-build, else
#                       /var/tmp/jk-pack-build); never the owner's ~/.jk
#   JK_PACK_TEST_LOG    jk's output (default <home>/java-pack-tests.log); every failure goes to
#                       the same name ending .results
#
# No installed jk is used: ~/.jk/bin is taken out of PATH, and every variable jk, the JVM, Gradle
# and Maven read for a home points into the build home. The build home's engine is stopped before
# the run (so the memory peak printed is this run's) and after it.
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
packs/java/build-home.sh "$home" --stop >/dev/null 2>&1 || true
trap 'packs/java/build-home.sh "$home" --stop >/dev/null 2>&1 || true' EXIT

# The engine's memory high-water mark: on Linux under systemd the engine runs in a scope of its
# own (its workers and test JVMs below it), which the client that starts it is not part of.
engine_peak() {
  local f pid cg
  for f in "$jkhome"/state/engine/*.pid; do
    [ -f "$f" ] || continue
    pid=$(tr -dc 0-9 <"$f")
    [ -n "$pid" ] && [ -r "/proc/$pid/cgroup" ] || continue
    cg=$(sed -n 's/^0:://p' "/proc/$pid/cgroup")
    cg=/sys/fs/cgroup${cg%/engine}
    if [ -r "$cg/memory.peak" ]; then
      echo "$(($(cat "$cg/memory.peak") / 1048576)) MiB (cgroup ${cg##*/})"
      return
    fi
  done
  echo "unknown (no engine cgroup with memory.peak)"
}

uptime 2>/dev/null || true
start=$(date +%s)
rc=0
# shellcheck disable=SC2086 # one VAR=value per word is wanted
(cd "$root/packs/java/jvm" && env $benv "$jk" test -c -x -u "$@") >"$log" 2>&1 || rc=$?
echo "java-pack-tests: $(($(date +%s) - start)) s wall, jk test rc=$rc, engine memory peak $(engine_peak)"
uptime 2>/dev/null || true
grep -E '^(OK|FAIL) ' "$log" || tail -n 15 "$log"
# Every failure: jk's record of this run, read with the same environment (the record is keyed by
# it), the failing tests counted per class.
# shellcheck disable=SC2086
(cd "$root/packs/java/jvm" && env $benv "$jk" results -A -u) >"$results" 2>&1 || true
failed=$(grep -c '^T ' "$results" || true)
if [ "$failed" -gt 0 ]; then
  echo "java-pack-tests: $failed failing tests (every one in $results)"
  sed -n 's/^T \([^#]*\)#.*/\1/p' "$results" | sort | uniq -c | sort -rn
  # Each failing test by name with the head of its failure (the message and where it failed),
  # so a CI log names them without the runner's files: the first 25 tests, 6 lines each.
  echo "failing tests:"
  awk '/^T / { n++; k = 0; if (n <= 25) print "  " substr($0, 3); next }
       /^  / && n > 0 && n <= 25 && k < 6 { k++; print "  " $0 }
       END { if (n > 25) print "  ... and " n - 25 " more" }' "$results"
  [ "$rc" -ne 0 ] || rc=1
fi
exit "$rc"
