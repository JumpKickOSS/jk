#!/usr/bin/env bash
# The table test of scripts/ci/affected.sh: each recorded change (scripts/ci/testdata/affected.txt,
# the files of the last merges on main and a few made-up ones) must choose exactly the stages the
# table says, and those must include every stage whose tests reach one of its files: a file Go
# compiles or embeds into a package the stage's tests depend on (go list -deps -test), or one under
# the testdata of a package the stage tests. checks.sh runs it.
#
#   scripts/ci/affected-test.sh
#
# The table: a line "case <name>", then a line "file <path>" per file, then "want <stage>...".
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2

table=scripts/ci/testdata/affected.txt
work=$(mktemp -d "${TMPDIR:-${RUNNER_TEMP:-/var/tmp}}/jk-affected-test.XXXXXX") || exit 2
trap 'rm -rf "$work"' EXIT
module=$(go list -m) || exit 2

# reach <name> <package...>: every file of this module the packages' tests are built from, one per
# line, relative to the root, into $work/<name>.
reach() {
  local name=$1 root
  shift
  root=$(pwd)
  {
    # shellcheck disable=SC2016 # Go's template
    go list -deps -test -f '{{if .Module}}{{if eq .Module.Path "'"$module"'"}}{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}
{{end}}{{range .TestGoFiles}}{{$d}}/{{.}}
{{end}}{{range .XTestGoFiles}}{{$d}}/{{.}}
{{end}}{{range .EmbedFiles}}{{$d}}/{{.}}
{{end}}{{range .TestEmbedFiles}}{{$d}}/{{.}}
{{end}}{{end}}{{end}}' "$@" | sed -n "s|^$root/||p"
    go list -f '{{.Dir}}' "$@" | sed "s|^$root/||" | while IFS= read -r d; do git ls-files -- "$d/testdata"; done
  } | sort -u >"$work/$name"
}
units=$(go list ./... | grep -v '/e2e$')
# shellcheck disable=SC2086 # one package per word is wanted
reach checks $units
reach suites ./e2e ./packs/java/...
reach longtmp ./cmd/jk ./internal/tui/... ./e2e
reach selfhost ./e2e
# The Windows unit lane's packages, as remote-windows.sh names them.
# shellcheck disable=SC2046 # one package per word is wanted
reach windows $(sed -n '/^units=(/,/)/p' scripts/ci/remote-windows.sh | tr -d '()' | sed 's/^units=//' | tr ' ' '\n' | grep . | sed 's|^|./|')

fail=0
cases=0
check() { # <name> <files> <want>
  local name=$1 files=$2 want=$3 got s f
  cases=$((cases + 1))
  got=$(printf '%s\n' "$files" | scripts/ci/affected.sh --files | cut -f1 | tr '\n' ' ' | sed 's/ $//')
  if [ "$got" != "$want" ]; then
    echo "affected-test: $name: chose '$got', the table says '$want'"
    fail=1
  fi
  printf '%s\n' "$files" | sort -u >"$work/case"
  for s in checks suites longtmp selfhost windows; do
    case " $got " in *" $s "*) continue ;; esac
    for f in $(comm -12 "$work/case" "$work/$s"); do
      echo "affected-test: $name: $f is in $s's tests (go list -deps -test), and $s was not chosen"
      fail=1
    done
  done
}

name="" files="" n=0
while IFS= read -r line; do
  case "$line" in
  "case "*) name=${line#case }; files="" ;;
  "file "*) files="${files:+$files
}${line#file }" ;;
  "want "*) check "$name" "$files" "${line#want }"; n=$((n + 1)) ;;
  "" | "#"*) ;;
  *) echo "affected-test: $table: a line not understood: $line"; fail=1 ;;
  esac
done <"$table"
[ "$n" -gt 0 ] || { echo "affected-test: no case in $table"; fail=1; }
if [ "$fail" -ne 0 ]; then
  echo "affected-test: FAILED"
  exit 1
fi
echo "affected-test: $cases cases passed"
