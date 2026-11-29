#!/bin/sh
# Runs "$@" with the old jk checkout, its worktrees, the fleet worktrees, the Go source trees, the
# cut tree itself and the owner's homes hidden behind empty tmpfs mounts (a read sees an empty
# directory, a write lands in memory and is gone), and with a private HOME, Go caches and TMPDIR
# under $K. Only directories that exist are hidden (bwrap would create a missing mount point).
#   K=/var/tmp/<scratch> PROOF_PATH=<the tool directories to keep> hidden.sh <command>
set -eu
H=$HOME
K=${K:?set K to a scratch directory}
mkdir -p "$K/home" "$K/tmp" "$K/gomod" "$K/gocache"
# PROOF_ENV: more VAR=value words, split on purpose.
# shellcheck disable=SC2086
set -- env -i PATH="${PROOF_PATH:-/usr/local/bin:/usr/bin:/bin}" HOME="$K/home" USER=proof LANG=C.UTF-8 TERM=dumb \
  TMPDIR="$K/tmp" GOMODCACHE="$K/gomod" GOCACHE="$K/gocache" GOFLAGS=-modcacherw GOTOOLCHAIN=local \
  JK_FORGE_CLI=0 XDG_CONFIG_HOME="$K/home/.config" XDG_CACHE_HOME="$K/home/.cache" \
  GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null ${PROOF_ENV:-} "$@"
hide=""
for d in src/oss/jk src/oss/jk-java src/oss/jk-wt src/oss/jkd src/oss/jkd-wt src/oss/jk-new src/wt \
         .jk .m2 .gradle .jdks .config/gh go .cache/go-build; do
    [ -d "$H/$d" ] && hide="$hide --tmpfs $H/$d"
done
[ -f "$H/.gitconfig" ] && hide="$hide --ro-bind /dev/null $H/.gitconfig"
# shellcheck disable=SC2086
exec bwrap --dev-bind / / $hide --die-with-parent "$@"
