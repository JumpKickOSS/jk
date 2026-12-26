#!/usr/bin/env bash
# Tests that remote-check.sh and session-series.sh refuse a --name (and --work) that is not one
# plain directory name before they reach the other host. checks.sh runs it.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
work=$(mktemp -d "${TMPDIR:-${RUNNER_TEMP:-/var/tmp}}/jk-name-test.XXXXXX") || exit 2
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin"
printf '#!/bin/sh\necho "$@" >>"%s/reached"\nexit 1\n' "$work" >"$work/bin/ssh"
chmod +x "$work/bin/ssh"
rc=0
refused() { # <what> <command...>
  local what=$1 got
  shift
  rm -f "$work/reached"
  PATH="$work/bin:$PATH" "$@" >"$work/out" 2>&1
  got=$?
  if [ "$got" != 2 ] || [ -e "$work/reached" ]; then
    echo "name-test: $what: exit $got, want 2 and no ssh; ssh was given: $(cat "$work/reached" 2>/dev/null)"
    rc=1
  fi
}
# shellcheck disable=SC2016 # a name with $(...) in it, as given
for name in "" .. ../x "a b" "/etc" "-rf" 'x;y' 'a$(id)' '*'; do
  refused "remote-check.sh --name '$name'" scripts/remote-check.sh --name "$name" host.invalid
  refused "session-series.sh clean --name '$name'" scripts/session-series.sh clean host.invalid --name "$name"
done
refused "session-series.sh fetch --work '../x'" scripts/session-series.sh fetch host.invalid --work ../x
# A plain name is not refused: the script goes on to the host.
PATH="$work/bin:$PATH" scripts/session-series.sh clean host.invalid --name series-1.a_b >/dev/null 2>&1
grep -q 'rm -rf /var/tmp/series-1.a_b;' "$work/reached" || { echo "name-test: a plain name did not reach the host"; rc=1; }
[ "$rc" = 0 ] && echo "name-test: passed"
exit "$rc"
