#!/usr/bin/env bash
# The merge gate: every check a branch passes before it lands on main, the same on a workstation and
# in CI (ci.yml runs single stages of it). It refuses a tree with an unfinished rebase, merge or
# cherry-pick or a conflict marker. Each stage's exit status and wall time are printed on one line
# as it ends, its output goes to a log of its own, the failing tests are listed, and the script
# fails when any stage failed (every selected stage still runs).
#
#   scripts/ci/gate.sh [--tier merge|batch] [--all] [stage...]     default: the tier's stages
#
# The merge tier runs only the stages the change reaches (scripts/ci/affected.sh over the files
# that differ from the merge base with JK_GATE_BASE, default origin/main, committed or not); --all
# runs every one. It prints which it chose and why, and lists every stage it skipped, with the
# reason, at the end. It also says how many merges landed on JK_GATE_BASE since the last passing
# batch run, and warns past 5: the batch tier runs every stage, always, and is what proves what the
# merge tier skipped. A passing batch run of the whole tier records its tip in JK_GATE_STATE.
#
# Two tiers. merge (the default) is what every merge passes: assemble, web, guard, checks, suites,
# longtmp, windows (its unit lane), selfhost, packtests, browser, and perf for a change on the
# self-host build's hot path (affected.sh names the paths). batch runs once per batch of merges and before a
# release, on a quiet machine (nothing else building): assemble, web, guard, checks, units, suites with
# -tags slow (this repository built and graphed by jk, the release shipped with the Java pack),
# longtmp, windows (its unit and end-to-end lanes), packtests with --rerun (every test runs, none
# replayed from the build home's cache), browser, starved, and perf. Where perf runs, selfhost does not: perf
# runs the same correctness legs. Stages named on the command line run in the tier's way (gate.sh
# --tier batch suites: the suites with -tags slow). CI's daily run is the nightly tier, in ci.yml's
# own jobs.
#
# The stages run in three phases: assemble, then web (its output is compiled into every jk that a
# later stage builds); then five lanes side by side (guard, checks then
# units, suites, longtmp, windows); then packtests, browser, selfhost, starved and perf, each alone. The
# pack's Java suite holds tests with their own time limits, which the suites' JVMs beside them ran
# out; selfhost builds the whole Java tree, and beside the suites took 237 s for its 51 s and held
# them back by 100 s. Only perf measures anything: the self-host walls and memory, judged against
# e2e/perf-budgets.toml, want a quiet machine, so it runs last and alone, in either tier.
#
#   assemble   packs/java/assemble.sh: the Java pack from packs/java/jvm, built by the released
#              jk that packs/java/build-jk.sha256 pins, in the private build home
#   web        scripts/ci/web.sh --test: the dashboard (web/) type-checked, linted, tested and built
#              by the same released jk
#   guard      that jk's `jk guard` over packs/java/jvm (house rules, size caps,
#              formatting), its daemon stopped first; under CI=true an unformatted file fails
#              it, on a workstation the guard formats the file and the stage fails because
#              packs/java/jvm changed
#   checks     scripts/ci/checks.sh (gofmt, vet, race tests but e2e, notices, shellcheck)
#   units      scripts/ci/units.sh: the same packages without -short and without the race detector,
#              and internal/graphsvc's whole suite with it
#   suites     go test ./e2e ./packs/java/... (the Go suites, with the assembled pack), in a sandbox
#              shaped like a CI runner (scripts/ci/sandbox.sh: a host name of its own, an empty
#              HOME, only the directories the run needs, read-only, PATH only the Go, JDK and
#              Node directories and /usr/bin:/bin, no coding agent's variables)
#   longtmp    the tests about temp-path length (cmd/jk, internal/tui, the e2e output goldens)
#              under a long TMPDIR, as on a hosted runner, in the same sandbox as suites
#   windows    scripts/ci/remote-windows.sh: every package's unit tests (and, in the batch tier,
#              the end-to-end tests), cross-built here and run on a Windows machine over ssh
#              (JK_REMOTE_WINDOWS); without one it is skipped, and the summary says so
#   selfhost   TestSelfHostJavaTree's correctness legs: jk's Java tree built through jkd (network
#              on), a no-op from the plan cache, a body edit compiling one member, an ABI edit
#              compiling its dependents
#   packtests  scripts/ci/java-pack-tests.sh: the pack's own Java suites (default, integration, slow, and tree,
#              the house rules that read every module's sources), in the build home; then
#              packs/java/prove-bootstrap.sh: the pack built by itself is the same bytes, so a
#              checkout without an assembled pack runs assemble first
#   browser    scripts/ci/browser.sh: the dashboard that the web stage built, in a real browser over
#              a real jkd with a Go and a Java project. Where no browser starts it skips and says why
#   starved    scripts/ci/starved.sh: the unit packages under GOMAXPROCS=2 beside a busy loop per
#              CPU, -count=3 -shuffle=on (timing races), alone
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
#   JK_GATE_TMP              where each run makes a directory of its own (scripts/ci/run-tmp.sh),
#                            the TMPDIR of its stages, removed as it ends; a run also removes those
#                            of runs that were killed. Default $RUNNER_TEMP/jk-gate-tmp, else
#                            /var/tmp/jk-gate-tmp: socket paths under it must stay short (longtmp
#                            makes its long one under it)
#   JK_GATE_SELFHOST_LOCK    a file the self-host stage holds with flock (a machine that runs
#                            several gates sets one); unset, no lock
#   JK_SANDBOX=0             the suites in this session with the sandbox's environment only (also
#                            where there is no bwrap)
#   JK_E2E_MAVEN_HOME        the Maven the Maven tests drive; default the one `mvn` on the
#                            caller's PATH resolves to (the suites' PATH holds no Maven).
#                            JK_E2E_MAVEN_REPO, a seeded Maven repository, is passed on as it is
#   JK_E2E_GRADLE_HOME       the Gradle the Gradle tests put in place of the wrapper's download;
#                            default the one `gradle` on the caller's PATH resolves to.
#                            JK_E2E_GRADLE_SEED (packs/gradle/test-seed.sh) is passed on as it is
#   JK_E2E_JDKS              a directory of JDKs, for the tests that need another beside the one on
#                            PATH (25 and 27); without it they skip
#   JK_E2E_NODE_SEED         pnpm, Yarn, Bun and the npm packages the Node tests install offline
#                            (packs/node/test-seed.sh), passed on as it is
#   JK_GATE_PACKTESTS_FLAGS  extra `jk test` flags for packtests, e.g. --rerun (results of unchanged
#                            modules are otherwise replayed from the build home's cache; the batch
#                            tier's default is --rerun)
#   JK_SELFHOST_PERF_DIR, JK_PERF_SCALE   passed on to selfhost-perf.sh (perf)
#   JK_GATE_BASE             the merge tier's base (default origin/main): the change is what differs
#                            from its merge base with HEAD
#   JK_GATE_STATE            where the gate keeps what outlives a run: last-batch, the tip of the
#                            last passing batch run (default $RUNNER_TEMP/jk-gate-state, else
#                            /var/tmp/jk-gate-state)
#   JK_REMOTE_WINDOWS, JK_REMOTE_WINDOWS_SSH   the Windows machine's ssh destination and more ssh
#                            options, passed on to remote-windows.sh (windows)
#   JK_WORKER_MEMORY         passed on to the pinned jk's daemon: a budget per worker pool, e.g.
#                            junit=6g for the test JVMs (default: what the host's memory allows)
#
# No installed jk is ever run: ~/.jk/bin is taken out of PATH and every jk is called by its path
# in the build home. JK_FORGE_CLI=0 throughout.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
root=$(pwd)

