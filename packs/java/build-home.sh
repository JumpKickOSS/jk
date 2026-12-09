#!/bin/sh
# A private home for the released Java jk that assemble.sh builds the pack host with, made once and
# reused, so a pack build never reads or writes the owner's ~/.jk, ~/.m2, ~/.gradle or ~/.gitconfig
# as its own, and needs no installed jk and no other checkout.
#
#   build-home.sh <dir>          makes <dir> once (later calls only print), then prints the
#                                environment the Java jk runs under, one VAR=value per line
#   build-home.sh <dir> --stop   stops the private engine that builds left running there and
#                                returns once it has exited
#
# The jk is the Java-only release that jvm/.jk/ci/ci-bootstrap-version names, downloaded from
# $JK_BOOTSTRAP_URL/<version>/ (default https://storage.googleapis.com/jumpkick/bootstrap: copies
# of what that jk needs, not a release, nothing to install; jumpkick.build no longer serves
# Java-era releases) and refused unless the client for this host and the engine jar hash to the
# digests in jvm/.jk/ci/ci-bootstrap.sha256 (the digests in the tree are the trust root; nothing
# the location says at build time is believed). The same base serves what that jk fetches on its
# own while it builds: its plugin jars at its version from $JK_BOOTSTRAP_URL/repo/ (it reads
# JK_OFFICIAL_REPO_URL), each checked against its release's jk-repo-<version>.sha256, which it
# reads from $JK_BOOTSTRAP_URL/<version>/ (JK_RELEASES_URL) and checks against that release's
# SHA256SUMS and its signature by the release key built into the pinned client.
# The store and the Maven repository start empty: the first build fetches its dependencies from
# Maven Central and Google's Maven repository, and jk installs the JDK it needs into <dir>/jdks.
# Linux (x86_64, aarch64), macOS (aarch64) and Windows (x86_64, under Git for Windows' sh: the
# release's zip, unpacked with Windows' tar).
# Two optional seeds, read only and copied with reflinks where the file system has them, save
# that download (an agent's build on a shared machine should use them to stay off Central's quota):
#
#   JK_PACK_SEED_M2     a Maven repository (a directory of group paths) to start from
#   JK_PACK_SEED_JDKS   a directory of JDK homes (for example temurin-25.0.4.1) to start from
set -eu
dir=${1:?usage: build-home.sh <dir> [--stop]}
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$dir"
# On Windows (Git for Windows' sh) every path below is in the C:/... form, which this shell and the
# native jk.exe and java.exe read alike.
case "$(uname -s)" in
MINGW*|MSYS*|CYGWIN*) win=1; dir=$(cd "$dir" && pwd -W) ;;
*) win=0; dir=$(cd "$dir" && pwd) ;;
esac
case "$dir" in
"$HOME"/.jk*|"$HOME"/.m2*|"$HOME"/.gradle*|"$HOME") echo "build-home.sh: $dir is the owner's home" >&2; exit 2 ;;
esac
if [ "$win" = 1 ] && [ -n "${USERPROFILE:-}" ]; then
    p=$(cygpath -m "$USERPROFILE")
    case "$dir" in "$p"/.jk*|"$p"/.m2*|"$p"/.gradle*|"$p") echo "build-home.sh: $dir is the owner's home" >&2; exit 2 ;; esac
fi
h=$dir/jkhome
base=${JK_BOOTSTRAP_URL:-https://storage.googleapis.com/jumpkick/bootstrap}
base=${base%/}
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
JK_RELEASES_URL=$base
JK_OFFICIAL_REPO_URL=$base/repo/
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
    if [ "$win" = 1 ]; then
        cat <<EOF
APPDATA=$u/AppData/Roaming
LOCALAPPDATA=$u/AppData/Local
TEMP=$dir/tmp
TMP=$dir/tmp
EOF
    fi
}

