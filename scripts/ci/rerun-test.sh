#!/usr/bin/env bash
# rerun.sh over recorded runs of ci (testdata/rerun: their jobs and annotations as the API gave
# them) with a gh that answers from them: which are run again, which never, and when it stops.
set -euo pipefail
cd "$(dirname "$0")"
command -v jq >/dev/null || { echo "rerun-test: no jq on this machine: skipped"; exit 0; }
tmp=$(mktemp -d "${TMPDIR:-/var/tmp}/jk-rerun-test.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
cat >"$tmp/gh" <<'G'
#!/usr/bin/env bash
if [ "$1 $2" = "run rerun" ]; then echo "$*" >>"$CASE/reruns"; exit 0; fi
q="" url=""
while [ $# -gt 0 ]; do
  case "$1" in --jq) q=$2; shift ;; api | --paginate) ;; *) url=$1 ;; esac
  shift
done
case "$url" in
  */check-runs/*/annotations) id=${url%/annotations}; jq "[.[] | select(.id == ${id##*/}) | .annotations[]? | {message: .}]" "$CASE/jobs.json" ;;
  */jobs\?*) jq '{jobs: [.[] | .steps = [range(.steps)]]}' "$CASE/jobs.json" ;;
  *) echo "{\"run_attempt\": $ATTEMPT}" ;;
esac | jq -c "$q"
G
chmod +x "$tmp/gh"
fail=0
# check NAME JOBS ATTEMPT WANT_RERUNS WANT_EXIT WANT_SAID
check() {
  local out code=0 n=0
  mkdir -p "$tmp/$1"
  printf '%s\n' "$2" >"$tmp/$1/jobs.json"
  out=$(PATH="$tmp:$PATH" CASE="$tmp/$1" ATTEMPT=$3 GITHUB_REPOSITORY=o/r bash ./rerun.sh 7 2>&1) || code=$?
  [ ! -f "$tmp/$1/reruns" ] || n=$(grep -c '^run rerun 7 --failed' "$tmp/$1/reruns")
  if [ "$n" != "$4" ] || [ "$code" != "$5" ] || [[ "$out" != *"$6"* ]]; then
    echo "rerun-test: $1: $n reruns, exit $code, want $4 and $5, saying \"$6\":"$'\n'"$out"
    fail=1
  fi
}
for f in testdata/rerun/lost-*.json; do
  check "$(basename "$f" .json)" "$(cat "$f")" 1 1 0 "rerun: no runner came for macos-latest / "
done
for f in testdata/rerun/failed-*.json; do
  check "$(basename "$f" .json)" "$(cat "$f")" 1 0 0 "and not for want of a runner"
done
lost=$(cat testdata/rerun/lost-51763437760.json)
check second "$lost" 2 1 0 "rerun:"
check third "$lost" 3 0 1 "not asked for again"
check beside-a-failure "$(jq '.[0].conclusion = "failure"' <<<"$lost")" 1 0 0 "ended failure"
check beside-a-timeout "$(jq '.[0].conclusion = "timed_out"' <<<"$lost")" 1 0 0 "ended timed_out"
# A run a newer push replaced: its waiting jobs are cancelled the same way, with no such annotation.
check superseded "$(jq 'map(del(.annotations))' <<<"$lost")" 1 0 0 "ended cancelled"
check cancelled-at-work "$(jq 'map(if .conclusion == "cancelled" then .steps = 4 | .runner_name = "GitHub Actions 3" else . end)' <<<"$lost")" 1 0 0 "ended cancelled"
check passed "$(jq 'map(select(.conclusion == "success"))' <<<"$lost")" 1 0 0 "no job failed"
check nothing '[]' 1 0 0 "no jobs"
[ "$fail" = 0 ] || exit 1
echo "rerun-test: passed"
