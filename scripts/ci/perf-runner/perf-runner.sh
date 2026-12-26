#!/usr/bin/env bash
# Runs CI's self-host and performance job on this machine, when one waits. perf-runner.timer starts
# it every ten minutes; with no job waiting it ends at once.
#
# The repository is public, so no runner stands registered for a stranger's pull request to reach.
# This looks for a queued job with the label in a daily or requested run of ci.yml on main, and only
# then registers a runner that takes one job and is gone (GitHub's just-in-time configuration). Any
# other queued job with the label stops it: nothing is registered while one waits. The job runs in a
# container with directories of its own, deleted after it: no home, no key, no socket of this machine.
#
#   JK_PERF_LABEL       the label (default jk-perf): the repository variable JK_PERF_RUNNER's value
#   JK_PERF_REPO        default JumpKickOSS/jk
#   JK_PERF_WORK        where a job's directories are made (default /var/tmp/jk-perf-runner)
#   JK_PERF_LOCK        held while the job runs, so that nothing measured shares the machine with a
#                       gate (default /var/tmp/jkd-heavy.lock)
#   JK_PERF_DRY_RUN=1   say what waits and stop
#
# Needs gh logged in with write access to the repository, podman (rootless) and jq.
set -euo pipefail
label=${JK_PERF_LABEL:-jk-perf}
repo=${JK_PERF_REPO:-JumpKickOSS/jk}
work=${JK_PERF_WORK:-/var/tmp/jk-perf-runner}
lock=${JK_PERF_LOCK:-/var/tmp/jkd-heavy.lock}
here=$(cd "$(dirname "$0")" && pwd)

# waiting: "<run> <trusted> <event> <branch>" of every run with a queued job that has the label.
waiting() {
  local status id trusted event branch
  for status in queued in_progress; do
    gh api "repos/$repo/actions/runs?status=$status&per_page=100" --jq ".workflow_runs[]
      | [.id, (.path == \".github/workflows/ci.yml\" and .head_branch == \"main\"
               and .head_repository.full_name == \"$repo\"
               and (.event == \"schedule\" or .event == \"workflow_dispatch\")), .event, .head_branch] | @tsv" || exit 1
  done | sort -u | while IFS=$'\t' read -r id trusted event branch; do
    n=$(gh api "repos/$repo/actions/runs/$id/jobs?per_page=100" \
      --jq "[.jobs[] | select(.status == \"queued\" and (.labels | index(\"$label\")))] | length") || exit 1
    if [ "$n" -gt 0 ]; then printf '%s %s %s %s\n' "$id" "$trusted" "$event" "$branch"; fi
  done
}
# ready: 0 when only trusted runs wait, 1 when none does; another run that waits ends the script.
ready() {
  local w
  w=$(waiting) || { echo "perf-runner: GitHub did not answer" >&2; exit 1; }
  if [ -z "$w" ]; then return 1; fi
  printf 'perf-runner: waiting: %s\n' "$w"
  if printf '%s\n' "$w" | awk '$2 != "true" { bad = 1 } END { exit !bad }'; then
    echo "perf-runner: a run that is not main's daily or requested one asks for $label; no runner is registered while it waits: cancel it" >&2
    exit 1
  fi
}

ready || exit 0
[ "${JK_PERF_DRY_RUN:-}" != 1 ] || exit 0
podman build -q --pull=missing -t jk-perf-runner "$here" >/dev/null # the base is pinned by digest
image=$(sed -n 's/^FROM //p' "$here/Containerfile")
echo "perf-runner: image $image"

exec 9>>"$lock"
echo "perf-runner: waiting for $lock"
flock 9
ready || exit 0 # what waited may have been cancelled meanwhile

mkdir -p "$work"
job=$(mktemp -d "$work/job.XXXXXX")
trap 'chmod -R u+w "$job"; rm -rf "$job"' EXIT
mkdir "$job/work" "$job/jkb" "$job/tmp"
# The configuration is a credential for this one job: in the environment, never in an argument.
ACTIONS_RUNNER_INPUT_JITCONFIG=$(gh api -X POST "repos/$repo/actions/runners/generate-jitconfig" \
  -f "name=$label-$(date -u +%Y%m%dT%H%M%S)" -F runner_group_id=1 -f "labels[]=$label" -f work_folder=/home/runner/work \
  --jq .encoded_jit_config)
export ACTIONS_RUNNER_INPUT_JITCONFIG
# The pack's build home and the work folder sit where the hosted jobs that saved that home to CI's
# cache have them, on the file system of the job's temporary files: the cache keeps the home's path
# relative to the checkout (../../../jkb), so from a work folder at another depth it cannot be
# restored. Two hours and a half: the job's own limit is two.
rc=0
timeout --kill-after=60 9000 podman run --rm --name "jk-perf-runner-$$" --init \
  --userns=keep-id:uid=1001,gid=1001 --cap-drop=all --security-opt=no-new-privileges \
  --security-opt=label=disable --pids-limit=16384 --ulimit=nofile=65536:65536 --memory=24g --memory-swap=24g \
  -e ACTIONS_RUNNER_INPUT_JITCONFIG -e "JK_PERF_IMAGE=$image" \
  -v "$job/work:/home/runner/work" -v "$job/jkb:/home/runner/jkb" -v "$job/tmp:/var/tmp" \
  jk-perf-runner /home/runner/run.sh 9>&- || rc=$?
echo "perf-runner: the runner ended with $rc"
exit "$rc"
