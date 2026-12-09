#!/usr/bin/env bash
# The merge gate: every check a branch passes before it lands on main, the same on a workstation and
# in CI (ci.yml runs single stages of it). It refuses a tree with an unfinished rebase, merge or
# cherry-pick or a conflict marker. Each stage's exit status and wall time are printed on one line
# as it ends, its output goes to a log of its own, the failing tests are listed, and the script
# fails when any stage failed (every selected stage still runs).
#
#   scripts/ci/gate.sh [--tier merge|batch] [stage...]     default: the tier's stages
#
# Two tiers. merge (the default) is what every merge passes: assemble, guard, checks, suites,
# longtmp, windows (its unit lane), selfhost, packtests. batch runs once per batch of merges and
# before a release, on a quiet machine (nothing else building): assemble, guard, checks, units,
# suites with -tags slow (this repository built and graphed by jk, the release shipped with the
# Java pack), longtmp, windows (its unit and end-to-end lanes), packtests with --rerun (every test
# runs, none replayed from the build home's cache), and perf in place of selfhost. Stages named on the command line run in the tier's way (gate.sh --tier batch
# suites: the suites with -tags slow). CI's daily run is the nightly tier, in ci.yml's own jobs.
#
# The stages run in three phases: assemble; then five lanes side by side (guard, checks then
# units, suites, longtmp, windows); then packtests, selfhost and perf, each alone. The pack's Java suite
# holds tests with their own time limits, which the suites' JVMs beside them ran out; selfhost
# builds the whole Java tree, and beside the suites took 237 s for its 51 s and held them back by
# 100 s. Only perf measures anything: the self-host walls and memory, judged against
# e2e/perf-budgets.toml, want a quiet machine.
#
#   assemble   packs/java/assemble.sh: the Java pack from packs/java/jvm, built by the released
#              Java jk that packs/java/jvm/.jk/ci pins, in the private build home
#   guard      that jk's `jk guard` over packs/java/jvm (house rules, KeyContract tokens, size
#              caps, formatting), its engine stopped first; under CI=true an unformatted file fails
#              it, on a workstation the guard formats the file and the stage fails because
#              packs/java/jvm changed
#   checks     scripts/ci/checks.sh (gofmt, vet, race tests but e2e, notices, shellcheck, node)
#   units      scripts/ci/units.sh: the same packages without -short and without the race detector
#   suites     go test ./e2e ./packs/java/... (the Go suites, with the assembled pack), in the
#              environment a CI runner has: PATH only the Go and JDK directories and /usr/bin:/bin,
#              no coding agent's variables, no JK_AGENT or JK_AGENTS
#   longtmp    the tests about temp-path length (cmd/jk, internal/tui, the e2e output goldens)
#              under a long TMPDIR, as on a hosted runner, in the same environment as suites
#   windows    scripts/ci/remote-windows.sh: the packages with Windows code (and, in the batch tier,
#              the end-to-end tests), cross-built here and run on a Windows machine over ssh
#              (JK_REMOTE_WINDOWS); without one it is skipped, and the summary says so
#   selfhost   TestSelfHostJavaTree's correctness legs: jk's Java tree built through jkd (network
#              on), a no-op from the plan cache, a body edit compiling one member, an ABI edit
#              compiling its dependents
#   packtests  scripts/ci/java-pack-tests.sh: the pack's own Java suite, in the build home
#   perf       scripts/ci/selfhost-perf.sh: TestSelfHostJavaTree in its performance mode (the
#              correctness legs and the timed ones), every step judged by e2e/perfgate, naming the
#              commits since the last passing run; it measures a commit, so the tree must be clean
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
#                            /var/tmp/jk-gate-tmp: socket paths under it must stay short; longtmp
#                            makes its long one under it)
#   JK_GATE_SELFHOST_LOCK    a file the self-host stage holds with flock (a machine that runs
#                            several gates sets one); unset, no lock
#   JK_GATE_SEED_SUITES=1    the Go suites copy the fixtures' packages from the build home's store
#                            and what the shipped templates resolve (packs/java/test-seed.sh
#                            --templates, run once before the lanes start), for a machine with no
#                            ~/.m2 and jk store (a fresh CI runner); otherwise they run with the
#                            real HOME and no JK_HOME, JK_STORE_DIR or JK_M2_LOCAL, and each test
#                            makes its own private home seeded read-only from the account's stores
#   JK_E2E_MAVEN_HOME        the Maven the Maven tests drive; default the one `mvn` on the
#                            caller's PATH resolves to (the suites' PATH holds no Maven).
#                            JK_E2E_MAVEN_REPO, a seeded Maven repository, is passed on as it is
#   JK_GATE_PACKTESTS_FLAGS  extra `jk test` flags for packtests, e.g. --rerun (results of unchanged
#                            modules are otherwise replayed from the build home's cache; the batch
#                            tier's default is --rerun)
#   JK_SELFHOST_PERF_DIR, JK_PERF_SCALE   passed on to selfhost-perf.sh (perf)
#   JK_REMOTE_WINDOWS, JK_REMOTE_WINDOWS_SSH   the Windows machine's ssh destination and more ssh
#                            options, passed on to remote-windows.sh (windows)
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

