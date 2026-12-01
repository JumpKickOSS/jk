#!/usr/bin/env bash
# Prints what a CI job used of the runner's memory: the high-water mark of the cgroup the job's
# processes run in (on a hosted runner, the runner service's: every step and every process a step
# started, the pinned jk's engine and its test JVMs included), and the runner's memory now.
# Informational; always exits 0.
#
#   scripts/ci/job-memory.sh
set -u
cg=$(sed -n 's/^0:://p' /proc/self/cgroup 2>/dev/null)
# A step's shell may sit in a leaf of the runner's group; walk up to the first group with a peak
# that is not this script's own leaf.
d=/sys/fs/cgroup$cg
while [ -n "$cg" ] && [ "$d" != /sys/fs/cgroup ]; do
  case "$d" in
  */system.slice | */user.slice | */init.scope) break ;;
  esac
  if [ -r "$d/memory.peak" ]; then
    echo "job-memory: cgroup ${d#/sys/fs/cgroup} peak $(($(cat "$d/memory.peak") / 1048576)) MiB"
  fi
  d=${d%/*}
done
free -m 2>/dev/null || true
nproc 2>/dev/null || true
exit 0
