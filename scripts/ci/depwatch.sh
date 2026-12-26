#!/usr/bin/env bash
# What jk is made of, against what is known and published today, as one report in Markdown: the
# vulnerabilities the source calls (vuln.sh) and the last release's executables hold, the advisories
# on every locked package, and every version behind the latest stable (scripts/ci/depwatch).
#
#   scripts/ci/depwatch.sh
#
# It fails for an advisory that reaches what jk ships: in Go code the source calls, or in a package
# of the Java pack or the dashboard. What the last release's executables hold is told, not failed:
# they are stripped, so whether jk calls it is not known there, and a fix is a new release. Nor does a
# version behind fail it. It needs the network, and curl and tar for the release.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2
rc=0

echo "# Dependencies, $(date -u +%Y-%m-%d)"
printf '\n## Known vulnerabilities the source calls\n\n```\n'
scripts/ci/vuln.sh 2>&1 || rc=1
printf '```\n\n## The last release'"'"'s executable\n\n```\n'
tmp=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/var/tmp}}/jk-depwatch.XXXXXX") || exit 2
trap 'rm -rf "$tmp"' EXIT
base=${JK_RELEASES_URL:-https://jumpkick.build/releases}
version=$(curl -fsSL "$base/latest/LATEST" | sed -n 's/^version //p')
scanner=$(sed -n 's/^version=//p' scripts/ci/vuln.sh)
if [ -n "$version" ] && curl -fsSL "$base/$version/jk-$version-linux-amd64.tar.gz" | tar -xz -C "$tmp" &&
  exe=$(find "$tmp" -type f -name jk) && [ -f "$exe" ] &&
  GOBIN="$tmp/bin" go install "golang.org/x/vuln/cmd/govulncheck@$scanner"; then
  echo "jk $version (linux-amd64), built by $(go version "$exe" | sed 's/.*: //')"
  "$tmp/bin/govulncheck" -mode=binary "$exe" 2>&1 || echo "(told, not failed: see above)"
else
  echo "the last release could not be read"
  rc=1
fi
printf '```\n\n'
go run ./scripts/ci/depwatch || rc=1
exit "$rc"
