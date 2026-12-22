#!/usr/bin/env bash
# Writes the Homebrew formula and the Scoop manifest of a release, as the tap
# (JumpKickOSS/homebrew-tap) and the bucket (JumpKickOSS/scoop-bucket) hold them, from the
# release's own files: run by the release operator after the release is verified
# (docs/design/release.md, the runbook, step 14), on the files `gh release download` gives.
# In order:
#
#   1. checks DIR as a client does: SHA256SUMS signed by a trusted key, every file it lists present
#      in DIR with that digest (jk-dist verify; a missing archive or another digest is refused);
#   2. writes the formula and the manifest from that SHA256SUMS (jk-dist manifests), the installer
#      each fetches under the release site;
#   3. when DIR holds the release's jk.rb and jk.json (a GitHub release does), refuses unless they
#      are byte-identical to what step 2 wrote: the tap and the bucket get what the release
#      published, and a generator changed since the tag is said, not shipped silently;
#   4. only then writes OUT/homebrew-tap/Formula/jk.rb and OUT/scoop-bucket/jk.json.
#
# It pushes nothing, clones nothing and needs no credential: the operator copies the two files
# into checkouts of the two repositories, commits "jk VERSION" and pushes.
#
#   scripts/release/channels.sh VERSION DIR OUT
#
#   DIR                 a flat download of the release (gh release download vVERSION), or a site
#                       directory holding VERSION/SHA256SUMS
#   JK_RELEASES_URL     the public URL of the release site the files' URLs name
#                       (default https://jumpkick.build/releases)
#   JK_RELEASE_KEYS     the trusted keys (default install.sh's BUILTIN_KEYS)
set -euo pipefail
usage="usage: channels.sh VERSION DIR OUT"
version="${1:?$usage}"
src="${2:?$usage}"
out="${3:?$usage}"
# Absolute as given: /..., or a drive path under Git Bash (C:\... or C:/...).
case "$src" in /* | [A-Za-z]:[\\/]*) ;; *) src="$PWD/$src" ;; esac
case "$out" in /* | [A-Za-z]:[\\/]*) ;; *) out="$PWD/$out" ;; esac
cd "$(dirname "$0")/../.."
version="${version#v}"
base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
base="${base%/}"
keys="${JK_RELEASE_KEYS:-$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' install.sh)}"
die() { echo "channels.sh: $*" >&2; exit 1; }
[ -n "$keys" ] || die "no trusted key (install.sh's BUILTIN_KEYS is empty)"
export JK_RELEASE_KEYS="$keys"
# Under Git for Windows a variable whose value starts with "/" is rewritten as a path when a native
# program starts, and a base64 key starts with "/" one time in 64: leave this one as it is.
export MSYS2_ENV_CONV_EXCL="JK_RELEASE_KEYS${MSYS2_ENV_CONV_EXCL:+;$MSYS2_ENV_CONV_EXCL}"

from="$src"
[ -f "$src/$version/SHA256SUMS" ] && from="$src/$version"
[ -f "$from/SHA256SUMS" ] || die "$src has no SHA256SUMS of $version"
[ -f "$from/SHA256SUMS.sig" ] || die "$src has no SHA256SUMS.sig of $version"
from="$(cd "$from" && pwd)"

work="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/var/tmp}}/jk-channels.XXXXXX")"
trap 'rm -rf "$work"' EXIT
distcmd="$work/jk-dist$(go env GOEXE)"
go build -o "$distcmd" ./internal/release/cmd/jk-dist

# The site layout jk-dist reads: VERSION/ is DIR itself (a link; nothing large is copied).
mkdir -p "$work/site"
ln -s "$from" "$work/site/$version"
"$distcmd" verify -site "$work/site" -version "$version" || die "$src is not release $version as signed: nothing written"
"$distcmd" manifests -site "$work/site" -version "$version" -base "$base" -out "$work/gen"

for f in jk.rb jk.json; do
  if [ -f "$from/$f" ]; then
    cmp -s "$from/$f" "$work/gen/$f" || {
      diff -u "$from/$f" "$work/gen/$f" >&2 || true
      die "the release's $f differs from the one its SHA256SUMS gives (above: the release's, then this tree's): run this script from the tag v$version, or say why the release's file is wrong"
    }
  else
    echo "channels.sh: $src holds no $f of the release: written from SHA256SUMS alone"
  fi
done

mkdir -p "$out/homebrew-tap/Formula" "$out/scoop-bucket"
cp "$work/gen/jk.rb" "$out/homebrew-tap/Formula/jk.rb"
cp "$work/gen/jk.json" "$out/scoop-bucket/jk.json"
echo "channels.sh: jk $version: $out/homebrew-tap/Formula/jk.rb and $out/scoop-bucket/jk.json, every digest the signed SHA256SUMS's"
