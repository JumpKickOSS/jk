#!/usr/bin/env bash
# Runs a command in a sandbox shaped like a CI runner rather than in the owner's session, so that
# what passes here for a reason of this workstation's (its host name, a coding agent's CLI or
# variables, a JDK or a store under the owner's home, a short temp path) fails here as on a
# runner. bwrap (bubblewrap) makes it: a host name of its own (runner-x1), an empty HOME, no
# directory of the owner's home but the ones the run needs, bound where they are and read-only
# (the checkout and its git directory, Go, its module cache, the JDK, Node, the Maven the Maven
# tests drive and its seeded repository, the Gradle the Gradle tests drive and their seed, the Node
# tests' seed of package managers and packages, the JDKs of the tests that need more than one, the Java pack's build home, the directories of PATH), the
# Go build cache writable, the system's /usr and /etc read-only, its own
# XDG_RUNTIME_DIR (/run/user/<uid>, empty and private, as a runner's systemd session has), process and
# IPC namespaces (whatever the command leaves running ends with it), and an environment of the
# few variables named below. The network is the machine's.
#
# Its root file system is a directory of the run's, and HOME, the temp directory and /tmp lie on it,
# as a runner's lie on its own disk: a home bound from the machine would make this a container that
# shares one, which jk gives a daemon of its own (internal/transport/environment_linux.go).
#
#   scripts/ci/sandbox.sh <dir> [VAR=value...] <command...>
#
# <dir> is the run's own directory, <dir>/root the sandbox's root (HOME is <dir>/home in it, empty);
# TMPDIR, unless a VAR=value names it, is <dir>/tmp in it, and either way starts empty. A VAR=value sets the variable inside. Kept from the caller's
# environment: PATH (narrowed by the caller), GOCACHE, GOMODCACHE (from `go env` when unset),
# GOFLAGS, GOMAXPROCS, GORACE, JK_FORGE_CLI, JK_PACK_BUILD_HOME, and every JK_E2E_* variable.
# JAVA_HOME is the JDK the `java` on PATH belongs to, as setup-java gives a runner one.
#
# Without bwrap (macOS, a machine without user namespaces) or with JK_SANDBOX=0 the command runs
# in the caller's session with only that environment, and the script says so on stderr.
set -uo pipefail

dir=${1:?usage: sandbox.sh <dir> [VAR=value...] <command...>}
shift
case "$dir" in
/*) ;;
*) echo "sandbox: $dir must be an absolute path" >&2; exit 2 ;;
esac
root=$(git rev-parse --show-toplevel) || exit 2
gitdir=$(cd "$root" && cd "$(git rev-parse --git-common-dir)" && pwd) || exit 2

sethome="$dir/home"
rm -rf "$sethome"
mkdir -p "$sethome" "$dir/tmp" || exit 2

vars=(HOME="$sethome" USER="${USER:-runner}" LOGNAME="${USER:-runner}" LANG=C.UTF-8 TMPDIR="$dir/tmp"
  PATH="$PATH" GOCACHE="${GOCACHE:-$(go env GOCACHE)}" GOMODCACHE="${GOMODCACHE:-$(go env GOMODCACHE)}")
for v in GOFLAGS GOMAXPROCS GORACE JK_FORGE_CLI JK_PACK_BUILD_HOME $(compgen -e | grep '^JK_E2E_'); do
  [ -n "${!v+x}" ] && vars+=("$v=${!v}")
done
binds=()
ro() { local p; for p in "$@"; do [ -n "$p" ] && [ -e "$p" ] && binds+=(--ro-bind "$p" "$p"); done; }
rw() { local p; for p in "$@"; do [ -n "$p" ] && mkdir -p "$p" && binds+=(--bind "$p" "$p"); done; }
if java=$(command -v java 2>/dev/null); then
  jdk=$(dirname "$(dirname "$(readlink -f "$java")")")
  # A runtime alone fails the Java tests one by one, each for a reason that names no JDK.
  [ -x "$jdk/bin/javac" ] || { echo "sandbox: the java on PATH ($jdk) has no javac: put a JDK's bin first on PATH" >&2; exit 2; }
  vars+=(JAVA_HOME="$jdk")
  ro "$jdk"
fi
if node=$(command -v node 2>/dev/null); then ro "$(dirname "$(dirname "$(readlink -f "$node")")")"; fi
ro "$(go env GOROOT)" "$root" "$gitdir" "${JK_PACK_BUILD_HOME:-}" "${JK_E2E_MAVEN_HOME:-}" "${JK_E2E_MAVEN_REPO:-}" \
  "${JK_E2E_GRADLE_HOME:-}" "${JK_E2E_GRADLE_SEED:-}" "${JK_E2E_NODE_SEED:-}" "${JK_E2E_JDKS:-}"
# The leading VAR=value words, set last (they win), and any directory they name made reachable:
# a TMPDIR of the caller's own is written to.
while [ $# -gt 0 ] && [[ $1 == [A-Za-z_]*=* ]]; do
  vars+=("$1")
  shift
done
[ $# -gt 0 ] || { echo "usage: sandbox.sh <dir> [VAR=value...] <command...>" >&2; exit 2; }
for kv in "${vars[@]}"; do
  case "${kv%%=*}" in
  GOMODCACHE) ro "${kv#*=}" ;;
  GOCACHE) rw "${kv#*=}" ;;
  TMPDIR) tmp=${kv#*=} ;;
  PATH)
    IFS=: read -ra onpath <<<"${kv#*=}"
    for p in "${onpath[@]}"; do case "$p" in /usr/* | /bin | /sbin) ;; *) ro "$p" ;; esac; done
    ;;
  esac
done

if [ "${JK_SANDBOX:-1}" = 0 ] || ! command -v bwrap >/dev/null 2>&1; then
  echo "sandbox: no bwrap (or JK_SANDBOX=0): running in this session with the sandbox's environment only" >&2
  exec env -i "${vars[@]}" ${XDG_RUNTIME_DIR:+XDG_RUNTIME_DIR="$XDG_RUNTIME_DIR"} "$@"
fi
sandroot="$dir/root"
rm -rf "$sandroot"
mkdir -p "$sandroot/tmp" "$sandroot$sethome" "$sandroot$tmp" || exit 2
chmod 1777 "$sandroot/tmp"
# /etc/resolv.conf may point into /run (systemd-resolved): that one directory is kept.
run=()
[ -d /run/systemd/resolve ] && run=(--ro-bind /run/systemd/resolve /run/systemd/resolve)
uid=$(id -u)
exec bwrap --unshare-uts --hostname runner-x1 --unshare-pid --unshare-ipc --die-with-parent --bind "$sandroot" / \
  --ro-bind /usr /usr --symlink usr/bin /bin --symlink usr/sbin /sbin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
  --ro-bind /etc /etc --ro-bind /sys /sys --proc /proc --dev /dev --tmpfs /run "${run[@]}" --perms 0700 --dir "/run/user/$uid" \
  "${binds[@]}" --chdir "$(pwd)" \
  env -i "${vars[@]}" XDG_RUNTIME_DIR="/run/user/$uid" "$@"
