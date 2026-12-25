# shellcheck shell=bash
# A temporary directory per gate run, sourced by gate.sh. A run that is killed runs no trap, and
# what it left (Go build directories, tests' homes, a cross-built tree) was nobody's to remove: 19
# GB in three days on one machine (JK-0YR94).
#
#   run_tmp_open <base>    removes from <base> what dead runs left, makes this run's directory there
#                          and sets run_tmp to it and run_tmp_fd to the descriptor that marks it live
#   run_tmp_close          removes it, when the run's children have ended
#   run_tmp_abandon        for a run that is stopped early: removes it unless a child still uses it
#
# A run is live while its directory's lock file is locked. The lock is the kernel's and every child
# inherits it (into the sandbox's PID namespace too), so it is free once the last process of the
# run has ended, however it ended: a killed gate's suite that still runs keeps its files. A child
# meant to outlive the run (the build home's daemon) is started with the descriptor closed.
#
# Only a directory that holds the lock file is ever removed: <base> may hold other things. Without
# flock (macOS) nothing says which runs are live, so none but the run's own is removed.

run_tmp=""
run_tmp_fd=""
run_tmp_mark=.gate-run

# _run_tmp_remove <dir>: a module cache or a test may leave directories without write permission.
_run_tmp_remove() {
  rm -rf "$1" 2>/dev/null && return 0
  find "$1" -type d ! -perm -u+w -exec chmod u+w {} + 2>/dev/null
  rm -rf "$1"
}

# _run_tmp_reap <dir>: removes a run's directory when no process holds its lock.
_run_tmp_reap() {
  local fd
  [ ! -L "$1" ] && [ -f "$1/$run_tmp_mark" ] || return 0
  { exec {fd}<"$1/$run_tmp_mark"; } 2>/dev/null || return 0
  if flock -n "$fd"; then _run_tmp_remove "$1"; fi
  exec {fd}<&-
}

run_tmp_open() {
  local base=$1 guard="" d
  mkdir -p "$base" || return 1
  if command -v flock >/dev/null 2>&1; then
    # One run at a time makes or reaps directories: none is seen between being made and locked.
    exec {guard}>"$base/.gate-runs.lock" || return 1
    flock "$guard" || return 1
    for d in "$base"/g?????; do _run_tmp_reap "$d"; done
  fi
  # Short: tests make Unix sockets under it.
  run_tmp=$(mktemp -d "$base/gXXXXX") || return 1
  exec {run_tmp_fd}>"$run_tmp/$run_tmp_mark" || return 1
  if [ -n "$guard" ]; then
    flock -n "$run_tmp_fd" || return 1
    exec {guard}>&-
  fi
}

run_tmp_close() {
  [ -n "$run_tmp" ] || return 0
  exec {run_tmp_fd}>&-
  _run_tmp_remove "$run_tmp"
  run_tmp=""
}

run_tmp_abandon() {
  [ -n "$run_tmp" ] || return 0
  exec {run_tmp_fd}>&-
  if command -v flock >/dev/null 2>&1; then _run_tmp_reap "$run_tmp"; fi
  run_tmp=""
}
