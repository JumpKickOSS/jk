#!/bin/sh
# Seeds what the node pack's e2e tests need offline beyond Node and npm, then prints the variable
# the tests take it from (JK_E2E_NODE_SEED=<dir>). The seed holds:
#
#   <dir>/tools/bin    pnpm and Yarn 1 (classic), installed by npm
#   <dir>/berry/bin    Yarn 4 (berry), installed by npm from @yarnpkg/cli-dist
#   <dir>/bun/bin      Bun, from its GitHub release, checked against the release's SHASUMS256.txt
#   <dir>/npm-cache    npm's cache after installing the fixture below (the tests copy it
#                      into each test's private cache and install with --offline)
#   <dir>/fixtures/ts  package.json and package-lock.json of a project depending on TypeScript and
#                      Vitest alone (the tests lay their sources beside a copy)
#   <dir>/fixtures/ts6 the same for TypeScript 6 alone, the last compiler with a JavaScript API:
#                      the node pack's TypeScript host checks with it, warm between builds
#   <dir>/fixtures/ts39, ts47, ts49, ts53, ts59, ts70
#                      the same for TypeScript 3.9, 4.7, 4.9, 5.3, 5.9 and 7.0: the exact facts' tests run
#                      on each (packs/node/facts_test.go, tsCompilers)
#   <dir>/fixtures/vue the same for TypeScript 6, vue and vue-tsc: the host reads Vue components
#                      through the project's own vue-tsc (the tests that need it skip without it)
#   <dir>/fixtures/vue20, vue21, vue22, vue30, vue31, vue32, vue33
#                      the same for the last vue-tsc of each earlier line, on a TypeScript of its time: each
#                      generates other code from a component, so the uses in one are tested on every line
#
#   test-seed.sh <seed dir> [--also <os>-<cpu>]...
#
# --also caches what the TypeScript fixture installs on another system too, named as Node names it
# (win32-x64, darwin-arm64), so that a seed made here serves the tests there but for its tools (a
# Windows lane driven from Linux: scripts/ci/remote-windows.sh).
#
#   env $(packs/node/test-seed.sh /var/tmp/me/node-seed) go test ./e2e -run TestNode
#
# npm (the one on PATH) runs with a private HOME and cache under the seed's parent (never ~/.npm,
# ~/.cache or ~/.config), from the npm registry and GitHub. Without the seed the tests that need
# it skip, and fail under CI. Versions are pinned below; the seed is about 310 MB, most of it Bun
# (100 MB) and pnpm (66 MB). It is the machine's own: Bun and TypeScript 7's native compiler are
# its OS's and architecture's, so each OS makes its seed whole (CI caches one per OS and architecture,
# keyed on this file). On Windows it runs in Git Bash and prints a Windows path.
set -eu
seed=${1:?usage: test-seed.sh <seed dir> [--also <os>-<cpu>]...}
shift
also=""
while [ $# -gt 0 ]; do
  case "$1 ${2:-}" in
  "--also "*[a-z0-9]-[a-z0-9]*) also="$also $2" ;;
  *) echo "usage: test-seed.sh <seed dir> [--also <os>-<cpu>]..." >&2; exit 2 ;;
  esac
  shift 2
done
command -v npm >/dev/null || { echo "test-seed.sh: no npm on PATH" >&2; exit 2; }
pnpm_v=12.31.0 yarn1_v=1.22.22 berry_v=4.19.0 bun_v=1.5.0 vitest_v=5.1.2 typescript_v=7.1.2 typescript6_v=6.0.3 vue_v=3.5.48 vuetsc_v=3.4.5
mkdir -p "$seed"
# Git Bash's pwd is /d/a/...: npm and the tests (native Windows programs) are given D:/a/... (-W).
windows=false exe=""
case "$(uname -s)" in MINGW* | MSYS* | CYGWIN*) windows=true exe=.exe ;; esac
if $windows; then seed=$(cd "$seed" && pwd -W); else seed=$(cd "$seed" && pwd); fi
work=$(dirname "$seed")/node-seed-work.$$
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/home"
export HOME="$work/home" USERPROFILE="$work/home" npm_config_userconfig="$work/home/.npmrc" \
    npm_config_cache="$seed/npm-cache" npm_config_update_notifier=false \
    npm_config_fund=false npm_config_audit=false JK_FORGE_CLI=0 XDG_CONFIG_HOME="$work/home/.config" \
    XDG_CACHE_HOME="$work/home/.cache"
rm -rf "$seed/tools" "$seed/berry" "$seed/bun" "$seed/fixtures" "$seed/npm-cache"
# A global install's commands are in <prefix>/bin, but on Windows in <prefix> itself: there the
# prefix is <dir>/bin, so the tests find them in <dir>/bin on every OS.
global() {
  prefix=$1
  shift
  if $windows; then prefix=$prefix/bin; fi
  npm_config_cache="$work/cache" npm install -g --prefix "$prefix" "$@" >"$work/log" 2>&1 || { cat "$work/log" >&2; exit 1; }
}
global "$seed/tools" "pnpm@$pnpm_v" "yarn@$yarn1_v"
global "$seed/berry" "@yarnpkg/cli-dist@$berry_v"

