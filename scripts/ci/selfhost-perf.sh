#!/usr/bin/env bash
# The self-host performance run: jk's Java tree built through jkd in TestSelfHostJavaTree's
# performance mode (cold build, warm and settled no-ops, body and ABI edits, the no-op and body
# edit after the host idled out), each step's wall and memory peaks held to e2e/perf-budgets.toml
# by e2e/perfgate. The merge gate (gate.sh's selfhost stage) runs the same tree's correctness legs
# and judges no timing; this runs as the gate's perf stage, last and alone, for a merge whose change
# is on the build's hot path (scripts/ci/affected.sh) and once per batch of merges (gate.sh --tier
# batch), and before a release, on a quiet machine (nothing else building), with the Java pack
# assembled in packs/java, and in CI's daily self-host job. It is also how an agent sees the
# table on its branch (AGENTS.md, "Performance budgets").
#
#   scripts/ci/selfhost-perf.sh [<since>]
#
# The run measures HEAD and names the commits it covers: <since>..HEAD, where <since> is the
# commit the last passing run measured (kept in the run directory) unless given; with neither, the
# run covers HEAD alone and says no earlier run is recorded. A failure says a regression is among
# those commits; the recorded tip moves only on a pass, so the next run still covers them. CI keeps
# no run directory between runs and passes <since>: the commit its last passing daily run measured.
# perfgate prints the measured rows and the failing ones (-measured): each row's limit and what set
# it, the room left, NEAR at 90% of the limit or more, and a summary line.
#
# The variables (each optional):
#   JK_SELFHOST_PERF_DIR    where the runs are kept: last-tip, and runs/<time>-<tip>/ with the
#                           range, the test's log, the metrics and the verdict (default
#                           /var/tmp/jk-selfhost-perf)
#   JK_PERF_BUDGETS         the budgets file (default e2e/perf-budgets.toml)
#   JK_PERF_SCALE           multiplies the walls' budgets (a machine slower than the workstation
#                           they were set on)
#   JK_GATE_SELFHOST_LOCK   a file the run holds with flock (a machine that runs several gates)
#
# No installed jk is ever run: ~/.jk/bin is taken out of PATH, the test gives every jk and jkd a
# private home. JK_FORGE_CLI=0.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
root=$(pwd)

