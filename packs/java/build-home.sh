#!/bin/sh
# A private home for the released jk that builds the Java pack, made once and reused, so a pack
# build never reads or writes the owner's ~/.jk, ~/.m2, ~/.gradle or ~/.gitconfig, and needs no
# installed jk.
#
#   build-home.sh <dir>          makes <dir> when it does not hold the pinned release (later calls
#                                only print), then prints the environment that jk runs under, one
#                                VAR=value per line; the jk is $JK_HOME/bin/jk
#   build-home.sh <dir> --stop   stops the daemon a build left running there, and returns once it
#                                has exited
#
# The release is the one build-jk.sha256 pins: jk for this host and its Java pack, downloaded from
# $JK_BOOTSTRAP_URL/<version>/ (default https://jumpkick.build/releases) and refused unless each
# hashes to its line there. A home made from another pin is made again, its Maven repository kept.
# The Maven repository starts empty and the first build fills it; the JDK is JAVA_HOME's, else one
# that jk downloads into the home.
#
#   JK_PACK_SEED_M2     a Maven repository (a directory of group paths) to start from: read only,
#                       copied, with reflinks where the file system has them (a build on a shared
#                       machine uses it to stay off Maven Central's quota)
#
# Linux, macOS and Windows (under Git for Windows' sh).
set -eu
dir=${1:?usage: build-home.sh <dir> [--stop]}
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$dir"
# On Windows every path below is in the C:/... form, which this shell and the native jk.exe and
# java.exe read alike.
case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
MINGW*|MSYS*|CYGWIN*) os=windows ;;
*) echo "build-home.sh: no jk for $(uname -s)" >&2; exit 1 ;;
esac
if [ "$os" = windows ]; then
    dir=$(cd "$dir" && pwd -W)
    owner=$(cygpath -m "${USERPROFILE:-$HOME}")
else
    dir=$(cd "$dir" && pwd)
    owner=$HOME
fi
case "$dir" in
"$owner"/.jk*|"$owner"/.m2*|"$owner"/.gradle*|"$owner") echo "build-home.sh: $dir is the owner's home" >&2; exit 2 ;;
esac
h=$dir/jkhome
u=$dir/user
pins=$here/build-jk.sha256
env_lines() {
    cat <<EOF
JK_HOME=$h
JK_STORE_DIR=$h/store
JK_PACKS=
JK_M2_LOCAL=$dir/m2/repository
JK_AUTO_UPDATE=0
JK_NONINTERACTIVE=1
JK_AGENTS=none
JK_FORGE_CLI=0
HOME=$u
USERPROFILE=$u
XDG_CONFIG_HOME=$u/.config
XDG_CACHE_HOME=$u/.cache
XDG_DATA_HOME=$u/.local/share
XDG_STATE_HOME=$u/.local/state
GRADLE_USER_HOME=$u/.gradle
JAVA_TOOL_OPTIONS=-Duser.home=$u
TMPDIR=$dir/tmp
EOF
    # Windows' own per-user folders, which the JVM and jk read beside USERPROFILE.
    if [ "$os" = windows ]; then
        cat <<EOF
APPDATA=$u/AppData/Roaming
LOCALAPPDATA=$u/AppData/Local
TEMP=$dir/tmp
TMP=$dir/tmp
EOF
    fi
}
# The home's own jk, in its environment: JK_HOME names the one daemon it starts or stops.
jk() {
    # shellcheck disable=SC2046 # one VAR=value per word is wanted
    env $(env_lines) "$h/bin/jk" "$@"
}
stop() {
    if [ -x "$h/bin/jk" ] || [ -x "$h/bin/jk.exe" ]; then jk daemon stop --now >/dev/null; fi
}

if [ "${2:-}" = --stop ]; then
    stop
    exit 0
fi

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
    else shasum -a 256 "$1" | cut -d' ' -f1
    fi
}

# fetch <name>: downloads the release's file <name> into $dl and checks it against its pinned digest.
fetch() {
    want=$(awk -v n="$1" '$2 == n { print $1 }' "$pins")
    [ -n "$want" ] || { echo "build-home.sh: $pins pins no $1" >&2; exit 1; }
    curl -fsSL --proto =https --proto-redir =https -o "$dl/$1" "$base/$version/$1" \
        || { echo "build-home.sh: could not download $base/$version/$1" >&2; exit 1; }
    got=$(sha256 "$dl/$1")
    [ "$got" = "$want" ] || { echo "build-home.sh: $1 hashes to $got, the tree pins $want; refused" >&2; exit 1; }
}

# pin is the copy of build-jk.sha256 the home was made from, written last.
if ! cmp -s "$pins" "$dir/pin"; then
    base=${JK_BOOTSTRAP_URL:-https://jumpkick.build/releases}
    base=${base%/}
    version=$(sed -n 's/.*  jk-pack-java-\(.*\)\.tar\.gz$/\1/p' "$pins")
    case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo "build-home.sh: no jk for $(uname -m)" >&2; exit 1 ;;
    esac
    stop || true
    dl=$dir/download
    rm -rf "$dir/pin" "$h" "$u" "$dir/tmp" "$dl"
    mkdir -p "$h" "$u" "$dir/tmp" "$dl"
    pack=jk-pack-java-$version.tar.gz
    fetch "$pack"
    if [ "$os" = windows ]; then
        mkdir -p "$u/AppData/Roaming" "$u/AppData/Local"
        fetch "jk-$version-$os-$arch.zip"
        # Windows' own tar (bsdtar) reads zips; Git's does not.
        "$(cygpath -u "${SYSTEMROOT:-C:/Windows}")/System32/tar.exe" -xf "$dl/jk-$version-$os-$arch.zip" -C "$h"
    else
        fetch "jk-$version-$os-$arch.tar.gz"
        tar -xzf "$dl/jk-$version-$os-$arch.tar.gz" -C "$h"
    fi
    if [ ! -d "$dir/m2/repository" ]; then
        mkdir -p "$dir/m2"
        if [ -n "${JK_PACK_SEED_M2:-}" ]; then
            cp -a --reflink=auto "$JK_PACK_SEED_M2" "$dir/m2/repository" 2>/dev/null || cp -a "$JK_PACK_SEED_M2" "$dir/m2/repository"
        else
            mkdir "$dir/m2/repository"
        fi
    fi
    jk pack install java --from "$dl/$pack" >&2
    rm -rf "$dl"
    jk --version >&2
    cp "$pins" "$dir/pin"
fi
mkdir -p "$dir/tmp" # a home restored from a cache comes without it
env_lines
