#!/usr/bin/env bash
# Tests scripts/release/channels.sh on a fixture release: six small archives and the two installers, SHA256SUMS signed
# with a throwaway key, the release's jk.rb and jk.json from jk-dist manifests (as build.sh makes
# them). No network. Run by scripts/ci/checks.sh; it runs the same on a workstation.
#
#   scripts/release/channels-test.sh
set -euo pipefail
cd "$(dirname "$0")/../.."
root="$PWD"
work="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/var/tmp}}/jk-channels-test.XXXXXX")"
trap 'rm -rf "$work"' EXIT
fail() { echo "channels-test.sh: FAIL: $*" >&2; exit 1; }
# From stdin: given a name with a backslash (the Windows runner's temp), sha256sum escapes its line with a leading "\".
sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum <"$1"; else shasum -a 256 <"$1"; fi | cut -d' ' -f1; }
distcmd="$work/jk-dist$(go env GOEXE)"
go build -o "$distcmd" ./internal/release/cmd/jk-dist

V=9.8.7
BASE=https://releases.example/jk
archives="jk-$V-darwin-amd64.tar.gz jk-$V-darwin-arm64.tar.gz jk-$V-linux-amd64.tar.gz jk-$V-linux-arm64.tar.gz jk-$V-windows-amd64.zip jk-$V-windows-arm64.zip"
mkdir -p "$work/keys" "$work/site/$V"
"$distcmd" keygen -out "$work/keys/release.key" -pub "$work/keys/release.pub"
"$distcmd" keygen -out "$work/keys/other.key" -pub "$work/keys/other.pub"
export JK_RELEASE_KEYS
JK_RELEASE_KEYS="$(cat "$work/keys/release.pub")"
export JK_RELEASES_URL="$BASE"

# The fixture release: real archives, each naming itself, so every digest differs. A .tar.gz holds
# bin/jk; a .zip holds nothing and its name as its comment: no zip tool.
rel="$work/site/$V"
for a in $archives; do
  case "$a" in
    *.tar.gz)
      mkdir -p "$work/tree/bin" && printf 'fixture %s\n' "$a" >"$work/tree/bin/jk"
      # Through stdout: GNU tar reads "D:..." after -f (the Windows runner's temp) as a remote host.
      (cd "$work/tree" && tar -czf - bin) >"$rel/$a"
      ;;
    *.zip)
      # The end record alone: no entries, and the comment's length, two bytes little-endian.
      # shellcheck disable=SC2059
      {
        printf 'PK\005\006'; printf '\000%.0s' $(seq 16)
        printf "\\$(printf %03o ${#a})\\000"; printf '%s' "$a"
      } >"$rel/$a"
      ;;
  esac
done
cp install.sh install.ps1 "$rel/"
(cd "$rel" && for a in $archives install.sh install.ps1; do printf '%s  %s\n' "$(sha "$a")" "$a"; done) >"$rel/SHA256SUMS"
"$distcmd" manifests -site "$work/site" -version "$V" -base "$BASE" -out "$rel" >/dev/null
"$distcmd" sign -site "$work/site" -version "$V" -key-file "$work/keys/release.key" >/dev/null
pristine="$work/pristine"
cp -R "$rel" "$pristine"
reset() { rm -rf "$rel" "$work/out"; cp -R "$pristine" "$rel"; }

# refused WHAT WANT SCRIPT-ARGS...: channels.sh exits non-zero, says WANT, and writes no output.
refused() {
  local what="$1" want="$2"
  shift 2
  if scripts/release/channels.sh "$@" >"$work/log" 2>&1; then
    cat "$work/log" >&2
    fail "$what: accepted"
  fi
  grep -qF -- "$want" "$work/log" || { cat "$work/log" >&2; fail "$what: refused without saying \"$want\""; }
  [ ! -e "$work/out" ] || fail "$what: refused but wrote $work/out"
  echo "ok: refused: $what"
}

