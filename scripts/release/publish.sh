#!/usr/bin/env bash
# Publishes release VERSION from SITE: the version directory to the release site first, then
# latest/ (the one pointer that moves, last, so no client sees a LATEST naming files not there
# yet), then a GitHub release carrying the same files. A version already on the site is never
# overwritten: publishing one again fails unless its SHA256SUMS is byte for byte the same.
#
#   scripts/release/publish.sh VERSION SITE
#
#   JK_RELEASES_URL         the site's public URL (default https://jumpkick.build/releases)
#   JK_SITE_UPLOAD_COMMAND  how files reach the site, run as: sh -c "$JK_SITE_UPLOAD_COMMAND" upload
#                           <local dir> <path under the site>; e.g. a gsutil rsync or an rclone
#                           copy (a secret: the owner's account). Unset, nothing is uploaded and
#                           the script fails.
#   GH_TOKEN                for gh release create (the workflow's token)
set -euo pipefail
cd "$(dirname "$0")/../.."
version="${1:?usage: publish.sh VERSION SITE}"
site="${2:?usage: publish.sh VERSION SITE}"
version="${version#v}"
base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
base="${base%/}"
vdir="$site/$version"
for f in SHA256SUMS SHA256SUMS.sig jk.rb jk.json; do
  [ -s "$vdir/$f" ] || { echo "publish.sh: $vdir/$f is missing: build.sh and sign.sh first" >&2; exit 1; }
done
[ -s "$site/latest/LATEST.sig" ] || { echo "publish.sh: $site/latest is not signed" >&2; exit 1; }
: "${JK_SITE_UPLOAD_COMMAND:?JK_SITE_UPLOAD_COMMAND is not set: the release site cannot be reached}"

existing="$(mktemp "${RUNNER_TEMP:-/var/tmp}/jk-sums.XXXXXX")"
trap 'rm -f "$existing"' EXIT
if curl -fsS -o "$existing" "$base/$version/SHA256SUMS" 2>/dev/null; then
  if ! cmp -s "$existing" "$vdir/SHA256SUMS"; then
    echo "publish.sh: $version is already published with other contents; a version never changes" >&2
    exit 1
  fi
  echo "publish.sh: $version is on the site already, the same bytes"
else
  sh -c "$JK_SITE_UPLOAD_COMMAND" upload "$vdir" "$version"
fi
sh -c "$JK_SITE_UPLOAD_COMMAND" upload "$site/latest" latest

files=()
for f in "$vdir"/*; do files+=("$f"); done
gh release create "v$version" --verify-tag --title "jk $version" \
  --notes "Install: \`curl -fsSL https://jumpkick.build/install.sh | sh\` (Linux, macOS) or \`irm https://jumpkick.build/install.ps1 | iex\` (Windows). Every file is signed: SHA256SUMS.sig (the release key the installers trust), <file>.sigstore.json (Sigstore, this repository's release workflow), and SLSA provenance (gh attestation verify <file> --repo $GITHUB_REPOSITORY)." \
  "${files[@]}"
echo "publish.sh: jk $version published; the Homebrew formula and Scoop manifest are jk.rb and jk.json in the release (the tap and bucket repositories take them by hand until they exist)"
