#!/usr/bin/env bash
# The checks every push and pull request runs on Linux, and the daily run also on macOS and
# Windows (CI's checks and platforms jobs):
# format, vet (on Linux also for the other two platforms), race tests in short mode (every package
# but the end-to-end one), the third-party notices up to date, the release scripts' fixture tests,
# the merge gate's path map (scripts/ci/affected-test.sh) and its temporary directories
# (scripts/ci/run-tmp-test.sh), the tests that stand beside the scripts they test (step_scripts), the
# performance budgets' limit moves (perfgate -moves), Go code no executable reaches
# (scripts/ci/deadcode), shellcheck over every shell script, actionlint
# over the workflows where it is installed, and the installers' syntax.
# The race tests run in the foreground; the other steps run beside them, and each one's output is
# printed whole, in a fixed order, once the tests are done. The script fails when any step failed
# and names each failed step.
# Run it from the repository root; it runs the same on a workstation.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2

out=$(mktemp -d "${TMPDIR:-${RUNNER_TEMP:-/var/tmp}}/jk-checks.XXXXXX") || exit 2
trap 'rm -rf "$out"' EXIT

step_gofmt() {
  local unformatted
  unformatted=$(gofmt -l .) || return 1
  if [ -n "$unformatted" ]; then
    printf 'not gofmt-ed:\n%s\n' "$unformatted"
    return 1
  fi
}

step_vet() {
  go vet ./... || return 1
  if [ "$(go env GOOS)" = linux ]; then
    GOOS=windows go vet ./... || return 1
    GOOS=darwin go vet ./... || return 1
    go vet -tags bench ./e2e || return 1 # the measurements behind //go:build bench keep compiling
    go vet -tags browser ./e2e || return 1 # and so does what scripts/ci/browser.sh runs
  fi
}

step_notices() {
  go run ./internal/release/cmd/jk-dist notices -check || return 1
  # A tracked file carrying the Apache Software Foundation's licence header, outside the vendored
  # directories whose notices the line above checks, is named by its file name in NOTICE.
  local f missing=0
  while IFS= read -r f; do
    if ! grep -qF "$(basename "$f")" NOTICE; then
      echo "NOTICE does not name $f, which carries the Apache Software Foundation's licence header"
      missing=1
    fi
  done < <(git grep -l -I 'Licensed to the Apache Software Foundatio[n]' -- . ':!web/licenses' ':!packs/sql/pgwasm/licenses' ':!THIRD_PARTY_NOTICES.md')
  [ "$missing" = 0 ]
}

# channels.sh (the tap's formula and the bucket's manifest from a release) on a fixture release.
step_release_scripts() { scripts/release/channels-test.sh; }

# The merge gate's path map (scripts/ci/affected.sh) over its recorded changes, against what the
# stages' tests reach. On Linux only: it reads go list's directories as this shell's paths.
step_affected() {
  if [ "$(go env GOOS)" = linux ]; then
    scripts/ci/affected-test.sh
  else
    echo "not on Linux: the merge gate's path map not tested here"
  fi
}

# The merge gate's directory per run (scripts/ci/run-tmp.sh): what removes it, and what must not.
step_run_tmp() { scripts/ci/run-tmp-test.sh; }

# The scripts' own tests: each prints "<name>-test: passed".
step_scripts() {
  local rc=0
  scripts/remote-check/name-test.sh || rc=1
  if [ "$(go env GOOS)" = linux ]; then # what runs on CI's Linux machines alone
    scripts/ci/rerun-test.sh || rc=1
    scripts/ci/gate-test.sh || rc=1
  fi
  return "$rc"
}

# A performance limit moves only in a commit of its own, touching only e2e/perf-budgets.toml and
# e2e/BENCH.md, with a new dated reason (AGENTS.md, "Performance budgets"): perfgate -moves over
# the commits since the merge base with JK_GATE_BASE (default origin/main). A clone without that
# history (CI's shallow checkout) says so and checks nothing.
step_budgets() {
  local base=${JK_GATE_BASE:-origin/main}
  if ! git merge-base "$base" HEAD >/dev/null 2>&1; then
    echo "no merge base with $base: the budgets' limit moves not checked here"
    return 0
  fi
  go run ./e2e/perfgate -moves "$base"
}

