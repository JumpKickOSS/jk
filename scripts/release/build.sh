#!/usr/bin/env bash
# Builds release VERSION into SITE (SITE/VERSION/: the archives and SHA256SUMS) from this commit,
# then builds it again from a fresh clone at another path and fails unless both SHA256SUMS are the
# same bytes: the release is reproducible from its commit, or it is not made. Then the Homebrew
# formula and the Scoop manifest (SITE/VERSION/jk.rb, jk.json).
#
#   scripts/release/build.sh VERSION SITE [BASE_URL]
#
# Each pack with a payload in its dist.toml ships it as SITE/VERSION/jk-pack-<pack>-VERSION.tar.gz
# (fetched on first use), its stub in every platform archive.
#
# web/dist must be the dashboard built from this commit (scripts/ci/web.sh); every executable is
# checked to hold those very files (dist.Build).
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
# JK_RELEASE_EXTRA: files published as they are in the version's directory and listed in
# SHA256SUMS (the plugin SDK's jk-repo-VERSION.sha256 from jk-dist sdk). Absolute paths.
for f in ${JK_RELEASE_EXTRA:-}; do
  case "$f" in /*) ;; *) echo "build.sh: JK_RELEASE_EXTRA names $f: give absolute paths" >&2; exit 1 ;; esac
  packs+=(-extra "$f")
done
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}"

go run ./internal/release/cmd/jk-dist build -version "$version" -out "$site" "${packs[@]}"

# A pack built from a clean checkout of the tag v$version is the release's (its jars named
# <artifact>-$version.jar, the version it reports inside the same); one built anywhere else is a
# snapshot of it (<artifact>-$version-SNAPSHOT.jar), which a plugin scaffolded with it would pin as
# an SDK no repository serves. A rehearsal says JK_RELEASE_SNAPSHOT_PACK=1 and is told.
for pa in "$site/$version"/jk-pack-*.tar.gz; do
  [ -e "$pa" ] || continue
  if tar -tzf "$pa" | grep -E "(^|/)jk-[a-z0-9-]+-$version-SNAPSHOT\.jar\$" >/dev/null; then
    if [ "${JK_RELEASE_SNAPSHOT_PACK:-}" != 1 ]; then
      echo "build.sh: $(basename "$pa") holds jk's own jars as $version-SNAPSHOT: assemble the pack from a clean checkout of the tag v$version" >&2
      exit 1
    fi
    echo "build.sh: WARNING: $(basename "$pa") holds $version-SNAPSHOT jars (JK_RELEASE_SNAPSHOT_PACK=1): a rehearsal, not a release" >&2
  fi
done

# Again from a clone at another path: the bytes must not depend on the checkout or its path.
# The packs' built files and the dashboard's are not in git, so the clone gets the same ones.
again="$(mktemp -d "${RUNNER_TEMP:-/var/tmp}/jk-repro.XXXXXX")"
trap 'rm -rf "$again"' EXIT
git clone -q --no-hardlinks . "$again/src"
for spec in packs/*/dist.toml; do
  [ -e "$spec" ] || continue
  d="$(dirname "$spec")"
  (cd "$d" && git ls-files --others --ignored --exclude-standard -z | tar --null -T - -cf -) | (cd "$again/src/$d" && tar -xf -)
done
cp -R web/dist "$again/src/web/"
(cd "$again/src" && go run ./internal/release/cmd/jk-dist build -version "$version" -out "$again/site" "${packs[@]}")
if ! cmp "$site/$version/SHA256SUMS" "$again/site/$version/SHA256SUMS"; then
  echo "build.sh: the second build differs:" >&2
  diff "$site/$version/SHA256SUMS" "$again/site/$version/SHA256SUMS" >&2 || true
  exit 1
fi
echo "build.sh: reproducible: two builds of $version, two paths, the same SHA256SUMS"

go run ./internal/release/cmd/jk-dist manifests -site "$site" -version "$version" -base "$base" -out "$site/$version"