home="${JK_PACK_BUILD_HOME:-${RUNNER_TEMP:-/var/tmp}/jk-pack-build}"
logs="${JK_GATE_LOGS:-$root/target/gate/logs}"
tmpbase="${JK_GATE_TMP:-${RUNNER_TEMP:-/var/tmp}/jk-gate-tmp}"
for d in "$home" "$logs" "$tmpbase"; do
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
everything=0
while [ $# -gt 0 ]; do
  case "$1" in
  --tier) tier=${2:-}; shift 2 || shift ;;
  --all) everything=1; shift ;;
  *) break ;;
  esac
done
all=(assemble web guard checks units suites longtmp windows selfhost packtests browser starved perf)
case "$tier" in
merge) tier_stages=(assemble web guard checks suites longtmp windows selfhost packtests browser perf) ;;
batch) tier_stages=(assemble web guard checks units suites longtmp windows packtests browser starved perf) ;;
*) echo "gate.sh: unknown tier '$tier' (tiers: merge batch)" >&2; exit 2 ;;
esac
stages=("$@")
named=${#stages[@]}
[ "$named" -gt 0 ] || stages=("${tier_stages[@]}")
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

state="${JK_GATE_STATE:-${RUNNER_TEMP:-/var/tmp}/jk-gate-state}"
base_ref="${JK_GATE_BASE:-origin/main}"

# The merge tier's stages a change reaches: what affected.sh does not name is skipped with its
# reason. Not with --all, nor for stages named on the command line, nor in the batch tier.
declare -A unreached=()
affected_note=""
if [ "$tier" = merge ] && [ "$everything" = 0 ] && [ "$named" = 0 ]; then
  if base=$(git merge-base "$base_ref" HEAD 2>/dev/null); then
    changed=$( { git diff --name-only --no-renames "$base"; git ls-files --others --exclude-standard; } | sort -u)
    chosen=$(printf '%s\n' "$changed" | scripts/ci/affected.sh --files) || chosen=""
    n=$(printf '%s' "$changed" | grep -c .)
    affected_note="the change: $n files since $(git rev-parse --short "$base") ($base_ref's merge base)"
    if [ -n "$chosen" ]; then
      for s in "${stages[@]}"; do
        printf '%s\n' "$chosen" | cut -f1 | grep -qx "$s" ||
          unreached[$s]="not reached by the change ($n files since $(git rev-parse --short "$base"); scripts/ci/affected.sh; --all runs it)"
      done
    fi
  else
    affected_note="no merge base with $base_ref: every stage runs"
  fi
fi

mkdir -p "$home" "$logs"
# shellcheck source=scripts/ci/run-tmp.sh
. scripts/ci/run-tmp.sh
trap run_tmp_abandon EXIT
trap 'exit 130' INT TERM
run_tmp_open "$tmpbase" || { echo "gate.sh: no directory for the run under $tmpbase" >&2; exit 2; }
gotmp=$run_tmp
export TMPDIR="$gotmp"
export JK_PACK_BUILD_HOME="$home" JK_FORGE_CLI=0
# The Maven and Gradle the Maven and Gradle tests drive, found before PATH is narrowed for the
# suites.
if [ -z "${JK_E2E_MAVEN_HOME:-}" ] && mvn=$(command -v mvn 2>/dev/null); then
  JK_E2E_MAVEN_HOME=$(dirname "$(dirname "$(readlink -f "$mvn" 2>/dev/null || echo "$mvn")")")
  export JK_E2E_MAVEN_HOME
fi
if [ -z "${JK_E2E_GRADLE_HOME:-}" ] && gradle=$(command -v gradle 2>/dev/null); then
  JK_E2E_GRADLE_HOME=$(dirname "$(dirname "$(readlink -f "$gradle" 2>/dev/null || echo "$gradle")")")
  export JK_E2E_GRADLE_HOME
fi
PATH=$(printf '%s' "$PATH" | tr ':' '\n' | grep -v "^$HOME/\.jk" | paste -sd: -)
export PATH
# A jk home inherited from the caller would reach the Go suites (and through them every daemon
# they start); the suites make their own.
unset JK_HOME JK_STORE_DIR JK_M2_LOCAL

load() { cut -d' ' -f1-3 /proc/loadavg 2>/dev/null || uptime 2>/dev/null || true; }
# Go never limits its build cache's size, and the gate's test builds are what fills it.
scripts/dev/scratch.sh gocache || echo "gate: Go's build cache was not trimmed" >&2
stop_daemon() { packs/java/build-home.sh "$home" --stop >/dev/null 2>&1 || true; }

stage_assemble() { packs/java/assemble.sh; }

stage_web() { scripts/ci/web.sh --test; }

stage_guard() {
  local benv jkbin before after rc=0
  benv=$(packs/java/build-home.sh "$home") || return 1
  jkbin=$(printf '%s\n' "$benv" | sed -n 's/^JK_HOME=//p')/bin/jk
  [ -x "$jkbin" ] || { echo "no pinned jk at $jkbin"; return 1; }
  # A fresh daemon: one left from an earlier stage holds memory.
  stop_daemon
  before=$(git status --porcelain -- packs/java/jvm)
  # shellcheck disable=SC2086 # one VAR=value per word is wanted
  (cd packs/java/jvm && env $benv "$jkbin" guard) || rc=$?
  stop_daemon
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

# Outside the sandbox, whose empty HOME has no browser of Playwright's.
stage_browser() {
  # shellcheck disable=SC2046 # one VAR=value per word is wanted
  env $(cat "$seedenv") scripts/ci/browser.sh
}

stage_starved() { scripts/ci/starved.sh; }

# The seed's variables, made once before the lanes start: the Go suites copy the fixtures' packages
# from the build home's store and what the shipped templates resolve (packs/java/test-seed.sh
# --templates), as on a fresh CI runner: the sandbox's HOME is empty, with no ~/.m2 and no jk
# store. test-seed.sh builds in the build home, whose daemon the guard lane then uses.
seedenv="$logs/seed.env"
: >"$seedenv"
make_seed() {
  packs/java/test-seed.sh "$home" --templates >"$seedenv.new" || return 1
  mv "$seedenv.new" "$seedenv"
}

# The suites' PATH, as a CI runner has it: the Go and JDK directories, Node's node, npm and npx
# (a runner has them; their directory here may also hold coding agents' CLIs, so only these three
# are linked into a directory of the gate's own), and /usr/bin:/bin.
cibin="$gotmp/bin"
cipath() {
  local java t p
  mkdir -p "$cibin"
  for t in node npm npx; do
    p=$(command -v "$t" 2>/dev/null) && ln -sf "$p" "$cibin/$t"
  done
  p="$cibin:$(go env GOROOT)/bin" # the Go go.mod names, which the go on PATH may have switched to
  if java=$(command -v java 2>/dev/null); then
    p="$p:$(dirname "$(readlink -f "$java" 2>/dev/null || echo "$java")")"
  fi
  echo "$p:/usr/bin:/bin"
}
ci_path=$(cipath)

# ci_run <name> [VAR=value...] <command...>: the command in the sandbox (scripts/ci/sandbox.sh,
# in a directory of its own, <name>), with TMPDIR, PATH as above and the seed's variables: none of
# the variables by which a coding agent marks the processes it starts reach it, nor any of the
# owner's but the few the sandbox keeps. A leading VAR=value overrides the same variable. The
# tests run with -v: the skipped ones are read from the log (skips, below).
ci_run() {
  local name=$1
  shift
  # shellcheck disable=SC2046 # one VAR=value per word is wanted
  scripts/ci/sandbox.sh "$gotmp/sandbox-$name" $(cat "$seedenv") TMPDIR="$gotmp" PATH="$ci_path" "$@"
}

stage_suites() {
  if [ "$tier" = batch ]; then
    ci_run suites go test -count=1 -v -tags slow -timeout 60m ./e2e ./packs/java/...
  else
    ci_run suites go test -count=1 -v -timeout 40m ./e2e ./packs/java/...
  fi
}

# A hosted runner's TMPDIR is long; a socket path or a wrapped line that fits under /var/tmp can
# break there.
stage_longtmp() {
  local base="$gotmp/a-very-long-directory-name-to-imitate-a-runner" rc=0
  local tmp="$base/and-another-level-of-it"
  mkdir -p "$tmp"
  ci_run longtmp TMPDIR="$tmp" go test -count=1 -v ./cmd/jk ./internal/tui/... ./internal/transport/... || rc=$?
  ci_run longtmp TMPDIR="$tmp" go test -count=1 -v -timeout 30m ./e2e -run 'Golden|OutputFlags|QuietPassingBuild' || rc=$?
  rm -rf "$base"
  return "$rc"
}

# Its log goes to the gate's logs; its scratch under the gate's TMPDIR.
# The unit lane takes six to eight minutes on a desktop at belownormal priority (its longest package
# is most of that), the cross-build a minute of this machine; the end-to-end lane adds its own
# minutes, so only the batch tier runs it.
stage_windows() {
  local lanes=(units)
  [ "$tier" != batch ] || lanes=(units e2e)
  JK_REMOTE_WINDOWS_LOGS="$logs/windows" scripts/ci/remote-windows.sh "${lanes[@]}"
}

stage_selfhost() {
  local lock=()
  if [ -n "${JK_GATE_SELFHOST_LOCK:-}" ]; then lock=(flock "$JK_GATE_SELFHOST_LOCK"); fi
  # shellcheck disable=SC2046 # one VAR=value per word is wanted
  env $(cat "$seedenv") JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 "${lock[@]}" \
    go test ./e2e -count=1 -run 'TestSelfHostJavaTree$' -v -timeout 40m
}

stage_packtests() {
  local flags=${JK_GATE_PACKTESTS_FLAGS:-}
  [ -n "$flags" ] || [ "$tier" != batch ] || flags=--rerun
  # shellcheck disable=SC2086 # one flag per word is wanted
  JK_PACK_TEST_LOG="$logs/packtests-jk.log" scripts/ci/java-pack-tests.sh $flags || return
  packs/java/prove-bootstrap.sh
}

# selfhost-perf.sh holds JK_GATE_SELFHOST_LOCK itself and keeps its runs in JK_SELFHOST_PERF_DIR.
stage_perf() {
  # shellcheck disable=SC2046 # one VAR=value per word is wanted
  env $(cat "$seedenv") scripts/ci/selfhost-perf.sh
}

# due <name>: what the verdict reads of a stage that never says how it ended (run's record replaces
# it), and no log of an earlier run in its place.
due() {
  rm -f "$logs/$1.log"
  echo lost >"$logs/$1.status"
}

# run <name> <command...>: the command's output to <logs>/<name>.log, its exit status and wall time
# to <logs>/<name>.status, and one line on stdout when it ends.
run() {
  local name=$1 start rc=0 wall extra
  shift
  start=$(date +%s)
  case "$name" in
  # They may leave the build home's daemon running, which is not the run's.
  assemble | web | seed | guard | packtests) "$@" >"$logs/$name.log" 2>&1 </dev/null {run_tmp_fd}>&- || rc=$? ;;
  *) "$@" >"$logs/$name.log" 2>&1 </dev/null || rc=$? ;;
  esac
  wall=$(($(date +%s) - start))
  echo "$rc $wall" >"$logs/$name.status"
  extra=$(grep -hE '^(guard|java-pack-tests|units|starved|browser): |^remote-windows: rc=|^selfhost-perf: (passed|FAILED|NOT MEASURED)[ :]' "$logs/$name.log" | tr '\n' ' ')
  printf 'gate: %-9s rc=%d %4d s load %s %s\n' "$name" "$rc" "$wall" "$(load)" "$extra"
}

