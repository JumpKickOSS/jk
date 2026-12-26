#!/usr/bin/env bash
# The dashboard in a real browser (the merge gate's browser stage): Playwright (web/e2e) against a
# real jkd in a private home, with a small Go project and, where the Java pack is assembled, a Java
# one. It wants what scripts/ci/web.sh leaves: web/node_modules and web/dist, which the jk it builds
# embeds. Where no browser starts it skips and says why (the last line it prints begins `browser:`).
# Beside it, that jk builds this repository, dashboard and all, and the jk it built serves the page
# (npm's packages come from the network).
#
#   scripts/ci/browser.sh
#
# The browser is Playwright's own Chromium, else an installed Chrome, Chromium or Edge. The same
# script runs by hand on macOS and, from a Git Bash that is not elevated, on Windows.
#
#   JK_E2E_BROWSER       another browser: `firefox`, or the path of a Chromium
#   JK_E2E_BROWSER_RUN   only the tests whose names match (Playwright's --grep)
#   JK_E2E_BROWSER_OUT   where the screenshots and traces of failed tests are kept
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
log=$(mktemp "${TMPDIR:-${RUNNER_TEMP:-/var/tmp}}/jk-browser.XXXXXX") || exit 2
trap 'rm -f "$log"' EXIT
JK_FORGE_CLI=0 go test -tags browser ./e2e -run '^(TestDashboardInABrowser|TestJkBuildsItselfWithItsDashboard)$' -count=1 -v -timeout 25m 2>&1 | tee "$log"
rc=${PIPESTATUS[0]}
if [ "$rc" -ne 0 ]; then
  echo "browser: FAILED"
elif grep -q -- '^--- SKIP: TestDashboardInABrowser' "$log"; then
  # With -v, what a test says comes before how it ended.
  echo "browser: skipped: $(sed -n 's/^ *browser_test\.go:[0-9]*: //p' "$log" | tail -n 1)"
else
  passed=$(grep -oE '^ *[0-9]+ passed' "$log" | awk '{ n += $1 } END { print n + 0 }')
  if grep -q -- '^    --- SKIP: TestDashboardInABrowser/Java' "$log"; then echo "browser: $passed passed; the Java project skipped (its reason is above)"; else echo "browser: $passed passed"; fi
fi
exit "$rc"
