#!/usr/bin/env bash
# The merge gate: every check a branch passes before it lands on main, the same on a workstation and
# in CI (ci.yml runs single stages of it). Each stage's exit status and wall time are printed, its
# output goes to a log of its own, and the script fails when any stage failed (every selected stage
# still runs).
#
#   scripts/ci/gate.sh [stage...]       default: every stage, in this order
#
#   assemble   packs/java/assemble.sh: the Java pack from packs/java/jvm, built by the released
#              Java jk that packs/java/jvm/.jk/ci pins, in the private build home
#   guard      that jk's `jk guard` over packs/java/jvm (house rules, KeyContract tokens, size
#              caps, formatting), its engine stopped first and given time to exit; under CI=true
#              an unformatted file fails it, on a workstation the guard formats the file and the
#              stage fails because packs/java/jvm changed
#   checks     scripts/ci/checks.sh (gofmt, vet, race tests, notices, shellcheck)
#   suites     go test ./e2e ./packs/java/... (the Go suites, with the assembled pack)
#   selfhost   TestSelfHostJavaTree: jk's Java tree built through jkd (network on)
#   packtests  scripts/ci/java-pack-tests.sh: the pack's own Java suite, in the build home
#
# The variables (each optional):
#   JK_PACK_BUILD_HOME       the private build home (default $RUNNER_TEMP/jk-pack-build, else
#                            /var/tmp/jk-pack-build, the one java-pack.sh and java-pack-tests.sh
#                            use); never the owner's ~/.jk (packs/java/build-home.sh refuses it).
#                            Keep it short and outside any git checkout: the pack's own tests make
#                            Unix sockets under it (a 55-character path broke 20 of them) and some
#                            assert that their temp directory is in no repository
#   JK_GATE_LOGS             where each stage's log goes (default <repo>/target/gate/logs)
#   JK_GATE_TMP              TMPDIR for the Go suites (default $RUNNER_TEMP/jk-gate-tmp, else
#                            /var/tmp/jk-gate-tmp: socket paths under it must stay short)
#   JK_GATE_GUARD_WAIT       seconds between stopping the build home's engine and the guard
#                            (default 20)
#   JK_GATE_SELFHOST_LOCK    a file the self-host stage holds with flock (a machine that runs
#                            several gates sets one); unset, no lock
#   JK_GATE_SEED_SUITES=1    the Go suites copy the fixtures' packages from the build home's store
#                            and what the shipped templates resolve (packs/java/test-seed.sh
#                            --templates), for a machine with no ~/.m2 and jk store
#                            (a fresh CI runner); otherwise they run with the real HOME and no
#                            JK_HOME, JK_STORE_DIR or JK_M2_LOCAL, and each test makes its own
#                            private home seeded read-only from the account's stores
#   JK_GATE_PACKTESTS_FLAGS  extra `jk test` flags for packtests, e.g. --rerun (results of unchanged
#                            modules are otherwise replayed from the build home's cache)
#   JK_WORKER_BUDGET_MB      passed on to the pinned jk's engine: the memory its workers and test
#                            JVMs may lease (default: what the host or its cgroup has)
#
# No installed jk is ever run: ~/.jk/bin is taken out of PATH and every jk is called by its path
# in the build home. JK_FORGE_CLI=0 throughout.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
root=$(pwd)