# skip_reason <stage>: why a selected stage does not run here ("" when it runs).
skip_reason() {
  if [ -n "${unreached[$1]:-}" ]; then
    echo "${unreached[$1]}"
    return
  fi
  case "$1" in
  windows) [ -n "${JK_REMOTE_WINDOWS:-}" ] || echo "not configured (JK_REMOTE_WINDOWS names no Windows machine)" ;;
  selfhost) ! will_run perf || echo "perf runs its correctness legs" ;;
  esac
}
will_run() { selected "$1" && [ -z "$(skip_reason "$1")" ]; }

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
if [ -n "$affected_note" ]; then
  echo "gate: $affected_note"
  [ -z "${chosen:-}" ] || printf '%s\n' "$chosen" | awk -F'\t' '{ printf "gate:   %-9s needed for %s\n", $1, $2 }'
fi
# Every selected stage is lost until it says how it ended: a stage that dies takes its lane's shell,
# and the stages after it, with it.
for s in "${all[@]}" seed; do
  rm -f "$logs/$s.status"
  if selected "$s"; then due "$s"; fi
done
lane assemble web
if will_run suites || will_run longtmp || will_run selfhost || will_run browser || will_run perf; then
  due seed
  run seed make_seed
  stop_daemon
fi
lane guard &
lane checks units &
lane suites &
lane longtmp &
lane windows &
wait
lane packtests browser selfhost starved perf
stop_daemon
run_tmp_close
export TMPDIR="$tmpbase"

