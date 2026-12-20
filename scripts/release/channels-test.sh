#!/usr/bin/env bash
# Tests scripts/release/channels.sh on a fixture release: six small archives, SHA256SUMS signed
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

# The fixture release: real archives, each naming itself, so every digest differs, each with
# ENTRY at its root (jk-dist verify refuses a platform archive without it). A .tar.gz holds bin/jk
# and ENTRY; a .zip holds an empty ENTRY, stored, whose comment is its name: no zip tool.
rel="$work/site/$V"
for a in $archives; do
  case "$a" in
    *.tar.gz)
      mkdir -p "$work/tree/bin" && printf 'fixture %s\n' "$a" >"$work/tree/bin/jk" && : >"$work/tree/ENTRY"
      # Through stdout: GNU tar reads "D:..." after -f (the Windows runner's temp) as a remote host.
      (cd "$work/tree" && tar -czf - bin ENTRY) >"$rel/$a"
      ;;
    *.zip)
      # A local header (30 bytes and the name: version 20, nothing else but the name's length 5),
      # the central directory's one entry (46 and the name), then the end record: one entry, the
      # directory 51 bytes long at offset 35, and the comment's length, two bytes little-endian.
      # shellcheck disable=SC2059
      {
        printf 'PK\003\004\024\000'; printf '\000%.0s' $(seq 20); printf '\005\000\000\000ENTRY'
        printf 'PK\001\002\024\000\024\000'; printf '\000%.0s' $(seq 20); printf '\005\000'; printf '\000%.0s' $(seq 16); printf 'ENTRY'
        printf 'PK\005\006\000\000\000\000\001\000\001\000\063\000\000\000\043\000\000\000'
        printf "\\$(printf %03o ${#a})\\000"; printf '%s' "$a"
      } >"$rel/$a"
      ;;
  esac
done
(cd "$rel" && for a in $archives; do printf '%s  %s\n' "$(sha "$a")" "$a"; done) >"$rel/SHA256SUMS"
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
for a in $archives; do
  d="$(sha "$rel/$a")"
  case "$a" in
    *windows*) f="$js" pat="\"url\": \"$BASE/$V/$a\",\$" next="\"hash\": \"$d\"" ;;
    *) f="$rb" pat="url \"$BASE/$V/$a\"\$" next="sha256 \"$d\"" ;;
  esac
  grep -A1 -- "$pat" "$f" | tail -1 | grep -qF -- "$next" || fail "$(basename "$f") does not pin $a at $BASE/$V/$a with $d"
done
grep -qx '  version "'"$V"'"' "$rb" || fail "jk.rb does not say version $V"
grep -qx '  "version": "'"$V"'"' "$js" || fail "jk.json does not say version $V"
# The jk they install is an entry point: it installs jk into ~/.jk and that one updates itself; the
# manager's upgrade changes only the entry point, and the formula's test runs in a home of its own.
grep -qF "This jk installs jk into ~/.jk (JK_HOME to move it) at its first command" "$rb" || fail "jk.rb's caveats do not say the entry point installs jk into ~/.jk"
grep -qF "brew upgrade changes only this entry point" "$rb" || fail "jk.rb's caveats do not say what brew upgrade changes"
grep -qF 'ENV["JK_HOME"] = "#{testpath}/.jk"' "$rb" || fail "jk.rb's test does not run in a home of its own"
grep -qF 'This jk installs jk into ~\\.jk (JK_HOME to move it) at its first command' "$js" || fail "jk.json's notes do not say the entry point installs jk into ~\\.jk"
grep -qF "scoop update changes only this entry point" "$js" || fail "jk.json's notes do not say what scoop update changes"
if grep -qF "not jk self update" "$rb" "$js"; then fail "the formula or the manifest still tells a person not to run jk self update"; fi
echo "ok: flat download: Formula/jk.rb (4 archives) and jk.json (2), the release's bytes, every digest the signed SHA256SUMS's, the entry point's text"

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