home="${JK_PACK_BUILD_HOME:-${RUNNER_TEMP:-/var/tmp}/jk-pack-build}"
logs="${JK_GATE_LOGS:-$root/target/gate/logs}"
gotmp="${JK_GATE_TMP:-${RUNNER_TEMP:-/var/tmp}/jk-gate-tmp}"
wait_s="${JK_GATE_GUARD_WAIT:-20}"
for d in "$home" "$logs" "$gotmp"; do
  case "$d" in
  /*) ;;
  *) echo "gate.sh: $d must be an absolute path" >&2; exit 2 ;;
  esac
done
case "$home" in
"$HOME" | "$HOME"/.jk* | "$HOME"/.m2* | "$HOME"/.gradle*) echo "gate.sh: $home is the owner's home" >&2; exit 2 ;;
"$root" | "$root"/*) echo "gate.sh: the build home $home is inside the checkout; the pack's tests need it outside any repository" >&2; exit 2 ;;
esac
mkdir -p "$home" "$logs" "$gotmp"
export JK_PACK_BUILD_HOME="$home" JK_FORGE_CLI=0
PATH=$(printf '%s' "$PATH" | tr ':' '\n' | grep -v "^$HOME/\.jk" | paste -sd: -)
export PATH
# A jk home inherited from the caller would reach the Go suites (and through them every daemon
# they start); the suites make their own.
unset JK_HOME JK_STORE_DIR JK_M2_LOCAL

all=(assemble guard checks suites selfhost packtests)
stages=("$@")
[ ${#stages[@]} -gt 0 ] || stages=("${all[@]}")
for s in "${stages[@]}"; do
  case " ${all[*]} " in
  *" $s "*) ;;
  *) echo "gate.sh: unknown stage $s (stages: ${all[*]})" >&2; exit 2 ;;
  esac
done

load() { cut -d' ' -f1-3 /proc/loadavg 2>/dev/null || uptime 2>/dev/null || true; }
stop_engine() { packs/java/build-home.sh "$home" --stop >/dev/null 2>&1 || true; }

# The build home's engine's memory high-water mark: under systemd the engine runs in a scope of
# its own with its workers and test JVMs below it. Read before the engine is stopped.
engine_peak() {
  local f pid cg
  for f in "$home"/jkhome/state/engine/*.pid; do
    [ -f "$f" ] || continue
    pid=$(tr -dc 0-9 <"$f")
    [ -n "$pid" ] && [ -r "/proc/$pid/cgroup" ] || continue
    cg=$(sed -n 's/^0:://p' "/proc/$pid/cgroup")
    cg=/sys/fs/cgroup${cg%/engine}
    if [ -r "$cg/memory.peak" ]; then
      echo "$(($(cat "$cg/memory.peak") / 1048576)) MiB"
      return
    fi
  done
  echo "unknown"
}

stage_assemble() { packs/java/assemble.sh; }

stage_guard() {
  local benv jkbin before after rc=0
  benv=$(packs/java/build-home.sh "$home") || return 1
  jkbin=$(printf '%s\n' "$benv" | sed -n 's/^JK_HOME=//p')/bin/jk
  [ -x "$jkbin" ] || { echo "no pinned jk at $jkbin"; return 1; }
  # A fresh engine: one left from an earlier stage holds memory and its own view of the tree.
  stop_engine
  sleep "$wait_s"
  before=$(git status --porcelain -- packs/java/jvm)
  # shellcheck disable=SC2086 # one VAR=value per word is wanted
  (cd packs/java/jvm && env $benv "$jkbin" guard) || rc=$?
  echo "guard: engine memory peak $(engine_peak)"
  stop_engine
  after=$(git status --porcelain -- packs/java/jvm)
  if [ "$before" != "$after" ]; then
    echo "guard: packs/java/jvm changed under the guard (formatting): commit what it wrote"
    git status --short -- packs/java/jvm
    [ "$rc" -ne 0 ] || rc=1
  fi
  return "$rc"
}

stage_checks() { scripts/ci/checks.sh; }

# The Go suites' environment: TMPDIR, and the seed's JK_HOME etc. only when asked for.
suite_env() {
  printf 'TMPDIR=%s\n' "$gotmp"
  if [ "${JK_GATE_SEED_SUITES:-}" = 1 ]; then
    packs/java/test-seed.sh "$home" --templates
  fi
}

stage_suites() {
  local senv
  senv=$(suite_env) || return 1
  # shellcheck disable=SC2086
  env $senv go test -count=1 -timeout 40m ./e2e ./packs/java/...
}

stage_selfhost() {
  local senv lock=()
  senv=$(suite_env) || return 1
  if [ -n "${JK_GATE_SELFHOST_LOCK:-}" ]; then lock=(flock "$JK_GATE_SELFHOST_LOCK"); fi
  # shellcheck disable=SC2086
  env $senv JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 "${lock[@]}" \
    go test ./e2e -count=1 -run 'TestSelfHostJavaTree$' -v -timeout 40m
}

stage_packtests() {
  # shellcheck disable=SC2086 # one flag per word is wanted
  JK_PACK_TEST_LOG="$logs/packtests-jk.log" scripts/ci/java-pack-tests.sh ${JK_GATE_PACKTESTS_FLAGS:-}
}

tree_before=$(git status --porcelain)
echo "gate: tip $(git rev-parse --short HEAD), load $(load), $(date +%T), stages: ${stages[*]}"
echo "gate: build home $home, logs $logs"
failed=()
for s in "${stages[@]}"; do
  start=$(date +%s)
  rc=0
  "stage_$s" >"$logs/$s.log" 2>&1 </dev/null || rc=$?
  extra=$(grep -hE '^(guard|java-pack-tests): ' "$logs/$s.log" | tr '\n' ' ')
  printf 'gate: %-9s rc=%d %4d s load %s %s\n' "$s" "$rc" "$(($(date +%s) - start))" "$(load)" "$extra"
  if [ "$rc" -ne 0 ]; then
    failed+=("$s")
    # The log's tail, long enough to hold every failing test the pack suite names
    # (java-pack-tests.sh), so a CI log names them without the runner's files.
    n=$(sed -n '/^java-pack-tests: [0-9]* failing tests/,$p' "$logs/$s.log" | wc -l)
    tail -n "$((n > 30 ? n : 30))" "$logs/$s.log" | sed "s/^/  $s| /"
  fi
done
stop_engine
tree_after=$(git status --porcelain)
if [ "$tree_before" != "$tree_after" ]; then
  echo "gate: the gate changed the working tree:"
  git status --short | head -20
  failed+=(tree)
fi
if [ ${#failed[@]} -gt 0 ]; then
  echo "gate: FAILED: ${failed[*]} (logs in $logs)"
  exit 1
fi
echo "gate: all passed, $(date +%T)"
