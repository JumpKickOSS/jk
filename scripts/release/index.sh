#!/usr/bin/env bash
# A deliberate change to the release index, signed: a release withdrawn (its users move to the
# successor named) or a form tombstoned (defunct since a day). Never derived from anything: each
# change is an argument the release operator gives (docs/design/release.md, "The release index").
# A successor must be served and signed, named by the index as a release (published with the
# updater), of the withdrawn release's form and of a live form: jk-dist index refuses anything else.
# Writes DIR/latest/INDEX and INDEX.sig from the index $JK_RELEASES_URL serves; with --latest S
# also LATEST naming S (S's SHA256SUMS and signature fetched from the site into DIR/S/), for a
# withdrawal of the version LATEST names, since the installers read LATEST only. Then
# `scripts/release/upload-site.sh --index DIR` puts them on the site.
#
#   scripts/release/index.sh DIR [--withdraw V=S]... [--defunct FORM=YYYY-MM-DD]... [--latest S]
#
#   JK_RELEASE_SIGNING_KEY / JK_RELEASE_SIGNING_KEY_FILE   the release key, as sign.sh takes it
#   JK_RELEASES_URL   the site (default https://jumpkick.build/releases)
set -euo pipefail
cd "$(dirname "$0")/../.."
usage="usage: index.sh DIR [--withdraw V=S]... [--defunct FORM=YYYY-MM-DD]... [--latest S]"
dir="${1:?$usage}"
shift
base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
base="${base%/}"
changes=()
latest=""
while [ $# -gt 0 ]; do
  case "$1" in
    --withdraw) changes+=(-withdraw "${2:?$usage}"); shift 2 ;;
    --defunct) changes+=(-defunct "${2:?$usage}"); shift 2 ;;
    --latest) latest="${2:?$usage}"; latest="${latest#v}"; shift 2 ;;
    *) echo "$usage" >&2; exit 2 ;;
  esac
done
[ "${#changes[@]}" -gt 0 ] || { echo "index.sh: no change named: $usage" >&2; exit 2; }
key=()
if [ -n "${JK_RELEASE_SIGNING_KEY_FILE:-}" ]; then
  key=(-key-file "$JK_RELEASE_SIGNING_KEY_FILE")
elif [ -z "${JK_RELEASE_SIGNING_KEY:-}" ]; then
  echo "index.sh: JK_RELEASE_SIGNING_KEY is empty and JK_RELEASE_SIGNING_KEY_FILE unset: the index is never published unsigned" >&2
  exit 1
fi
mkdir -p "$dir"
if [ -n "$latest" ]; then
  mkdir -p "$dir/$latest"
  for f in SHA256SUMS SHA256SUMS.sig; do
    curl -fsSL -o "$dir/$latest/$f" "$base/$latest/$f" || { echo "index.sh: $base does not serve $latest/$f" >&2; exit 1; }
  done
  go run ./internal/release/cmd/jk-dist sign -site "$dir" -version "$latest" -latest "${key[@]}" | sed 's/^/index.sh: /'
fi
go run ./internal/release/cmd/jk-dist index -site "$dir" -from "$base" "${changes[@]}" "${key[@]}" | sed 's/^/index.sh: /'
echo "index.sh: next: scripts/release/upload-site.sh --index $dir"