tier=merge
if [ "${1:-}" = --tier ]; then
  tier=${2:-}
  shift 2 || shift
fi
all=(assemble guard checks units suites longtmp windows selfhost packtests perf)
case "$tier" in
merge) tier_stages=(assemble guard checks suites longtmp windows selfhost packtests) ;;
batch) tier_stages=(assemble guard checks units suites longtmp windows packtests perf) ;;
*) echo "gate.sh: unknown tier '$tier' (tiers: merge batch)" >&2; exit 2 ;;
esac
stages=("$@")
[ ${#stages[@]} -gt 0 ] || stages=("${tier_stages[@]}")
for s in "${stages[@]}"; do
  case " ${all[*]} " in
  *" $s "*) ;;
  *) echo "gate.sh: unknown stage $s (stages: ${all[*]})" >&2; exit 2 ;;
  esac
done
selected() { case " ${stages[*]} " in *" $1 "*) return 0 ;; esac; return 1; }

# A tree in the middle of a rebase, merge or cherry-pick, or holding a conflict marker, is not the
# branch that would land.
unfinished=""
for f in rebase-merge rebase-apply MERGE_HEAD CHERRY_PICK_HEAD REVERT_HEAD; do
  [ -e "$(git rev-parse --git-path "$f")" ] && unfinished="$unfinished $f"
done
unmerged=$(git diff --name-only --diff-filter=U)
markers=$(git grep -lE '^(<{7}|>{7}) ' -- . || true)
if [ -n "$unfinished$unmerged$markers" ]; then
  echo "gate: REFUSED: an unfinished rebase, merge or conflict:${unfinished}" >&2
  [ -z "$unmerged" ] || printf '%s\n' "$unmerged" | sed 's/^/  unmerged: /' >&2
  [ -z "$markers" ] || printf '%s\n' "$markers" | sed 's/^/  conflict marker in: /' >&2
  exit 2
fi

mkdir -p "$home" "$logs" "$gotmp"
export JK_PACK_BUILD_HOME="$home" JK_FORGE_CLI=0
# The Maven the Maven tests drive, found before PATH is narrowed for the suites.
if [ -z "${JK_E2E_MAVEN_HOME:-}" ] && mvn=$(command -v mvn 2>/dev/null); then
  JK_E2E_MAVEN_HOME=$(dirname "$(dirname "$(readlink -f "$mvn" 2>/dev/null || echo "$mvn")")")
  export JK_E2E_MAVEN_HOME
fi
PATH=$(printf '%s' "$PATH" | tr ':' '\n' | grep -v "^$HOME/\.jk" | paste -sd: -)
export PATH
# A jk home inherited from the caller would reach the Go suites (and through them every daemon
# they start); the suites make their own.
unset JK_HOME JK_STORE_DIR JK_M2_LOCAL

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
  # build-home.sh --stop returns once it has exited.
  stop_engine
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

stage_units() { scripts/ci/units.sh; }

# The seed's variables (JK_GATE_SEED_SUITES=1), made once before the lanes start: test-seed.sh
# builds in the build home, whose engine the guard lane then uses.
seedenv="$logs/seed.env"
: >"$seedenv"
make_seed() {
  packs/java/test-seed.sh "$home" --templates >"$seedenv.new" || return 1
  mv "$seedenv.new" "$seedenv"
}