# A flat download, relative paths: the two files, every archive at its URL with its digest.
(cd "$work" && "$root/scripts/release/channels.sh" "v$V" "site/$V" out >/dev/null)
rb="$work/out/homebrew-tap/Formula/jk.rb"
js="$work/out/scoop-bucket/jk.json"
[ -f "$rb" ] && [ -f "$js" ] || fail "no Formula/jk.rb or jk.json under out/"
[ "$(find "$work/out" -type f | wc -l | tr -d ' ')" = 2 ] || fail "out/ holds more than the two files: $(find "$work/out" -type f)"
cmp -s "$rb" "$rel/jk.rb" || fail "jk.rb is not the release's"
cmp -s "$js" "$rel/jk.json" || fail "jk.json is not the release's"
grep -A2 -F "url \"$BASE/$V/install.sh\"" "$rb" | grep -qF "sha256 \"$(sha "$rel/install.sh")\"" || fail "jk.rb does not pin install.sh at $BASE/$V with its digest"
grep -qF "\"url\": \"$BASE/$V/install.ps1\"" "$js" || fail "jk.json does not name install.ps1 at $BASE/$V"
grep -qF "\"hash\": \"$(sha "$rel/install.ps1")\"" "$js" || fail "jk.json does not pin install.ps1's digest"
grep -qx '  version "'"$V"'"' "$rb" || fail "jk.rb does not say version $V"
grep -qx '  "version": "'"$V"'"' "$js" || fail "jk.json does not say version $V"
echo "ok: flat download: Formula/jk.rb (install.sh) and jk.json (install.ps1), the release's bytes, each digest the signed SHA256SUMS's"

# A site directory (VERSION/ under DIR), the release's jk.rb and jk.json absent: written from
# SHA256SUMS alone, and the same bytes.
rm -rf "$work/out"
mv "$rel/jk.rb" "$rel/jk.json" "$work/"
scripts/release/channels.sh "$V" "$work/site" "$work/out" >"$work/log"
grep -qF "holds no jk.rb" "$work/log" || fail "a release without jk.rb not said"
if ! cmp -s "$work/out/homebrew-tap/Formula/jk.rb" "$work/jk.rb" || ! cmp -s "$work/out/scoop-bucket/jk.json" "$work/jk.json"; then
  fail "a site directory without the release's files gives other bytes"
fi
echo "ok: site directory, no jk.rb/jk.json in the release: the same two files"
reset

rm "$rel/jk-$V-linux-arm64.tar.gz"
refused "a missing archive" "jk-$V-linux-arm64.tar.gz" "$V" "$rel" "$work/out"
reset

printf x >>"$rel/jk-$V-windows-amd64.zip"
refused "an archive with other bytes" "jk-$V-windows-amd64.zip: sha256" "$V" "$rel" "$work/out"
reset

sed "s/jk-$V-darwin-arm64.tar.gz/jk-$V-darwin-arm64.tgz/" "$rel/SHA256SUMS" >"$work/sums" && mv "$work/sums" "$rel/SHA256SUMS"
refused "a SHA256SUMS changed under its signature" "SHA256SUMS" "$V" "$rel" "$work/out"
reset

"$distcmd" sign -site "$work/site" -version "$V" -key-file "$work/keys/other.key" >/dev/null 2>&1 || true
rm "$rel/SHA256SUMS.sig"
"$distcmd" sign -site "$work/site" -version "$V" -key-file "$work/keys/other.key" >/dev/null
refused "a SHA256SUMS signed by a key not trusted" "not release $V as signed" "$V" "$rel" "$work/out"
reset

rm "$rel/SHA256SUMS.sig"
refused "no SHA256SUMS.sig" "no SHA256SUMS.sig" "$V" "$rel" "$work/out"
reset

sed 's/brew upgrade changes/brew reinstall changes/' "$rel/jk.rb" >"$work/rb" && mv "$work/rb" "$rel/jk.rb"
refused "a release jk.rb other than SHA256SUMS gives" "the release's jk.rb differs" "$V" "$rel" "$work/out"
reset

refused "another version than DIR holds" "9.8.8/SHA256SUMS has no archive for" 9.8.8 "$rel" "$work/out"
echo "channels-test.sh: ok"
