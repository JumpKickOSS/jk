#!/usr/bin/env bash
# Tests run-tmp.sh, the gate's temporary directory per run: a run that ends leaves nothing, what a
# killed run left goes with the next run, and a run beside it, or a killed run's child that still
# runs, keeps its files. checks.sh runs it on Linux.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
command -v flock >/dev/null 2>&1 || { echo "run-tmp-test: no flock here: not tested"; exit 0; }

work=$(mktemp -d "${TMPDIR:-${RUNNER_TEMP:-/var/tmp}}/jk-run-tmp-test.XXXXXX") || exit 2
pids=()
# shellcheck disable=SC2329 # the EXIT trap's
cleanup() {
  [ ${#pids[@]} -eq 0 ] || kill -9 "${pids[@]}" 2>/dev/null
  wait 2>/dev/null
  chmod -R u+w "$work"
  rm -rf "$work"
}
trap cleanup EXIT
base="$work/base"
rc=0
want() { # <what> <expected> <got>
  [ "$2" = "$3" ] || { echo "run-tmp-test: $1: want '$2', got '$3'"; rc=1; }
}
there() { if [ -e "$1" ]; then echo yes; else echo no; fi; }
wait_for() { for _ in $(seq 200); do [ -s "$1" ] && return 0; sleep 0.05; done; echo "run-tmp-test: $1 never came"; exit 1; }
# A run: opens its directory, says which in <out>, then runs the rest of its arguments.
cat >"$work/run.sh" <<'R'
. scripts/ci/run-tmp.sh
trap run_tmp_abandon EXIT
trap 'exit 130' INT TERM
run_tmp_open "$1" || exit 2
mkdir "$run_tmp/ro" && : >"$run_tmp/ro/file" && chmod a-w "$run_tmp/ro"
out=$2
shift 2
"$@"
R
# shellcheck disable=SC2329,SC2154 # run.sh's commands, exported to it: the variables are its own
{
  say() { echo "$run_tmp" >"$out.new" && mv "$out.new" "$out"; }
  ends() { say; run_tmp_close; }
  # The child is found by its pid; the killed run leaves it running.
  leaves() { sleep 60 & echo $! >"$out.child"; say; wait; }
  # As the gate starts what may leave the build home's daemon.
  daemon() { sleep 60 {run_tmp_fd}>&- & echo $! >"$out.child"; say; run_tmp_abandon; }
}
export -f say ends leaves daemon
start() { bash "$work/run.sh" "$base" "$work/$1" "$2" & pids+=($!); }

mkdir -p "$base/gother" "$base/keep"
bash "$work/run.sh" "$base" "$work/a" ends
want "a run that ended, its directory" no "$(there "$(cat "$work/a")")"

start b leaves; b=$!
wait_for "$work/b"
start c leaves
wait_for "$work/c"
bdir=$(cat "$work/b") cdir=$(cat "$work/c")
child=$(cat "$work/b.child")
pids+=("$child" "$(cat "$work/c.child")")
{ kill -9 "$b"; wait "$b"; } 2>/dev/null
bash "$work/run.sh" "$base" "$work/d" ends
want "a killed run whose child still runs, its directory" yes "$(there "$bdir/ro/file")"
want "a run beside it, its directory" yes "$(there "$cdir/ro/file")"

kill -9 "$child"
for _ in $(seq 100); do kill -0 "$child" 2>/dev/null || break; sleep 0.05; done
bash "$work/run.sh" "$base" "$work/e" ends
want "a killed run, all of it gone, its directory after the next run" no "$(there "$bdir")"
want "the run beside it still, its directory" yes "$(there "$cdir/ro/file")"

# Stopped early, a run removes its directory unless a child still uses it.
bash "$work/run.sh" "$base" "$work/f" daemon
pids+=("$(cat "$work/f.child")")
want "a run stopped early, its daemon started without the lock, its directory" no "$(there "$(cat "$work/f")")"
want "what no run made" "yes yes" "$(there "$base/gother") $(there "$base/keep")"
[ "$rc" = 0 ] && echo "run-tmp-test: passed"
exit "$rc"