# Go functions no executable reaches on any of the three systems, against the allow list, which only
# shrinks: against the merge base as the budgets are. On Linux only: it analyzes for all three.
step_deadcode() {
  [ "$(go env GOOS)" = linux ] || return 0
  local base=${JK_GATE_BASE:-origin/main}
  git merge-base "$base" HEAD >/dev/null 2>&1 || base=
  go run ./scripts/ci/deadcode -base "$base"
}

# Every shell script but the Java tree's, the records of finished experiments, and the files a test
# reads as data.
step_shellcheck() {
  if ! command -v shellcheck >/dev/null 2>&1; then
    echo "no shellcheck: the shell scripts not checked"
    return 0
  fi
  git ls-files -z -- '*.sh' ':!packs/java/jvm' ':!docs' ':!spikes' ':!*/testdata/*' ':!e2e/agentbench/tasks' |
    xargs -0 shellcheck
}

step_workflows() {
  if ! command -v actionlint >/dev/null 2>&1; then
    echo "no actionlint: the workflows not checked"
    return 0
  fi
  actionlint
}

step_installers() {
  sh -n install.sh || return 1
  if command -v pwsh >/dev/null 2>&1 && pwsh -NoProfile -NonInteractive -Command exit >/dev/null 2>&1; then
    # shellcheck disable=SC2016 # PowerShell's own $variables
    pwsh -NoProfile -NonInteractive -Command '
      $errs = $null
      [System.Management.Automation.Language.Parser]::ParseFile((Resolve-Path "install.ps1"), [ref]$null, [ref]$errs) | Out-Null
      if ($errs.Count -gt 0) { $errs | ForEach-Object { Write-Error $_.ToString() }; exit 1 }
      "install.ps1 parses"' || return 1
  else
    echo "no pwsh that starts: install.ps1 not parsed"
  fi
}

# Every step but the tests, in the order their output is printed.
steps=(gofmt vet notices release_scripts affected run_tmp scripts budgets deadcode shellcheck workflows installers)
pids=()
for s in "${steps[@]}"; do
  "step_$s" >"$out/$s.log" 2>&1 </dev/null &
  pids+=($!)
done

failed=()

printf '== go test -race -short\n'
# A race-built process sleeps a second when it exits; every helper a test binary starts as itself
# (pack hosts, workers, probes) paid it.
export GORACE="${GORACE:-atexit_sleep_ms=0}"
# The end-to-end package (not its helper packages) is not here: the race detector checks the test
# binary only, and the jk it starts (client, daemon and cache program) is built without it
# (e2e/harness_test.go's TestMain). It runs in the merge gate's suites stage and CI's e2e job.
pkgs=$(go list ./... | grep -v '/e2e$') || { echo "go list failed" >&2; failed+=("go list"); }
# -race needs cgo; a runner without a C compiler runs the tests without it, and says so.
race=(-race)
if ! { CGO_ENABLED=1 go env CC >/dev/null 2>&1 && command -v "$(CGO_ENABLED=1 go env CC | cut -d' ' -f1)" >/dev/null 2>&1; }; then
  echo "no C compiler for -race: running without it" >&2
  race=()
fi
if [ -n "${pkgs:-}" ]; then
  # shellcheck disable=SC2086
  go test "${race[@]}" -short $pkgs || failed+=("go test")
fi

for i in "${!steps[@]}"; do
  s=${steps[$i]}
  rc=0
  wait "${pids[$i]}" || rc=$?
  printf '\n== %s (rc=%d)\n' "${s//_/ }" "$rc"
  cat "$out/$s.log"
  [ "$rc" -eq 0 ] || failed+=("${s//_/ }")
done

if [ ${#failed[@]} -gt 0 ]; then
  printf '\nchecks: FAILED: %s\n' "$(IFS=,; echo "${failed[*]}")" >&2
  exit 1
fi
printf '\nchecks: all passed\n'
