#!/usr/bin/env bash
# The dashboard (web/, whose dist/ the jk executable embeds) built by the released jk that
# packs/java/build-jk.sha256 pins, in the private build home packs/java/build-home.sh makes: no
# installed jk. The packages come from web/package-lock.json alone, their install scripts not run
# (web/.npmrc), and are built by the one Node that web/jk.toml names.
#
#   scripts/ci/web.sh          the type check and the build, all a release needs
#   scripts/ci/web.sh --test   the lint and the tests too
#
# Built from a commit (no change under web/), dist/ gets the stamp that the release build asks for
# (build.json, internal/release/dist/web.go).
#
#   JK_PACK_BUILD_HOME  the build home (default $RUNNER_TEMP/jk-pack-build, else
#                       /var/tmp/jk-pack-build); never the owner's ~/.jk
set -euo pipefail
case "${1:-}" in
"") verb=(build -S) ;;
--test) verb=(test) ;;
*) echo "usage: web.sh [--test]" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/../.."
home="${JK_PACK_BUILD_HOME:-${RUNNER_TEMP:-/var/tmp}/jk-pack-build}"
PATH=$(printf '%s' "$PATH" | tr ':' '\n' | grep -v "^$HOME/\.jk" | paste -sd: -)
export PATH JK_FORGE_CLI=0
benv=$(packs/java/build-home.sh "$home")
jk=$(printf '%s\n' "$benv" | sed -n 's/^JK_HOME=//p')/bin/jk
trap 'packs/java/build-home.sh "$home" --stop' EXIT
packs/java/build-home.sh "$home" --stop # one a killed run left has that run's environment
# shellcheck disable=SC2086 # one VAR=value per word is wanted
env $benv "$jk" --no-ansi "${verb[@]}" -m web
[ -s web/dist/index.html ] || { echo "web.sh: the build left no web/dist/index.html" >&2; exit 1; }
if [ -z "$(git status --porcelain -- web)" ]; then
  printf '{"commit":"%s"}\n' "$(git rev-parse HEAD)" >web/dist/build.json
else
  rm -f web/dist/build.json
  echo "web.sh: web/ has changes that are in no commit: a release does not take this build"
fi