if [ "${2:-}" = --stop ]; then
    if [ "$win" = 1 ]; then
        # No /proc or ps -E for a native process here: the client stops the engine of this home
        # (and no other: JK_HOME names it).
        # shellcheck disable=SC2046
        if [ -x "$h/bin/jk.exe" ]; then env $(env_lines) "$h/bin/jk.exe" engine stop >/dev/null 2>&1 || true; fi
        exit 0
    fi
    stopped=
    for f in "$h"/state/engine/*.pid; do
        [ -f "$f" ] || continue
        pid=$(tr -dc 0-9 < "$f")
        [ -n "$pid" ] || continue
        # Only a process whose environment names this home is ours to stop.
        if [ -r "/proc/$pid/environ" ] && tr '\0' ' ' < "/proc/$pid/environ" | grep -q "JK_HOME=$h "; then
            kill "$pid" 2>/dev/null && stopped="$stopped $pid"
        elif [ ! -d /proc ] && ps -E -p "$pid" -o command= 2>/dev/null | grep -q "JK_HOME=$h "; then
            kill "$pid" 2>/dev/null && stopped="$stopped $pid"
        fi
    done
    # Returns once each signalled engine is gone, so the next build in this home starts a fresh
    # one: 0.1 s polls, at most 30 s.
    for pid in $stopped; do
        n=0
        while kill -0 "$pid" 2>/dev/null; do
            if [ "$n" -ge 300 ]; then
                echo "build-home.sh: the engine $pid of $h is still running 30 s after it was told to stop" >&2
                exit 1
            fi
            sleep 0.1
            n=$((n + 1))
        done
    done
    exit 0
fi

sha256() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
    elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | cut -d' ' -f1
    else openssl dgst -sha256 "$1" | awk '{print $NF}'
    fi
}

# fetch <name>: downloads pinned file <name> into $dl and checks it against the pinned digest.
fetch() {
    want=$(awk -v n="$1" '!/^#/ && $2 == n { print $1 }' "$pins")
    [ -n "$want" ] || { echo "build-home.sh: $pins pins no digest for $1" >&2; exit 1; }
    curl -fsSL --proto =https --proto-redir =https -o "$dl/$1" "$base/$version/$1" \
        || { echo "build-home.sh: could not download $base/$version/$1" >&2; exit 1; }
    got=$(sha256 "$dl/$1")
    [ "$got" = "$want" ] || { echo "build-home.sh: $1 hashes to $got, the tree pins $want; refused" >&2; exit 1; }
}

if [ ! -f "$dir/.seeded" ]; then
    ci=$here/jvm/.jk/ci
    pins=$ci/ci-bootstrap.sha256
    version=$(tr -d ' \r\n' < "$ci/ci-bootstrap-version")
    case "$(uname -s)" in Linux) os=linux ;; Darwin) os=macos ;; MINGW*|MSYS*|CYGWIN*) os=windows ;; *) echo "build-home.sh: no pinned jk client for $(uname -s)" >&2; exit 1 ;; esac
    case "$(uname -m)" in x86_64|amd64) arch=x86_64 ;; aarch64|arm64) arch=aarch64 ;; *) echo "build-home.sh: no pinned jk client for $(uname -m)" >&2; exit 1 ;; esac
    rm -rf "$h" "$dir/m2" "$dir/jdks" "$u" "$dir/tmp" "$dir/download"
    mkdir -p "$h/bin" "$h/lib" "$dir/m2/repository" "$dir/jdks" "$u" "$dir/tmp" "$dir/download"
    if [ "$win" = 1 ]; then mkdir -p "$u/AppData/Roaming" "$u/AppData/Local"; fi
    dl=$dir/download
    engine=jk-engine-$version.jar
    if [ "$win" = 1 ]; then
        # The Windows client is a zip holding jk.exe; Windows' own tar (bsdtar) reads zips.
        client=jk-$os-$arch-$version.zip
        fetch "$client"
        "$(cygpath -u "${SYSTEMROOT:-C:/Windows}")/System32/tar.exe" -xf "$dl/$client" -C "$h/bin" jk.exe
        cp "$h/bin/jk.exe" "$h/bin/jkx.exe"
        jk=$h/bin/jk.exe
    else
        client=jk-$os-$arch-$version.gz
        fetch "$client"
        gunzip -c "$dl/$client" > "$h/bin/jk"
        chmod +x "$h/bin/jk"
        ln -f "$h/bin/jk" "$h/bin/jkx"
        jk=$h/bin/jk
    fi
    fetch "$engine"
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
    env $(env_lines) "$jk" self materialize "$jk" "$dl/$engine" >/dev/null
    # shellcheck disable=SC2046
    env $(env_lines) "$jk" --version >&2
    : > "$dir/.seeded"
fi
env_lines