# The suites' PATH, as a CI runner has it: the Go and JDK directories, Node's node, npm and npx
# (a runner has them; their directory here may also hold coding agents' CLIs, so only these three
# are linked into a directory of the gate's own), and /usr/bin:/bin.
cibin="$gotmp/gate-bin-$$"
cipath() {
  local java t p
  mkdir -p "$cibin"
  for t in node npm npx; do
    p=$(command -v "$t" 2>/dev/null) && ln -sf "$p" "$cibin/$t"
  done
  p="$cibin:$(dirname "$(command -v go)")"
  if java=$(command -v java 2>/dev/null); then
    p="$p:$(dirname "$(readlink -f "$java" 2>/dev/null || echo "$java")")"
  fi
  echo "$p:/usr/bin:/bin"
}
ci_path=$(cipath)

# ci_run [VAR=value...] <command...>: the command in the Go suites' environment, TMPDIR and the
# seed's variables, as a CI runner has it: PATH as above, none of the variables by which a coding
# agent marks the processes it starts (internal/cli/output's SpawnedVars), no JK_AGENT or
# JK_AGENTS. A leading VAR=value overrides the same variable.
ci_run() {
  # shellcheck disable=SC2046 # one VAR=value per word is wanted
  env -u GROK_AGENT -u CLAUDECODE -u AI_AGENT -u CURSOR_AGENT -u CODEX_THREAD_ID -u CODEX_SANDBOX \
    -u GEMINI_CLI -u JK_AGENT -u JK_AGENTS \
    $(cat "$seedenv") TMPDIR="$gotmp" PATH="$ci_path" "$@"
}

stage_suites() {
  if [ "$tier" = batch ]; then
    ci_run go test -count=1 -tags slow -timeout 60m ./e2e ./packs/java/...
  else
    ci_run go test -count=1 -timeout 40m ./e2e ./packs/java/...
  fi
}

# A hosted runner's TMPDIR is long; a socket path or a wrapped line that fits under /var/tmp can
# break there.
stage_longtmp() {
  local base="$gotmp/a-very-long-directory-name-to-imitate-a-runner-$$" rc=0
  local tmp="$base/and-another-level-of-it"
  mkdir -p "$tmp"
  ci_run TMPDIR="$tmp" go test -count=1 ./cmd/jk ./internal/tui/... ./internal/transport/... || rc=$?
  ci_run TMPDIR="$tmp" go test -count=1 -timeout 30m ./e2e -run 'Golden|OutputFlags|QuietPassingBuild' || rc=$?
  rm -rf "$base"
  return "$rc"
}

# Its log goes to the gate's logs; its scratch under the gate's TMPDIR.
# The unit lane takes about a minute and a dozen seconds of this machine's cores (the cross-build);
# the end-to-end lane about four minutes, so only the batch tier runs it.
stage_windows() {
  local lanes=(units)
  [ "$tier" != batch ] || lanes=(units e2e)
  JK_REMOTE_WINDOWS_LOGS="$logs/windows" TMPDIR="$gotmp" scripts/ci/remote-windows.sh "${lanes[@]}"
}

stage_selfhost() {
  local lock=()
  if [ -n "${JK_GATE_SELFHOST_LOCK:-}" ]; then lock=(flock "$JK_GATE_SELFHOST_LOCK"); fi
  # shellcheck disable=SC2046 # one VAR=value per word is wanted
  env $(cat "$seedenv") TMPDIR="$gotmp" JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 "${lock[@]}" \
    go test ./e2e -count=1 -run 'TestSelfHostJavaTree$' -v -timeout 40m
}

stage_packtests() {
  local flags=${JK_GATE_PACKTESTS_FLAGS:-}
  [ -n "$flags" ] || [ "$tier" != batch ] || flags=--rerun
  # shellcheck disable=SC2086 # one flag per word is wanted
  JK_PACK_TEST_LOG="$logs/packtests-jk.log" scripts/ci/java-pack-tests.sh $flags
}

# selfhost-perf.sh holds JK_GATE_SELFHOST_LOCK itself and keeps its runs in JK_SELFHOST_PERF_DIR.
stage_perf() {
  # shellcheck disable=SC2046 # one VAR=value per word is wanted
  env $(cat "$seedenv") scripts/ci/selfhost-perf.sh
}