# The tests the sandboxed stages and the browser stage skipped, "<tier> <stage> <package> <test>" (subtests too), from
# their -v logs: a package's lines end with its ok or FAIL line.
skips() {
  [ -f "$logs/$1.log" ] || return 0
  awk -v tier="$tier" -v st="$1" '
    /^[[:space:]]*--- SKIP: / { k++; name[k] = $3; next }
    /^(ok|FAIL)[[:space:]]+[^[:space:]]+\// {
      pkg = $2; sub(/^jumpkick\.build\/jk\//, "", pkg)
      for (i = 1; i <= k; i++) print tier, st, pkg, name[i]
      k = 0
    }' "$logs/$1.log" | sort -u
}
# What this gate did not prove, test by test, held to scripts/ci/expected-skips.txt: a skip the
# list does not hold fails the gate (a test that stopped running here, where a runner would run
# it, is a test that proves nothing); one the list holds that no longer skips is said, so the list
# is brought up to date. JK_GATE_UPDATE_SKIPS=1 writes the list's lines for the stages that ran.
expected_skips=scripts/ci/expected-skips.txt
skips_ran=()
for s in suites longtmp browser; do
  [ -f "$logs/$s.status" ] || continue
  read -r rc _ <"$logs/$s.status"
  case "$rc" in skip | lost) ;; *) skips_ran+=("$s") ;; esac
