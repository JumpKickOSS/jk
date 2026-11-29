#!/usr/bin/env bash
# Builds release VERSION into SITE (SITE/VERSION/: the archives and SHA256SUMS) from this commit,
# then builds it again from a fresh clone at another path and fails unless both SHA256SUMS are the
# same bytes: the release is reproducible from its commit, or it is not made. Then the Homebrew
# formula and the Scoop manifest (SITE/VERSION/jk.rb, jk.json).
#
#   scripts/release/build.sh VERSION SITE [BASE_URL]
#
# The tree must be clean, and CHANGELOG.md must have a "## VERSION" section (the release notes).
# Every archive carries the packs under packs/ that have a dist.toml; a pack that is not assembled
# fails the build (jk-dist build: "matches no file"), and so does one that describes itself as
# another version. The release keys are built into the binaries: $JK_RELEASE_KEYS, by default the
# BUILTIN_KEYS that install.sh names (install.ps1 must name the same). A build with no key is
# refused, since its jk could never verify an update; JK_RELEASE_NO_KEYS=1 makes one anyway, for
# a test, and says so.
set -euo pipefail
cd "$(dirname "$0")/../.."
version="${1:?usage: build.sh VERSION SITE [BASE_URL]}"
site="${2:?usage: build.sh VERSION SITE [BASE_URL]}"
base="${3:-https://jumpkick.build/releases}"
version="${version#v}"

grep -qxF "## $version" CHANGELOG.md || { echo "build.sh: CHANGELOG.md has no '## $version' section: write the release notes first" >&2; exit 1; }
if [ -z "${JK_RELEASE_KEYS:-}" ]; then
  JK_RELEASE_KEYS="$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' install.sh)"
fi
export JK_RELEASE_KEYS
if [ -z "$JK_RELEASE_KEYS" ]; then
  if [ "${JK_RELEASE_NO_KEYS:-}" != 1 ]; then
    echo "build.sh: no release key to build in (install.sh's BUILTIN_KEYS is empty, JK_RELEASE_KEYS unset): its jk could not verify an update" >&2
    exit 1
  fi
  echo "build.sh: WARNING: building with no release key (JK_RELEASE_NO_KEYS=1): not a release" >&2
fi

packs=()
for spec in packs/*/dist.toml; do
  [ -e "$spec" ] && packs+=(-pack "$(dirname "$spec")")
done
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}"

go run ./internal/release/cmd/jk-dist build -version "$version" -out "$site" "${packs[@]}"

# Again from a clone at another path: the bytes must not depend on the checkout or its path.
# The packs' built files are not in git, so the clone gets the same ones copied in.
again="$(mktemp -d "${RUNNER_TEMP:-/var/tmp}/jk-repro.XXXXXX")"
trap 'rm -rf "$again"' EXIT
git clone -q --no-hardlinks . "$again/src"
for spec in packs/*/dist.toml; do
  [ -e "$spec" ] || continue
  d="$(dirname "$spec")"
  (cd "$d" && git ls-files --others --ignored --exclude-standard -z | tar --null -T - -cf -) | (cd "$again/src/$d" && tar -xf -)
done
(cd "$again/src" && go run ./internal/release/cmd/jk-dist build -version "$version" -out "$again/site" "${packs[@]}")
if ! cmp "$site/$version/SHA256SUMS" "$again/site/$version/SHA256SUMS"; then
  echo "build.sh: the second build differs:" >&2
  diff "$site/$version/SHA256SUMS" "$again/site/$version/SHA256SUMS" >&2 || true
  exit 1
fi
echo "build.sh: reproducible: two builds of $version, two paths, the same SHA256SUMS"

go run ./internal/release/cmd/jk-dist manifests -site "$site" -version "$version" -base "$base" -out "$site/$version"
