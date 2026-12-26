#!/usr/bin/env bash
# Runs a CI run's lost jobs again: those GitHub cancelled because no hosted runner took them. A run
# in which any job failed, was cancelled by someone or timed out is left alone, whatever else was
# lost in it: only a run with no fault but the missing runner is asked for again, at most until its
# third attempt. .github/workflows/rerun.yml calls it when a ci run ends.
#
#   scripts/ci/rerun.sh RUN_ID [--dry-run]
#
# Needs gh (GH_TOKEN with actions: write, checks: read; --dry-run only reads) and GITHUB_REPOSITORY.
set -euo pipefail
cd "$(dirname "$0")"
run="${1:?usage: rerun.sh RUN_ID [--dry-run]}"
most=3
repo="${GITHUB_REPOSITORY:?the repository, owner/name}"
[[ "$run" =~ ^[0-9]+$ ]] || { echo "rerun.sh: $run is not a run id" >&2; exit 2; }

attempt=$(gh api "repos/$repo/actions/runs/$run" --jq .run_attempt)
jobs=$(gh api --paginate "repos/$repo/actions/runs/$run/attempts/$attempt/jobs?per_page=100" \
  --jq '.jobs[] | {id, name, conclusion, runner_name, steps: (.steps | length)}' | jq -s .)
# The reason is an annotation of the job's check run; read for the jobs that never started alone.
for id in $(jq -r '.[] | select(.conclusion == "cancelled" and .steps == 0) | .id' <<<"$jobs"); do
  notes=$(gh api "repos/$repo/check-runs/$id/annotations" --jq '[.[].message]')
  jobs=$(jq --argjson id "$id" --argjson notes "$notes" 'map(if .id == $id then .annotations = $notes else . end)' <<<"$jobs")
done
say=$(jq -r -f rerun.jq <<<"$jobs")
echo "run $run, attempt $attempt: $say"
case "$say" in
  rerun:*) ;;
  *) exit 0 ;;
esac
if [ "$attempt" -ge "$most" ]; then
  echo "run $run: $attempt attempts made, not asked for again: run it by hand"
  exit 1
fi
[ "${2:-}" != --dry-run ] || exit 0
gh run rerun "$run" --failed --repo "$repo"
