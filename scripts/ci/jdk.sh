#!/usr/bin/env bash
# Downloads the JDK packs/java/host-jdk.json pins for this machine into <dir>, verifies its SHA-256
# and prints its home. What <dir> holds is replaced.
#
#   scripts/ci/jdk.sh <dir>
set -euo pipefail
dir=${1:?usage: jdk.sh <dir>}
table="$(cd "$(dirname "$0")/../.." && pwd)/packs/java/host-jdk.json"
case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
MINGW* | MSYS*) os=windows ;;
*) echo "jdk.sh: no pinned JDK for $(uname -s)" >&2; exit 1 ;;
esac
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) echo "jdk.sh: no pinned JDK for $(uname -m)" >&2; exit 1 ;;
esac
# tr: jq on Windows ends its lines in CR LF.
entry=$(jq -r --arg os "$os" --arg arch "$arch" '.baseUrl as $base | .entries[]
  | select(.platform.os == $os and .platform.arch == $arch)
  | [$base + .url, .sha256, .archive, .homeSubdir // ""] | join("|")' "$table" | tr -d '\r')
[ -n "$entry" ] || { echo "jdk.sh: $table has no entry for $os $arch" >&2; exit 1; }
IFS='|' read -r url sha archive sub <<<"$entry"
[ "$os" != windows ] || dir=$(cygpath -m "$dir")
rm -rf "$dir"
mkdir -p "$dir/unpacked"
curl -fsSL --retry 4 --retry-all-errors --connect-timeout 20 -o "$dir/archive" "$url"
if command -v sha256sum >/dev/null; then got=$(sha256sum <"$dir/archive"); else got=$(shasum -a 256 <"$dir/archive"); fi
got=${got%% *}
[ "$got" = "$sha" ] || { echo "jdk.sh: $url is $got, not the pinned $sha" >&2; exit 1; }
# Windows' own tar reads a zip; Git's bash has no unzip, and its GNU tar reads none.
if [ "$archive" = zip ]; then tar=$(cygpath -u "$SYSTEMROOT/System32/tar.exe"); else tar=tar; fi
"$tar" -xf "$dir/archive" -C "$dir/unpacked"
rm "$dir/archive"
top=("$dir"/unpacked/*)
printf '%s\n' "${top[0]}${sub:+/$sub}"
