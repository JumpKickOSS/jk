#!/usr/bin/env bash
# Tests the merge gate's verdict (gate.sh) in a throwaway repository whose stages are stubs: a stage
# that dies before it says how it ended fails the gate, and so do the stages after it in its lane,
# which never ran. checks.sh runs it on Linux.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
work=$(mktemp -d "${TMPDIR:-${RUNNER_TEMP:-/var/tmp}}/jk-gate-test.XXXXXX") || exit 2
trap 'rm -rf "$work"' EXIT
repo="$work/repo"
mkdir -p "$repo/scripts/ci" "$repo/packs/java"
cp scripts/ci/gate.sh scripts/ci/run-tmp.sh scripts/ci/expected-skips.txt "$repo/scripts/ci/"
stub() { # <script> <line...>
  local f="$repo/$1"
  shift
  printf '#!/usr/bin/env bash\n' >"$f"
  printf '%s\n' "$@" >>"$f"
  chmod +x "$f"
}
stub packs/java/build-home.sh 'exit 0'
stub scripts/ci/units.sh 'echo "units: ran"'
stub scripts/ci/starved.sh 'exit 0'
git -C "$repo" init -q
git -C "$repo" add -A
git -C "$repo" -c user.name=t -c user.email=t@example.invalid -c core.hooksPath=/dev/null commit -qm t

rc=0
# gate <expected exit> <expected last line, a pattern> <name>: the stub repository's gate over checks,
# units (one lane) and starved (after the lanes).
gate() {
  local got
  # A run inside the gate itself inherits its variables: only these reach this one.
  env -u JK_GATE_BASE -u JK_GATE_SELFHOST_LOCK JK_PACK_BUILD_HOME="$work/home" JK_GATE_LOGS="$work/logs" \
    JK_GATE_TMP="$work/tmp" JK_GATE_STATE="$work/state" "$repo/scripts/ci/gate.sh" checks units starved >"$work/out" 2>&1
  got=$?
  if [ "$got" != "$1" ] || ! tail -n 1 "$work/out" | grep -qE "$2"; then
    echo "gate-test: $3: exit $got, want $1 and a last line like: $2"
    sed 's/^/  /' "$work/out"
    rc=1
  fi
}
commit() { git -C "$repo" -c user.name=t -c user.email=t@example.invalid -c core.hooksPath=/dev/null commit -qam "$1"; }

stub scripts/ci/checks.sh 'echo "checks: ran"'
git -C "$repo" add -A && commit passes
gate 0 '^gate: all passed' 'every stage passes'

stub scripts/ci/checks.sh 'exit 3'
commit fails
gate 1 '^gate: FAILED: checks, ' 'a stage fails'

# The stage's own shell is the lane's: killed, it writes no status, and units never starts.
# shellcheck disable=SC2016 # the stub's own $PPID
stub scripts/ci/checks.sh 'kill -9 $PPID'
commit dies
gate 1 '^gate: FAILED: checks \(never said how it ended\) units \(never said how it ended\), ' "a stage's shell is killed"

# The same end from inside the shell: an unset variable in a stage's function.
stub scripts/ci/checks.sh 'exit 0'
# shellcheck disable=SC2016 # the gate's own variable
sed -i 's|^stage_checks() .*|stage_checks() { echo "$no_such_variable"; }|' "$repo/scripts/ci/gate.sh"
commit unset
gate 1 '^gate: FAILED: checks \(never said how it ended\) units \(never said how it ended\), ' 'a stage reads an unset variable'

[ "$rc" = 0 ] && echo "gate-test: passed"
exit "$rc"
