#!/usr/bin/env bash
# The checks every push and pull request runs on Linux, and the daily run also on macOS and
# Windows (CI's checks and platforms jobs):
# format, vet (on Linux also for the other two platforms), race tests in short mode, the
# third-party notices up to date, the release scripts' fixture tests, and the installers' syntax.
# Run it from the repository root; it runs the same on a workstation.
set -euo pipefail
cd "$(dirname "$0")/../.."

step() { printf '\n== %s\n' "$*"; }

step gofmt
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
  printf 'not gofmt-ed:\n%s\n' "$unformatted" >&2
  exit 1
fi

step go vet
go vet ./...
if [ "$(go env GOOS)" = linux ]; then
  GOOS=windows go vet ./...
  GOOS=darwin go vet ./...
fi

step "go test -race -short"
# JK_CHECKS_SKIP_E2E=1 (CI's push-time job) leaves the end-to-end package out: it starts real
# daemons and took ten minutes on a hosted runner. The daily jobs and a workstation run it.
pkgs=./...
if [ "${JK_CHECKS_SKIP_E2E:-}" = 1 ]; then
  # shellcheck disable=SC2046 # one package per word is wanted
  pkgs=$(go list ./... | grep -v '/e2e$' | grep -v '/e2e/')
fi
# -race needs cgo; a runner without a C compiler runs the tests without it, and says so.
if CGO_ENABLED=1 go env CC >/dev/null 2>&1 && command -v "$(CGO_ENABLED=1 go env CC | cut -d' ' -f1)" >/dev/null 2>&1; then
  # shellcheck disable=SC2086
  go test -race -short $pkgs
else
  echo "no C compiler for -race: running without it" >&2
  # shellcheck disable=SC2086
  go test -short $pkgs
fi

step "third-party notices"
go run ./internal/release/cmd/jk-dist notices -check
# A tracked file carrying the Apache Software Foundation's licence header, outside the vendored
# directories whose notices the line above checks, is named by its file name in NOTICE.
missing=0
while IFS= read -r f; do
  if ! grep -qF "$(basename "$f")" NOTICE; then
    echo "NOTICE does not name $f, which carries the Apache Software Foundation's licence header" >&2
    missing=1
  fi
done < <(git grep -l -I 'Licensed to the Apache Software Foundatio[n]' -- . ':!web/static/vendor' ':!packs/sql/pgwasm/licenses' ':!THIRD_PARTY_NOTICES.md')
[ "$missing" = 0 ]

step "release scripts"
# channels.sh (the tap's formula and the bucket's manifest from a release) on a fixture release.
scripts/release/channels-test.sh

step installers
sh -n install.sh
if command -v shellcheck >/dev/null 2>&1; then
  shellcheck -s sh install.sh
  shellcheck scripts/ci/*.sh scripts/release/*.sh
else
  echo "no shellcheck: install.sh checked for syntax only" >&2
fi
if command -v pwsh >/dev/null 2>&1 && pwsh -NoProfile -NonInteractive -Command exit >/dev/null 2>&1; then
  # shellcheck disable=SC2016 # PowerShell's own $variables
  pwsh -NoProfile -NonInteractive -Command '
    $errs = $null
    [System.Management.Automation.Language.Parser]::ParseFile((Resolve-Path "install.ps1"), [ref]$null, [ref]$errs) | Out-Null
    if ($errs.Count -gt 0) { $errs | ForEach-Object { Write-Error $_.ToString() }; exit 1 }
    "install.ps1 parses"'
else
  echo "no pwsh that starts: install.ps1 not parsed" >&2
fi