case "$(uname -s)-$(uname -m)" in
Linux-x86_64) bunzip=bun-linux-x64 ;;
Linux-aarch64) bunzip=bun-linux-aarch64 ;;
Darwin-arm64) bunzip=bun-darwin-aarch64 ;;
Darwin-x86_64) bunzip=bun-darwin-x64 ;;
MINGW*-x86_64 | MSYS*-x86_64 | CYGWIN*-x86_64) bunzip=bun-windows-x64 ;;
*) echo "test-seed.sh: no Bun build for $(uname -s)-$(uname -m)" >&2; exit 2 ;;
esac
base=https://github.com/oven-sh/bun/releases/download/bun-v$bun_v
curl -fsSL -o "$work/$bunzip.zip" "$base/$bunzip.zip"
curl -fsSL -o "$work/SHASUMS256.txt" "$base/SHASUMS256.txt"
sum=sha256sum
command -v sha256sum >/dev/null || sum="shasum -a 256" # macOS before 15
(cd "$work" && grep " $bunzip.zip\$" SHASUMS256.txt | $sum -c - >/dev/null) || { echo "test-seed.sh: $bunzip.zip does not match SHASUMS256.txt" >&2; exit 1; }
# Git Bash has no unzip, and its tar is GNU tar, which reads no zip: Windows' own tar does.
if command -v unzip >/dev/null; then
  (cd "$work" && unzip -q "$bunzip.zip")
elif $windows; then
  (cd "$work" && "$(cygpath -u "$SYSTEMROOT")/System32/tar.exe" -xf "$bunzip.zip")
else
  echo "test-seed.sh: no unzip on PATH" >&2
  exit 2
fi
mkdir -p "$seed/bun/bin"
mv "$work/$bunzip/bun$exe" "$seed/bun/bin/bun$exe"

d="$seed/fixtures/ts"
mkdir -p "$d"
printf '{\n  "name": "ts-fixture",\n  "version": "1.0.0",\n  "private": true,\n  "devDependencies": { "typescript": "%s", "vitest": "%s" }\n}\n' "$typescript_v" "$vitest_v" >"$d/package.json"
# The lock from a throwaway cache, then the seed's cache from npm ci alone: the tarballs the lock
# names, without the registry's package documents (most of a cache's size).
(cd "$d" && npm_config_cache="$work/cache" npm install --no-audit --no-fund >"$work/log" 2>&1 &&
    rm -rf node_modules && npm ci --no-audit --no-fund >"$work/log" 2>&1) || { cat "$work/log" >&2; exit 1; }
rm -rf "$d/node_modules"
for p in $also; do # the compiler's and the bundler's native packages for that system
  (cd "$d" && npm ci --no-audit --no-fund --ignore-scripts --os="${p%%-*}" --cpu="${p#*-}" >"$work/log" 2>&1) || { cat "$work/log" >&2; exit 1; }
  rm -rf "$d/node_modules"
done

# typescript_fixture <name> <version> is a fixture depending on that TypeScript alone.
typescript_fixture() {
  d="$seed/fixtures/$1"
  mkdir -p "$d"
  printf '{\n  "name": "%s-fixture",\n  "version": "1.0.0",\n  "private": true,\n  "devDependencies": { "typescript": "%s" }\n}\n' "$1" "$2" >"$d/package.json"
  (cd "$d" && npm_config_cache="$work/cache" npm install --no-audit --no-fund >"$work/log" 2>&1 &&
      rm -rf node_modules && npm ci --no-audit --no-fund >"$work/log" 2>&1) || { cat "$work/log" >&2; exit 1; }
  rm -rf "$d/node_modules"
}
typescript_fixture ts6 "$typescript6_v"
typescript_fixture ts39 3.9.10
typescript_fixture ts47 4.7.4
typescript_fixture ts49 4.9.5
typescript_fixture ts53 5.3.3
typescript_fixture ts59 5.9.3
typescript_fixture ts70 7.0.2
for p in $also; do # its native compiler for that system
  (cd "$seed/fixtures/ts70" && npm ci --no-audit --no-fund --ignore-scripts --os="${p%%-*}" --cpu="${p#*-}" >"$work/log" 2>&1) || { cat "$work/log" >&2; exit 1; }
  rm -rf "$seed/fixtures/ts70/node_modules"
done

# vue_fixture <name> <TypeScript> <vue-tsc> is a fixture depending on those and vue.
vue_fixture() {
  d="$seed/fixtures/$1"
  mkdir -p "$d"
  printf '{\n  "name": "%s-fixture",\n  "version": "1.0.0",\n  "private": true,\n  "devDependencies": { "typescript": "%s", "vue": "%s", "vue-tsc": "%s" }\n}\n' "$1" "$2" "$vue_v" "$3" >"$d/package.json"
  (cd "$d" && npm_config_cache="$work/cache" npm install --no-audit --no-fund >"$work/log" 2>&1 &&
      rm -rf node_modules && npm ci --no-audit --no-fund >"$work/log" 2>&1) || { cat "$work/log" >&2; exit 1; }
  rm -rf "$d/node_modules"
}
vue_fixture vue "$typescript6_v" "$vuetsc_v"
vue_fixture vue20 5.3.3 2.0.29
vue_fixture vue21 5.3.3 2.1.10
vue_fixture vue22 5.9.3 2.2.12
vue_fixture vue30 5.9.3 3.0.11
vue_fixture vue31 5.9.3 3.1.8
vue_fixture vue32 5.9.3 3.2.9
vue_fixture vue33 5.9.3 3.3.14
rm -rf "$seed/npm-cache/_logs" "$seed/npm-cache/_update-notifier-last-checked"
echo "JK_E2E_NODE_SEED=$seed"