done
skips_new=""
if [ ${#skips_ran[@]} -gt 0 ]; then
  # Sorted as a whole: comm wants both lists in one order, and the stages' names are not in it.
  for s in "${skips_ran[@]}"; do skips "$s"; done | sort -u >"$logs/skips.txt"
  pat="^$tier ($(IFS='|'; echo "${skips_ran[*]}")) "
  grep -E "$pat" "$expected_skips" 2>/dev/null | sort -u >"$logs/skips.expected"
  skips_new=$(comm -23 "$logs/skips.txt" "$logs/skips.expected")
  skips_gone=$(comm -13 "$logs/skips.txt" "$logs/skips.expected")
  if [ "${JK_GATE_UPDATE_SKIPS:-}" = 1 ]; then
    { grep '^#' "$expected_skips" 2>/dev/null
      grep -v '^#' "$expected_skips" 2>/dev/null | grep -vE "$pat"
      cat "$logs/skips.txt"; } | awk '/^#/ { print; next } { body[++n] = $0 } END { for (i = 1; i <= n; i++) print body[i] | "sort -u" }' >"$expected_skips.new"
    mv "$expected_skips.new" "$expected_skips"
    echo "gate: $expected_skips written for $tier ${skips_ran[*]}"
    skips_new=""
  fi
  echo "gate: $(grep -c . "$logs/skips.txt") tests skipped in ${skips_ran[*]} (the list: $logs/skips.txt):"
  sed 's/^[^ ]* /  /' "$logs/skips.txt"
  if [ -n "$skips_gone" ]; then
    echo "gate: no longer skipped, take them out of $expected_skips (JK_GATE_UPDATE_SKIPS=1):"
    printf '%s\n' "$skips_gone" | sed 's/^[^ ]* /  /'
  fi
  if [ -n "$skips_new" ]; then
    echo "gate: skipped here but not in $expected_skips (a test this gate no longer proves):"
    printf '%s\n' "$skips_new" | sed 's/^[^ ]* /  /'
  fi
fi

failed=()
skipped=()
for s in seed "${all[@]}"; do
  [ -f "$logs/$s.status" ] || continue
  read -r rc why <"$logs/$s.status"
  if [ "$rc" = skip ]; then
    skipped+=("$s: $why")
    continue
  fi
  [ "$rc" = 0 ] && continue
  if [ "$rc" = lost ] || [ -z "$rc" ]; then
    failed+=("$s (never said how it ended)")
  else
    failed+=("$s")
  fi
  [ -f "$logs/$s.log" ] || continue
  # The log's tail, long enough to hold every failing test the pack suite names
  # (java-pack-tests.sh), so a CI log names them without the runner's files.
  n=$(sed -n '/^java-pack-tests: [0-9]* failing tests/,$p' "$logs/$s.log" | wc -l)
  tail -n "$((n > 30 ? n : 30))" "$logs/$s.log" | sed "s/^/  $s| /"
done
# Every failing Go test and package, by stage.
fails=$(for s in checks units suites longtmp windows browser selfhost starved perf; do
  [ -f "$logs/$s.log" ] && grep -hE '^[[:space:]]*--- FAIL: |^FAIL[[:space:]]' "$logs/$s.log" | sed "s/^[[:space:]]*/$s: /"
done)
if [ -n "$fails" ]; then
  echo "gate: failing tests:"
  printf '%s\n' "$fails" | awk '!seen[$0]++' | sed 's/^/  /'
fi
[ -z "$skips_new" ] || failed+=(skips)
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
# landings <range>: the merges in <range>, counted as runs of commits committed within a minute of
# one another (a branch rebased and fast-forwarded onto the base lands as one such run).
landings() { git log --format=%ct "$1" | awk 'NR == 1 || prev - $1 > 60 { n++ } { prev = $1 } END { print n + 0 }'; }
# How far the merge tier has run ahead of the proof of everything it skips: the merges on the base
# since the last passing batch run.
if [ "$tier" = merge ] && git rev-parse -q --verify "$base_ref^{commit}" >/dev/null; then
  last=$(cat "$state/last-batch" 2>/dev/null)
  if [ -n "$last" ] && git cat-file -e "$last^{commit}" 2>/dev/null; then
    from=$(git merge-base "$last" "$base_ref" 2>/dev/null || echo "$last")
    msg="$(landings "$from..$base_ref") merges ($(git rev-list --count "$from..$base_ref") commits) on $base_ref since the last passing batch run ($(git rev-parse --short "$last"))"
    if [ "$(landings "$from..$base_ref")" -gt 5 ]; then
      echo "gate: WARNING: $msg: run scripts/ci/gate.sh --tier batch; what merge gates skipped is unproven until it passes"
    else
      echo "gate: $msg"
    fi
  else
    echo "gate: WARNING: no passing batch run recorded in $state/last-batch: run scripts/ci/gate.sh --tier batch"
  fi
fi
if [ ${#failed[@]} -gt 0 ]; then
  echo "gate: FAILED: ${failed[*]}, $total s (logs in $logs)"
  exit 1
fi
# A batch run of the whole tier that passed is the proof the merge tier counts from.
if [ "$tier" = batch ] && [ "$named" = 0 ] && mkdir -p "$state"; then
  git rev-parse HEAD >"$state/last-batch"
  echo "gate: recorded $(git rev-parse --short HEAD) as the last passing batch run ($state/last-batch)"
fi
echo "gate: all passed, $total s, $(date +%T) (logs in $logs)"
