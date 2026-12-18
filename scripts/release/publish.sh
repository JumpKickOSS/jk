#!/usr/bin/env bash
# Publishes release VERSION from SITE (built, Authenticode-swapped and signed): to the release site
# when this job can reach it, then as a GitHub release carrying the same files, latest/LATEST and
# LATEST.sig included, so the whole site can be laid out again from the release alone
# (scripts/release/upload-site.sh does).
#
#   scripts/release/publish.sh VERSION SITE
#
#   JK_SITE_UPLOAD_COMMAND  how files reach the site from here, run as: sh -c "$cmd" upload <local
#                           dir> <path under the site>. Unset (the 0.70.0 setup: the site is the
#                           owner's bucket, uploaded by hand with upload-site.sh), nothing is
#                           uploaded and the GitHub release is made as a draft, to be published
#                           once the site serves the version, so the release page announces
#                           nothing the installers cannot fetch yet.
#   JK_RELEASES_URL         the site's public URL (default https://jumpkick.build/releases)
#   JK_AUTHENTICODE         "signed" or "unsigned": what the release workflow's Authenticode job
#                           did; "unsigned" adds a line saying so to the notes
#   GH_TOKEN                for gh release create (the workflow's token)
#
# A version already on the site is never overwritten: publishing one again fails unless its
# SHA256SUMS is byte for byte the same. Writes site=uploaded|pending to $GITHUB_OUTPUT.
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
grep -qx "version $version" "$site/latest/LATEST" || { echo "publish.sh: $site/latest/LATEST does not name $version" >&2; exit 1; }
[ -s "$site/latest/INDEX.sig" ] || { echo "publish.sh: $site/latest has no signed INDEX (sign.sh --latest writes it)" >&2; exit 1; }

work="$(mktemp -d "${RUNNER_TEMP:-/var/tmp}/jk-publish.XXXXXX")"
trap 'rm -rf "$work"' EXIT
state=pending
if [ -n "${JK_SITE_UPLOAD_COMMAND:-}" ]; then
  if curl -fsSL -o "$work/SHA256SUMS" "$base/$version/SHA256SUMS" 2>/dev/null; then
    if ! cmp -s "$work/SHA256SUMS" "$vdir/SHA256SUMS"; then
      echo "publish.sh: $version is already published with other contents; a version never changes" >&2
      exit 1
    fi
    echo "publish.sh: $version is on the site already, the same bytes"
  else
    sh -c "$JK_SITE_UPLOAD_COMMAND" upload "$vdir" "$version"
  fi
  sh -c "$JK_SITE_UPLOAD_COMMAND" upload "$site/latest" latest
  state=uploaded
else
  echo "publish.sh: JK_SITE_UPLOAD_COMMAND is not set: the site is not uploaded from here; the GitHub release is a draft until scripts/release/upload-site.sh has put $version on $base (docs/design/release.md, the runbook)"
fi

{
  scripts/release/notes.sh "$version"
  if [ "${JK_AUTHENTICODE:-}" = unsigned ]; then
    printf '\n**The Windows executables of this release are not Authenticode-signed** (the signing identity was not configured when it was built).\n'
  fi
} >"$work/notes.md"

files=()
for f in "$vdir"/*; do files+=("$f"); done
files+=("$site/latest/LATEST" "$site/latest/LATEST.sig" "$site/latest/INDEX" "$site/latest/INDEX.sig")
draft=()
[ "$state" = pending ] && draft=(--draft)
pre=()
case "$version" in *-*) pre=(--prerelease) ;; esac
gh release create "v$version" --verify-tag --title "jk $version" --notes-file "$work/notes.md" \
  "${draft[@]}" "${pre[@]}" "${files[@]}"
[ -n "${GITHUB_OUTPUT:-}" ] && echo "site=$state" >>"$GITHUB_OUTPUT"
if [ "$state" = pending ]; then
  echo "publish.sh: jk $version is a draft GitHub release; next: scripts/release/upload-site.sh $version, then gh release edit v$version --draft=false"
else
  echo "publish.sh: jk $version published; the Homebrew formula and Scoop manifest are jk.rb and jk.json in the release (after the release is verified, the release operator writes them with scripts/release/channels.sh and commits them into the tap and the bucket: docs/design/release.md, step 14)"
fi
