#!/usr/bin/env bash
# Known vulnerabilities in jk (govulncheck, against vuln.go.dev's database): the source
# for each platform a release is built for, or the executables of a built release. It needs the
# network, and its answer changes when an advisory is published, not only when the tree does: the
# daily run checks the source (depwatch.sh), and release.yml the executables before anything is signed.
#
#   scripts/ci/vuln.sh              the source: every package, on Linux, macOS and Windows
#   scripts/ci/vuln.sh <dir>        the six platforms' executables in the archives of <dir>, a
#                                   release's directory (jk-<v>-<os>-<arch>.tar.gz or .zip), each of
#                                   which must also be built by the Go go.mod names, and then the
#                                   packages of the other ecosystems jk ships (scripts/ci/depwatch)
#
# In the source only a vulnerable function that jk calls fails it. The executables are stripped, so
# there any advisory against a version they were built from does, called or not.
#
# The scanner is built from its pinned version, outside go.mod, by the Go go.mod names.
set -uo pipefail
version=v1.11.0

site=${1:-}
[ -z "$site" ] || site=$(cd "$site" && pwd) || exit 2
cd "$(dirname "$0")/../.." || exit 2

tmp=$(mktemp -d "${TMPDIR:-${RUNNER_TEMP:-/var/tmp}}/jk-vuln.XXXXXX") || exit 2
trap 'rm -rf "$tmp"' EXIT
GOBIN="$tmp" go install "golang.org/x/vuln/cmd/govulncheck@$version" || exit 2

failed=()
if [ -z "$site" ]; then
  for os in linux darwin windows; do
    printf '== the source on %s\n' "$os"
    GOOS=$os CGO_ENABLED=0 "$tmp/govulncheck" ./... || failed+=("$os")
  done
else
  want=$(go env GOVERSION)
  for target in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64 windows-arm64; do
    printf '== %s\n' "$target"
    mkdir "$tmp/$target"
    case "$target" in
    windows-*) unzip -q "$site"/jk-*-"$target".zip -d "$tmp/$target" ;;
    *) tar -xzf "$site"/jk-*-"$target".tar.gz -C "$tmp/$target" ;;
    esac || { failed+=("$target"); continue; }
    exe=$(find "$tmp/$target" -type f \( -name jk -o -name jk.exe \))
    if [ ! -f "$exe" ]; then
      echo "want one jk executable in the archive, found: ${exe:-none}"
      failed+=("$target")
      continue
    fi
    built=$(go version "$exe") || built="no Go build information"
    built=${built##*: }
    if [ "$built" != "$want" ]; then
      echo "built by $built, not go.mod's $want"
      failed+=("$target")
    fi
    "$tmp/govulncheck" -mode=binary "$exe" || failed+=("$target")
  done
  printf '== the Java pack and the dashboard\n'
  go run ./scripts/ci/depwatch -advisories || failed+=("the packages above")
fi

if [ ${#failed[@]} -gt 0 ]; then
  printf '\nvuln: FAILED: %s\n' "${failed[*]}" >&2
  exit 1
fi
printf '\nvuln: no known vulnerability\n'