dir="${JK_SELFHOST_PERF_DIR:-/var/tmp/jk-selfhost-perf}"
budgets="${JK_PERF_BUDGETS:-$root/e2e/perf-budgets.toml}"
for d in "$dir" "$budgets"; do
  case "$d" in
  /*) ;;
  *) echo "selfhost-perf: $d must be an absolute path" >&2; exit 2 ;;
  esac
done
[ -f "$budgets" ] || { echo "selfhost-perf: no budgets file $budgets" >&2; exit 2; }
if [ ! -f packs/java/describe.json ]; then
  echo "selfhost-perf: the Java pack is not assembled in packs/java (JK_PACK_BUILD_HOME=<dir> packs/java/assemble.sh)" >&2
  exit 2
fi
# What is measured is HEAD: a changed tracked file would be measured under HEAD's name.
if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
  echo "selfhost-perf: the working tree has uncommitted changes; the run measures a commit" >&2
  git status --short --untracked-files=no >&2
  exit 2
fi

tip=$(git rev-parse HEAD)
since="${1:-}"
if [ -z "$since" ] && [ -f "$dir/last-tip" ]; then
  since=$(cat "$dir/last-tip")
fi
range="$tip"
if [ -n "$since" ]; then
  if ! since=$(git rev-parse --verify --quiet "$since^{commit}"); then
    echo "selfhost-perf: ${1:-$dir/last-tip} names no commit here" >&2
    exit 2
  fi
  if ! git merge-base --is-ancestor "$since" "$tip"; then
    base=$(git merge-base "$since" "$tip")
    echo "selfhost-perf: $(git rev-parse --short "$since") is not an ancestor of HEAD; covering from their merge base $(git rev-parse --short "$base")"
    since=$base
  fi
  range="$since..$tip"
fi
covered() {
  if [ "$range" = "$tip" ]; then
    git log -1 --oneline "$tip"
  else
    git log --oneline --first-parent "$range"
  fi
}
count=$(covered | wc -l)
short=$(git rev-parse --short "$tip")
if [ "$range" = "$tip" ]; then
  span="$short (no earlier run recorded)"
else
  span="$(git rev-parse --short "$since")..$short, $count commit$([ "$count" = 1 ] || echo s)"
fi

run="$dir/runs/$(date -u +%Y%m%dT%H%M%SZ)-$short"
mkdir -p "$run"
tmp="${RUNNER_TEMP:-/var/tmp}/jk-sh-perf.$$" # short: sockets are made under it
mkdir -p "$tmp"
trap 'rm -rf "$tmp"' EXIT
covered >"$run/range.txt"

export JK_FORGE_CLI=0
PATH=$(printf '%s' "$PATH" | tr ':' '\n' | grep -v "^$HOME/\.jk" | paste -sd: -)
export PATH
unset JK_HOME JK_STORE_DIR JK_M2_LOCAL

load() { cut -d' ' -f1-3 /proc/loadavg 2>/dev/null || uptime 2>/dev/null || true; }
echo "selfhost-perf: covers $span:"
sed 's/^/  /' "$run/range.txt"
# The share of the last minute in which every task that wanted the disk was waiting for it (Linux's
# pressure figures; empty where the kernel has none). A wall measured through a stalled disk says
# nothing about the commits: a weekly trim doubled the cold build's on an idle machine.
stalled() { awk '$1 == "full" { sub("avg60=", "", $3); print $3 }' /proc/pressure/io 2>/dev/null || true; }
busydisk() { s=$(stalled); [ -n "$s" ] && awk -v s="$s" 'BEGIN { exit !(s >= 10) }'; }
# What ran before this (a gate's suites, the pack built twice) leaves writes behind that would be
# paid for during the run: they go out first, and the disk gets five minutes to settle.
sync
for _ in $(seq 30); do
  busydisk || break
  sleep 10
done
echo "selfhost-perf: load $(load), disk stalled $(stalled)%, $(date +%T), run kept in $run"
if busydisk; then
  echo "selfhost-perf: NOT MEASURED: the disk was stalled $(stalled)% of the last minute (/proc/pressure/io, limit 10%): something else is writing or trimming it; run again when it is quiet" >&2
  exit 3
fi

lock=()
if [ -n "${JK_GATE_SELFHOST_LOCK:-}" ]; then lock=(flock "$JK_GATE_SELFHOST_LOCK"); fi
start=$(date +%s)
rc=0
env TMPDIR="$tmp" JK_E2E_SELFHOST=1 JK_E2E_SELFHOST_PERF=1 JK_E2E_NETWORK=1 \
  JK_E2E_METRICS="$run/metrics.jsonl" "${lock[@]}" \
  go test ./e2e -count=1 -run 'TestSelfHostJavaTree$' -v -timeout 40m >"$run/test.log" 2>&1 </dev/null || rc=$?
echo "selfhost-perf: test rc=$rc, $(($(date +%s) - start)) s, load $(load), disk stalled $(stalled)%"
if busydisk; then
  echo "selfhost-perf: the disk was stalled $(stalled)% of the run's last minute: a wall over its limit below may be the machine's; run again when it is quiet"
fi
if [ "$rc" -ne 0 ]; then
  grep -hE '^[[:space:]]*--- FAIL: |_test\.go:[0-9]+: ' "$run/test.log" | tail -n 30 | sed 's/^/  /'
  # A jk that failed says why on the lines below the test's own: the job's machine is gone after it.
  echo "selfhost-perf: the end of the test's log:"
  tail -n 80 "$run/test.log" | cut -c1-400 | sed 's/^/  | /'
fi
# The budgets, judged whether or not the test passed: a step that ran was measured.
prc=0
if [ -s "$run/metrics.jsonl" ]; then
  go run ./e2e/perfgate -measured -budgets "$budgets" "$run/metrics.jsonl" >"$run/perfgate.txt" 2>&1 || prc=$?
else
  echo "no metrics were recorded" >"$run/perfgate.txt"
  prc=1
fi
cat "$run/perfgate.txt"

if [ "$rc" -ne 0 ] || [ "$prc" -ne 0 ]; then
  echo "selfhost-perf: FAILED over $span: the regression is among these commits (run in $run)" | tee "$run/verdict"
  exit 1
fi
echo "$tip" >"$dir/last-tip"
echo "selfhost-perf: passed over $span (run in $run)" | tee "$run/verdict"