# run <name> <command...>: the command's output to <logs>/<name>.log, its exit status and wall time
# to <logs>/<name>.status, and one line on stdout when it ends.
run() {
  local name=$1 start rc=0 wall extra
  shift
  start=$(date +%s)
  "$@" >"$logs/$name.log" 2>&1 </dev/null || rc=$?
  wall=$(($(date +%s) - start))
  echo "$rc $wall" >"$logs/$name.status"
  extra=$(grep -hE '^(guard|java-pack-tests|units): |^remote-windows: rc=|^selfhost-perf: (passed|FAILED) ' "$logs/$name.log" | tr '\n' ' ')
  printf 'gate: %-9s rc=%d %4d s load %s %s\n' "$name" "$rc" "$wall" "$(load)" "$extra"
}

# skip_reason <stage>: why a selected stage does not run here ("" when it runs).
skip_reason() {
  case "$1" in
  windows) [ -n "${JK_REMOTE_WINDOWS:-}" ] || echo "not configured (JK_REMOTE_WINDOWS names no Windows machine)" ;;
  esac
}

# skip <name> <reason>: the stage is recorded as skipped, with its reason, and said at once.
skip() {
  printf 'skip %s\n' "$2" >"$logs/$1.status"
  printf 'gate: %-9s skipped: %s\n' "$1" "$2"
}

lane() {
  local s why
  for s in "$@"; do
    selected "$s" || continue
    why=$(skip_reason "$s")
    if [ -n "$why" ]; then skip "$s" "$why"; else run "$s" "stage_$s"; fi
  done
  return 0
}

# The working tree as the stages found it and left it. The pinned jk's quarantine file is left out:
# java-pack-tests.sh removes it before and after its run and names the classes it held.
tree_state() { git status --porcelain -- . ':!packs/java/jvm/.jk/test/quarantine.toml'; }
gate_start=$(date +%s)
tree_before=$(tree_state)
echo "gate: tip $(git rev-parse --short HEAD), load $(load), $(date +%T), $tier tier, stages: ${stages[*]}"
echo "gate: build home $home, logs $logs"
for s in "${all[@]}" seed; do rm -f "$logs/$s.status"; done
lane assemble
if [ "${JK_GATE_SEED_SUITES:-}" = 1 ] && { selected suites || selected longtmp || selected selfhost || selected perf; }; then
  run seed make_seed
  stop_engine
fi
lane guard &
lane checks units &
lane suites &
lane longtmp &
lane windows &
wait
lane packtests selfhost perf
stop_engine
rm -rf "$cibin"

failed=()
skipped=()
for s in seed "${all[@]}"; do
  [ -f "$logs/$s.status" ] || continue
  read -r rc why <"$logs/$s.status"
  if [ "$rc" = skip ]; then
    skipped+=("$s: $why")
    continue
  fi
  [ "$rc" -eq 0 ] && continue
  failed+=("$s")
  # The log's tail, long enough to hold every failing test the pack suite names
  # (java-pack-tests.sh), so a CI log names them without the runner's files.
  n=$(sed -n '/^java-pack-tests: [0-9]* failing tests/,$p' "$logs/$s.log" | wc -l)
  tail -n "$((n > 30 ? n : 30))" "$logs/$s.log" | sed "s/^/  $s| /"
done
# Every failing Go test and package, by stage.
fails=$(for s in checks units suites longtmp windows selfhost perf; do
  [ -f "$logs/$s.log" ] && grep -hE '^[[:space:]]*--- FAIL: |^FAIL[[:space:]]' "$logs/$s.log" | sed "s/^[[:space:]]*/$s: /"
done)
if [ -n "$fails" ]; then
  echo "gate: failing tests:"
  printf '%s\n' "$fails" | awk '!seen[$0]++' | sed 's/^/  /'
fi
tree_after=$(tree_state)
if [ "$tree_before" != "$tree_after" ]; then
  echo "gate: the gate changed the working tree:"
  git status --short -- . ':!packs/java/jvm/.jk/test/quarantine.toml' | head -20
  failed+=(tree)
fi
total=$(($(date +%s) - gate_start))
# What this gate did not prove: every selected stage it skipped, and why.
if [ ${#skipped[@]} -gt 0 ]; then
  echo "gate: skipped stages (not proven by this run):"
  printf '  %s\n' "${skipped[@]}"
fi
if [ ${#failed[@]} -gt 0 ]; then
  echo "gate: FAILED: ${failed[*]}, $total s (logs in $logs)"
  exit 1
fi
echo "gate: all passed, $total s, $(date +%T) (logs in $logs)"
