#!/usr/bin/env bash
# Puts the plugin SDK of a release on JumpKick's Maven repository, https://jumpkick.build/repo/
# (a Firebase Hosting redirect to the bucket's repo/ folder, which the Java pack resolves the
# cc.jumpkick group from and from nowhere else). Run by the orchestrator under the owner's Google
# account, after upload-site.sh, from the release workflow's `repo` artifact. In order:
#
#   1. checks every file of REPO_DIR against the release's jk-repo-VERSION.sha256, which the
#      signed SHA256SUMS of the site's VERSION lists (verified first, as a client does);
#   2. copies each version directory in, never overwriting an object (a version never changes),
#      cached for a year;
#   3. replaces each artifact's maven-metadata.xml (jk-dist sdk merged the versions the repository
#      already served), uncached;
#   4. fetches every file back from the public URL and checks it against the manifest.
#
#   scripts/release/upload-repo.sh VERSION REPO_DIR
#
#   JK_RELEASES_URL  the release site the manifest is read from (default https://jumpkick.build/releases)
#   JK_REPO_URL      the repository's public URL (default https://jumpkick.build/repo)
#   JK_RELEASE_BUCKET, CLOUDSDK_CORE_ACCOUNT, JK_SITE_DEST, JK_UPLOAD_DRY_RUN as upload-site.sh
#                    (JK_SITE_DEST: a local directory standing in for repo/)
set -euo pipefail
cd "$(dirname "$0")/../.."
version="${1:?usage: upload-repo.sh VERSION REPO_DIR}"
src="${2:?usage: upload-repo.sh VERSION REPO_DIR}"
version="${version#v}"
bucket="${JK_RELEASE_BUCKET:-jumpkick}"
site="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
site="${site%/}"
repo="${JK_REPO_URL:-https://jumpkick.build/repo}"
repo="${repo%/}"
keys="${JK_RELEASE_KEYS:-$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' install.sh)}"
export JK_RELEASE_KEYS="$keys"
die() { echo "upload-repo.sh: $*" >&2; exit 1; }
sha() { sha256sum "$1" | cut -d' ' -f1; }

work="$(mktemp -d "${TMPDIR:-/var/tmp}/jk-upload-repo.XXXXXX")"
trap 'rm -rf "$work"' EXIT
manifest="jk-repo-$version.sha256"
go run ./internal/release/cmd/jk-dist verify -site "$site" -version "$version" >/dev/null ||
  die "$site does not serve release $version as signed: upload the site first"
curl -fsSL -o "$work/$manifest" "$site/$version/$manifest" || die "release $version has no $manifest"
curl -fsSL -o "$work/SHA256SUMS" "$site/$version/SHA256SUMS"
[ "$(awk -v n="$manifest" '$2 == n { print $1 }' "$work/SHA256SUMS")" = "$(sha "$work/$manifest")" ] ||
  die "$manifest is not the one the signed SHA256SUMS lists"
n=0
while read -r want rel; do
  [ -f "$src/$rel" ] || die "$src has no $rel"
  [ "$(sha "$src/$rel")" = "$want" ] || die "$src/$rel does not match $manifest"
  n=$((n + 1))
done <"$work/$manifest"
extra=$(cd "$src" && find . -type f | sed 's|^\./||' | sort | comm -23 - <(awk '{ print $2 }' "$work/$manifest" | sort))
[ -z "$extra" ] || die "$src holds files the release does not list: $extra"
echo "upload-repo.sh: $n files match the signed $manifest"

put() { # CACHE REL keep|replace
  local noclobber=()
  [ "$3" = keep ] && noclobber=(-n)
  if [ -n "${JK_SITE_DEST:-}" ]; then
    mkdir -p "$(dirname "$JK_SITE_DEST/$2")"
    if [ -e "$JK_SITE_DEST/$2" ] && [ "$3" = keep ]; then
      cmp -s "$src/$2" "$JK_SITE_DEST/$2" || die "$2 is published already with other bytes"
      return 0
    fi
    cp "$src/$2" "$JK_SITE_DEST/$2"
  elif [ "${JK_UPLOAD_DRY_RUN:-}" = 1 ]; then
    echo "dry-run: gsutil -q -h \"Cache-Control:$1\" cp ${noclobber[*]} $src/$2 gs://$bucket/repo/$2"
  else
    gsutil -q -h "Cache-Control:$1" cp "${noclobber[@]}" "$src/$2" "gs://$bucket/repo/$2"
  fi
}
while read -r _ rel; do
  case "$rel" in */maven-metadata.xml*) ;; *) put "public, max-age=31536000, immutable" "$rel" keep ;; esac
done <"$work/$manifest"
while read -r _ rel; do
  case "$rel" in */maven-metadata.xml*) put "no-cache, max-age=0" "$rel" replace ;; esac
done <"$work/$manifest"
[ "${JK_UPLOAD_DRY_RUN:-}" = 1 ] && { echo "dry-run: then every file fetched back from $repo"; exit 0; }
while read -r want rel; do
  curl -fsSL -o "$work/got" "$repo/$rel" || die "$repo/$rel is not served"
  [ "$(sha "$work/got")" = "$want" ] || die "$repo/$rel is served with other bytes"
done <"$work/$manifest"
echo "upload-repo.sh: $repo serves the plugin SDK $version, every file as the release signed it"
