#!/bin/sh
# A private home for the released Java jk that assemble.sh builds the pack host with, made once and
# reused, so a pack build never reads or writes the owner's ~/.jk, ~/.m2, ~/.gradle or ~/.gitconfig
# as its own, and needs no installed jk and no other checkout.
#
#   build-home.sh <dir>          makes <dir> once (later calls only print), then prints the
#                                environment the Java jk runs under, one VAR=value per line
#   build-home.sh <dir> --stop   stops the private engine that builds left running there
#
# The jk is the release that jvm/.jk/ci/ci-bootstrap-version names, downloaded from
# $JK_BOOTSTRAP_RELEASES (default https://jumpkick.build/releases) and refused unless the client
# for this host and the engine jar hash to the digests in jvm/.jk/ci/ci-bootstrap.sha256 (the
# digests in the tree are the trust root; nothing the site says at build time is believed).
# The store and the Maven repository start empty: the first build fetches its dependencies from
# Maven Central and Google's Maven repository, and jk installs the JDK it needs into <dir>/jdks.
# Two optional seeds, read only and copied with reflinks where the file system has them, save
# that download (an agent's build on a shared machine should use them to stay off Central's quota):
#
#   JK_PACK_SEED_M2     a Maven repository (a directory of group paths) to start from
#   JK_PACK_SEED_JDKS   a directory of JDK homes (for example temurin-25.0.4.1) to start from
set -eu
dir=${1:?usage: build-home.sh <dir> [--stop]}
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$dir"
dir=$(cd "$dir" && pwd)
case "$dir" in
"$HOME"/.jk*|"$HOME"/.m2*|"$HOME"/.gradle*|"$HOME") echo "build-home.sh: $dir is the owner's home" >&2; exit 2 ;;
esac
h=$dir/jkhome
if [ "${2:-}" = --stop ]; then
    for f in "$h"/state/engine/*.pid; do
        [ -f "$f" ] || continue
        pid=$(tr -dc 0-9 < "$f")
        [ -n "$pid" ] || continue
        # Only a process whose environment names this home is ours to stop.
        if tr '\0' ' ' < "/proc/$pid/environ" 2>/dev/null | grep -q "JK_HOME=$h "; then
            kill "$pid" 2>/dev/null || true
        elif [ ! -d /proc ] && ps -E -p "$pid" -o command= 2>/dev/null | grep -q "JK_HOME=$h "; then
            kill "$pid" 2>/dev/null || true
        fi
    done
    exit 0
fi

# A port of its own: an installed jk's engine holds 8944.
port=$(( 18944 + $(printf '%s' "$dir" | cksum | cut -d' ' -f1) % 1000 ))
u=$dir/user
env_lines() {
    cat <<EOF
JK_HOME=$h
JK_STORE_DIR=$h/store
JK_M2_LOCAL=$dir/m2/repository
JK_JDKS_DIR=$dir/jdks
JK_HTTP_PORT=$port
JK_SELF_UPDATE=0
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
}

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
    elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1
    else openssl dgst -sha256 "$1" | awk '{print $NF}'
    fi
}

# fetch <name>: downloads release artifact <name> into $dl and checks it against the pinned digest.
fetch() {
    want=$(awk -v n="$1" '!/^#/ && $2 == n { print $1 }' "$pins")
    [ -n "$want" ] || { echo "build-home.sh: $pins pins no digest for $1" >&2; exit 1; }
    curl -fsSL --proto =https --proto-redir =https -o "$dl/$1" "$releases/$version/$1" \
        || { echo "build-home.sh: could not download $releases/$version/$1" >&2; exit 1; }
    got=$(sha256 "$dl/$1")
    [ "$got" = "$want" ] || { echo "build-home.sh: $1 hashes to $got, the tree pins $want; refused" >&2; exit 1; }
}

if [ ! -f "$dir/.seeded" ]; then
    ci=$here/jvm/.jk/ci
    pins=$ci/ci-bootstrap.sha256
    version=$(tr -d ' \r\n' < "$ci/ci-bootstrap-version")
    releases=${JK_BOOTSTRAP_RELEASES:-https://jumpkick.build/releases}
    case "$(uname -s)" in Linux) os=linux ;; Darwin) os=macos ;; *) echo "build-home.sh: no pinned jk client for $(uname -s)" >&2; exit 1 ;; esac
    case "$(uname -m)" in x86_64|amd64) arch=x86_64 ;; aarch64|arm64) arch=aarch64 ;; *) echo "build-home.sh: no pinned jk client for $(uname -m)" >&2; exit 1 ;; esac
    rm -rf "$h" "$dir/m2" "$dir/jdks" "$u" "$dir/tmp" "$dir/download"
    mkdir -p "$h/bin" "$h/lib" "$dir/m2/repository" "$dir/jdks" "$u" "$dir/tmp" "$dir/download"
    dl=$dir/download
    client=jk-$os-$arch-$version.gz
    engine=jk-engine-$version.jar
    fetch "$client"
    fetch "$engine"
    gunzip -c "$dl/$client" > "$h/bin/jk"
    chmod +x "$h/bin/jk"
    ln -f "$h/bin/jk" "$h/bin/jkx"
    if [ -n "${JK_PACK_SEED_M2:-}" ]; then
        rmdir "$dir/m2/repository"
        cp -a --reflink=auto "$JK_PACK_SEED_M2" "$dir/m2/repository" 2>/dev/null || cp -a "$JK_PACK_SEED_M2" "$dir/m2/repository"
    fi
    if [ -n "${JK_PACK_SEED_JDKS:-}" ]; then
        for j in "$JK_PACK_SEED_JDKS"/*; do
            [ -d "$j" ] && [ ! -L "$j" ] && { cp -a --reflink=auto "$j" "$dir/jdks/" 2>/dev/null || cp -a "$j" "$dir/jdks/"; }
        done
        # JDK copies come out read-only, as jk installs them: keep the tree removable.
        chmod -R u+w "$dir/jdks"
    fi
    # The engine jar the client would otherwise fetch on its first start, put where it looks.
    # shellcheck disable=SC2046
    env $(env_lines) "$h/bin/jk" self materialize "$h/bin/jk" "$dl/$engine" >/dev/null
    # shellcheck disable=SC2046
    env $(env_lines) "$h/bin/jk" --version >&2
    : > "$dir/.seeded"
fi
env_lines
