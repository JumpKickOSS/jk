#!/usr/bin/env bash
# Puts a signed release on jumpkick.build/releases: run by the orchestrator, under the owner's
# Google account, from the files of the GitHub release (gh release download) or the release
# workflow's `site` artifact. jumpkick.build/releases/* is a Firebase Hosting redirect (302) to
# the bucket's releases/ folder, so this writes the bucket and nothing else. In order:
#
#   1. lays DIR out as the site (a flat download: LATEST and LATEST.sig to latest/, the rest to
#      VERSION/) and verifies it as a client does, against the keys install.sh builds in;
#   2. refuses a version the site already serves with another SHA256SUMS (a version never
#      changes); else copies VERSION/ in, never overwriting an object (gsutil cp -n), cached for a
#      year (a version directory is immutable);
#   3. checks the site now serves every file of VERSION/ as signed (jk-dist verify over HTTPS);
#   4. only then moves the pointer: latest/LATEST.sig, then latest/LATEST, uncached;
#   5. verifies LATEST as a client sees it.
# Nothing is deleted by this script. (The Java pack's build downloads its pinned 0.60.0 files from
# gs://<bucket>/bootstrap/, not from releases/.)
#
#   scripts/release/upload-site.sh VERSION DIR
#
#   JK_RELEASE_BUCKET   the bucket (default jumpkick); objects go to gs://<bucket>/releases/
#   JK_RELEASES_URL     the public URL it serves at (default https://jumpkick.build/releases)
#   JK_RELEASE_KEYS     the trusted keys (default install.sh's BUILTIN_KEYS)
#   CLOUDSDK_CORE_ACCOUNT  the Google account gsutil writes as (the owner's; gcloud's active
#                       account on the workstation may be another)
#   JK_SITE_DEST        a local directory instead of the bucket (the dry run: a file server over it
#                       plays the site); JK_UPLOAD_DRY_RUN=1 prints each gsutil command instead
set -euo pipefail
cd "$(dirname "$0")/../.."
version="${1:?usage: upload-site.sh VERSION DIR}"
src="${2:?usage: upload-site.sh VERSION DIR}"
version="${version#v}"
bucket="${JK_RELEASE_BUCKET:-jumpkick}"
base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
base="${base%/}"
keys="${JK_RELEASE_KEYS:-$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' install.sh)}"
[ -n "$keys" ] || { echo "upload-site.sh: no trusted key (install.sh's BUILTIN_KEYS is empty)" >&2; exit 1; }
export JK_RELEASE_KEYS="$keys"
die() { echo "upload-site.sh: $*" >&2; exit 1; }
distcmd() { go run ./internal/release/cmd/jk-dist "$@"; }

work="$(mktemp -d "${TMPDIR:-/var/tmp}/jk-upload.XXXXXX")"
trap 'rm -rf "$work"' EXIT
stage="$work/site"
mkdir -p "$stage/$version" "$stage/latest"
# Only the files a release is made of: what SHA256SUMS lists, its signature, the Sigstore bundles,
# the package manifests and the pointer. Anything else in DIR is left out, and said so.
from="$src"
[ -f "$src/$version/SHA256SUMS" ] && from="$src/$version"
[ -f "$from/SHA256SUMS" ] || die "$src has no SHA256SUMS of $version"
latestdir="$from"
[ -f "$src/latest/LATEST" ] && latestdir="$src/latest"
cp "$latestdir/LATEST" "$latestdir/LATEST.sig" "$stage/latest/" || die "$src has no LATEST and LATEST.sig"
for f in "$from"/*; do
  n="$(basename "$f")"
  case "$n" in
    SHA256SUMS | SHA256SUMS.sig | jk.rb | jk.json | *.sigstore.json) cp "$f" "$stage/$version/" ;;
    LATEST | LATEST.sig) ;;
    *)
      if awk -v n="$n" '$2 == n { found = 1 } END { exit !found }' "$from/SHA256SUMS"; then
        cp "$f" "$stage/$version/"
      else
        echo "upload-site.sh: $n is not part of release $version: left out"
      fi
      ;;
  esac
done
grep -qx "version $version" "$stage/latest/LATEST" || die "$src's LATEST does not name $version"
distcmd verify -site "$stage" -version "$version"
distcmd verify -site "$stage"

# put CACHE SRC DEST keep|replace: one object; keep never overwrites one that exists.
put() {
  local noclobber=()
  [ "$4" = keep ] && noclobber=(-n)
  if [ -n "${JK_SITE_DEST:-}" ]; then
    mkdir -p "$(dirname "$JK_SITE_DEST/$3")"
    if [ -e "$JK_SITE_DEST/$3" ] && [ "$4" = keep ]; then return 0; fi
    cp "$2" "$JK_SITE_DEST/$3"
  elif [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ]; then
    echo "dry-run: gsutil -q -h \"Cache-Control:$1\" cp ${noclobber[*]} $2 gs://$bucket/releases/$3"
  else
    gsutil -q -h "Cache-Control:$1" cp "${noclobber[@]}" "$2" "gs://$bucket/releases/$3"
  fi
}

if curl -fsSL -o "$work/served-SHA256SUMS" "$base/$version/SHA256SUMS" 2>/dev/null; then
  cmp -s "$work/served-SHA256SUMS" "$stage/$version/SHA256SUMS" ||
    die "$base/$version is published already with another SHA256SUMS: a version never changes"
  echo "upload-site.sh: $base/$version is served already with this SHA256SUMS; copying only what is missing"
fi
[ -n "${JK_SITE_DEST:-}" ] || [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ] ||
  echo "upload-site.sh: writing gs://$bucket/releases/ as ${CLOUDSDK_CORE_ACCOUNT:-the active gcloud account}"
n=0
for f in "$stage/$version"/*; do
  put "public, max-age=31536000, immutable" "$f" "$version/$(basename "$f")" keep
  n=$((n + 1))
done
echo "upload-site.sh: $n files of $version copied"

[ "${JK_UPLOAD_DRY_RUN:-}" = 1 ] && { echo "dry-run: then jk-dist verify -site $base -version $version, the pointer, jk-dist verify -site $base"; exit 0; }
# The pointer moves only once every file is served as signed.
distcmd verify -site "$base" -version "$version" || die "$base does not serve $version as signed: the pointer is not moved"
put "no-cache, max-age=0" "$stage/latest/LATEST.sig" latest/LATEST.sig replace
put "no-cache, max-age=0" "$stage/latest/LATEST" latest/LATEST replace
distcmd verify -site "$base"
echo "upload-site.sh: $base serves jk $version, and latest/LATEST names it"
