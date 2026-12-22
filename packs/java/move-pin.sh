#!/bin/sh
# Moves the released jk that builds packs/java/jvm to another release: writes that release's
# SHA256SUMS, verified against the release key install.sh carries, into build-jk.sha256, then
# rewrites jvm/jk-lock.toml with that jk. Commit both, after assemble.sh and prove-bootstrap.sh pass.
#
#   move-pin.sh <version>
#
#   JK_PACK_BUILD_HOME  the build home it is made in (build-home.sh)
#   JK_PACK_SEED_M2     a Maven repository a new build home starts from (build-home.sh)
set -eu
version=${1:?usage: move-pin.sh <version>}
: "${JK_PACK_BUILD_HOME:?set JK_PACK_BUILD_HOME=/var/tmp/<dir>, the pack build\'s home}"
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
site=https://jumpkick.build/releases
pins=$here/build-jk.sha256
work=$(mktemp -d "${TMPDIR:-/var/tmp}/jk-move-pin.XXXXXX")
trap 'rm -rf "$work"' EXIT
get() { curl -fsSL --proto =https --proto-redir =https -o "$work/$version/$1" "$site/$version/$1"; }
# The whole release here first, so what is verified is what is written below.
mkdir "$work/$version"
get SHA256SUMS
get SHA256SUMS.sig
while read -r _ name; do get "$name"; done < "$work/$version/SHA256SUMS"
keys=$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' "$root/install.sh" | tr ' ' ',')
(cd "$root" && go run ./internal/release/cmd/jk-dist verify -site "$work" -version "$version" -keys "$keys")
{ sed -n '/^#/p' "$pins"; cat "$work/$version/SHA256SUMS"; } > "$work/pins"
cp "$work/pins" "$pins"
buildenv=$("$here/build-home.sh" "$JK_PACK_BUILD_HOME")
trap 'rm -rf "$work"; "$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop' EXIT
jk=$(printf '%s\n' "$buildenv" | sed -n 's/^JK_HOME=//p')/bin/jk
# shellcheck disable=SC2086 # one VAR=value per word is wanted
(cd "$here/jvm" && env $buildenv "$jk" lock)
echo "move-pin.sh: packs/java/build-jk.sha256 names $version and packs/java/jvm/jk-lock.toml is its lock"
