#!/usr/bin/env bash
# The release flow of 0.70.0 end to end against a local site, with a throwaway key, before the
# real tag (docs/design/release.md, the runbook). In a scratch clone of this commit, under SCRATCH:
# keygen printing nothing; the public key committed into both installers (in the clone only); a
# fake earlier 0.69.9 installed; build.sh (six platforms, twice, compared); the Windows
# executables out and back with a stand-in signature laid out as signtool's (swap-signed);
# sign.sh, refusing a key the installers do not build in; publish.sh with a stub gh (a draft);
# upload-site.sh from the "release download" into a directory a local file server plays the
# site from; hosting.sh staging; install.sh and install.ps1 from clean homes; jk self update from
# 0.69.9, rollback, update; and the refusals: a replayed LATEST, a SHA256SUMS changed under its
# signature, a tampered archive, a LATEST signed by another key. Every home is private; gh is a
# stub, so nothing reaches GitHub; nothing is uploaded anywhere.
#
#   scripts/release/dry-run.sh SCRATCH [JAVA_REPO]
#
# The Java pack must be assembled (packs/java/assemble.sh); JAVA_REPO, a checkout of
# JumpKickOSS/jk-java, adds the hosting.sh step. Needs python3, curl, openssl; pwsh for
# install.ps1 (DOTNET_ROOT for a dotnet-tool pwsh).
set -euo pipefail
S="${1:?usage: dry-run.sh SCRATCH [JAVA_REPO]}"
JAVA_REPO="${2:-}"
WT="$(cd "$(dirname "$0")/../.." && pwd)"
case "$S" in /tmp/* | "$HOME" | "$HOME"/.*) echo "dry-run.sh: $S: use a scratch directory under /var/tmp" >&2; exit 2 ;; esac
rm -rf "$S"
mkdir -p "$S"/{keys,www/releases,stubbin,homes,tmp,user}
GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)" GOPATH="$(go env GOPATH)"
export GOCACHE GOMODCACHE GOPATH
export DOTNET_ROOT="${DOTNET_ROOT:-$HOME/.dotnet}"
export TMPDIR=$S/tmp GOTMPDIR=$S/tmp JK_FORGE_CLI=0
export HOME=$S/user XDG_CONFIG_HOME=$S/user/.config
step() { printf '\n==== %s  (load %s)\n' "$*" "$(cut -d' ' -f1-3 /proc/loadavg)"; }
ok() { printf 'OK: %s\n' "$*"; }
refused() { # WHAT PATTERN -- command…: must fail and print PATTERN
  local what=$1 pat=$2; shift 3
  local out
  if out=$("$@" 2>&1); then echo "FAIL: $what was accepted"; echo "$out"; exit 1; fi
  if ! grep -q -- "$pat" <<<"$out"; then echo "FAIL: $what: refused, but not with '$pat':"; echo "$out"; exit 1; fi
  ok "$what refused: $(grep -m1 -- "$pat" <<<"$out" | cut -c1-200)"
}

# A stub gh: records what publish.sh asks for, copies the assets to $S/ghrelease (what gh release
# download would give back), and never reaches GitHub.
cat >"$S/stubbin/gh" <<EOF
#!/bin/sh
echo "gh \$*" >>"$S/gh.log"
[ "\$1 \$2" = "release create" ] || exit 0
mkdir -p "$S/ghrelease"
for a in "\$@"; do [ -f "\$a" ] && cp "\$a" "$S/ghrelease/"; done
exit 0
EOF
chmod +x "$S/stubbin/gh"
export PATH="$S/stubbin:$PATH"
[ "$(command -v gh)" = "$S/stubbin/gh" ] || { echo "the stub gh is not first on PATH"; exit 1; }

step "a scratch clone of release070 with the pack's built files"
git clone -q --no-hardlinks "$WT" "$S/src"
(cd "$WT/packs/java" && git ls-files --others --ignored --exclude-standard -z | tar --null -T - -cf -) | (cd "$S/src/packs/java" && tar -xf -)
cd "$S/src"
[ "$(git rev-parse --show-toplevel)" = "$S/src" ] || { echo "the clone is not its own repository"; exit 1; }

step "keygen by redirection: nothing printed"
out=$(go run ./internal/release/cmd/jk-dist keygen -out "$S/keys/release.key" -pub "$S/keys/release.pub" 2>&1)
[ -z "$out" ] || { echo "FAIL: keygen printed ${#out} bytes"; exit 1; }
[ "$(stat -c %a "$S/keys/release.key")" = 600 ] || { echo "FAIL: key file mode"; exit 1; }
pub=$(cat "$S/keys/release.pub")
ok "keygen printed nothing; private file 0600; public key read from its file"

step "the public key committed into both installers (in the clone only)"
# The clone trusts the throwaway key alone, in place of the real release key.
sed -i "s|^BUILTIN_KEYS=\"[^\"]*\"|BUILTIN_KEYS=\"$pub\"|" install.sh
sed -i "s|^\$BuiltinKeys = '[^']*'.*|\$BuiltinKeys = '$pub'|" install.ps1
grep -q "^BUILTIN_KEYS=\"$pub\"" install.sh && grep -q "^\$BuiltinKeys = '$pub'" install.ps1
# The fake earlier release needs its own notes.
printf '\n## 0.69.9\n\nA fake earlier build for the dry run.\n' >>CHANGELOG.md
git -c user.name=dry -c user.email=dry@invalid commit -q -am "dry run: throwaway release key"
ok "committed $(git rev-parse --short HEAD)"

URLPORT=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
python3 -I -m http.server "$URLPORT" --bind 127.0.0.1 --directory "$S/www" >"$S/http.log" 2>&1 &
echo $! >"$S/http.pid"
BASE=http://127.0.0.1:$URLPORT/releases
sleep 1
export JK_RELEASES_URL=$BASE

step "0.69.9: a fake earlier release (linux/amd64, no pack), signed, uploaded"
# 0.69.9 is built from the commit before the version bump would have mattered: no pack in it.
go run ./internal/release/cmd/jk-dist build -version 0.69.9 -out "$S/site069" -platform linux/amd64 -keys "$pub" >/dev/null
JK_RELEASE_SIGNING_KEY_FILE="$S/keys/release.key" scripts/release/sign.sh 0.69.9 "$S/site069" --latest
# upload-site.sh insists on all six platforms; the fake has one, so it is copied in by hand.
cp -r "$S/site069/"* "$S/www/releases/"
cp -r "$S/site069/latest" "$S/latest-0.69.9"

step "install.sh from the local site: 0.69.9 into home A"
A=$S/homes/a
HOME=$S/homes/a-user JK_HOME=$A sh install.sh </dev/null
[ "$(JK_HOME=$A "$A/bin/jk" --version)" = "jk 0.69.9" ] && ok "home A runs jk 0.69.9"

step "0.70.0: scripts/release/build.sh, six platforms, twice, compared"
t0=$(date +%s)
scripts/release/build.sh 0.70.0 "$S/site"
echo "build.sh took $(( $(date +%s) - t0 )) s"
find "$S/site/0.70.0" -type f -printf "%s %f\n" | sort -k2

step "Authenticode, as CI does it: windows-exes, a stand-in signature, swap-signed"
go run ./internal/release/cmd/jk-dist windows-exes -site "$S/site" -version 0.70.0 -out "$S/exes"
python3 -I - "$S/exes" <<'PY'
# Appends a WIN_CERTIFICATE-shaped blob the way signtool lays one out (zero padding to 8, the
# table at the end, its entry and the checksum set). Not a real signature: Windows would reject
# it; this proves the swap on the real Go-built PE files.
import os, struct, sys
for root, _, files in os.walk(sys.argv[1]):
    for n in files:
        p = os.path.join(root, n); b = bytearray(open(p, 'rb').read())
        off = struct.unpack_from('<I', b, 0x3c)[0]; opt = off + 24
        magic = struct.unpack_from('<H', b, opt)[0]; dirs = opt + (112 if magic == 0x20b else 96)
        cert = dirs + 32
        assert b[cert:cert+8] == bytes(8), p
        while len(b) % 8: b.append(0)
        at = len(b); blob = b'\x10\x00\x00\x00\x00\x02\x02\x00' + b'FAKE-PKCS7-BLOB!'
        b += blob
        struct.pack_into('<II', b, cert, at, len(blob)); struct.pack_into('<I', b, opt + 64, 0x1234)
        open(p, 'wb').write(b)
        print('stand-in signature on', os.path.relpath(p, sys.argv[1]))
PY
go run ./internal/release/cmd/jk-dist swap-signed -site "$S/site" -version 0.70.0 -from "$S/exes"
go run ./internal/release/cmd/jk-dist manifests -site "$S/site" -version 0.70.0 -out "$S/site/0.70.0"

step "sign.sh: refuses a key the installers do not build in, then signs with the release key"
go run ./internal/release/cmd/jk-dist keygen -out "$S/keys/other.key" -pub "$S/keys/other.pub"
cp -r "$S/site" "$S/site-otherkey"
refused "signing with another key" "not a key the installers build in" -- env JK_RELEASE_SIGNING_KEY_FILE="$S/keys/other.key" scripts/release/sign.sh 0.70.0 "$S/site-otherkey" --latest
rm -rf "$S/site-otherkey"
sleep 1 # LATEST's issued second must be later than 0.69.9's
JK_RELEASE_SIGNING_KEY_FILE="$S/keys/release.key" scripts/release/sign.sh 0.70.0 "$S/site" --latest
JK_RELEASE_KEYS=$pub go run ./internal/release/cmd/jk-dist verify -site "$S/site"

step "publish.sh with no upload command: a draft GitHub release (stub gh)"
publish_out=$(GITHUB_OUTPUT=$S/gh-output JK_AUTHENTICODE=unsigned scripts/release/publish.sh 0.70.0 "$S/site")
echo "$publish_out"
grep -q -- "--draft" "$S/gh.log" && grep -q "site=pending" "$S/gh-output" && ok "draft, site=pending"
ls "$S/ghrelease"

step "upload-site.sh from the release's files, as the orchestrator will"
JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh 0.70.0 "$S/ghrelease"
# Again: the same bytes are accepted and nothing changes.
JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh 0.70.0 "$S/ghrelease" | tail -2
JK_UPLOAD_DRY_RUN=1 JK_SITE_DEST="" JK_RELEASES_URL="$BASE" scripts/release/upload-site.sh 0.70.0 "$S/ghrelease" | grep dry-run | sed -n 1,3p
JK_VERIFY_COSIGN=0 JK_VERIFY_ATTESTATION=0 JK_RELEASE_KEYS=$pub scripts/release/verify.sh

if [ -n "$JAVA_REPO" ]; then
  step "hosting.sh: the site staged with these installers"
  scripts/release/hosting.sh "$S/hosting" "$JAVA_REPO" | tail -2
  cmp "$S/hosting/hosting/public/install.sh" install.sh && cmp "$S/hosting/hosting/public/install.ps1" install.ps1 && ok "staged installers are the clone's"
fi
cp install.sh install.ps1 "$S/www/"

step "clean machine: curl …/install.sh | sh, 0.70.0 into home B"
B=$S/homes/b
curl -fsSL "http://127.0.0.1:$URLPORT/install.sh" | HOME=$S/homes/b-user JK_HOME=$B sh
[ "$(JK_HOME=$B "$B/bin/jk" --version)" = "jk 0.70.0" ] && ok "home B runs jk 0.70.0"
for f in bin/jkd bin/jk-gocacheprog packs/java/pack.json packs/java/describe.json packs/java/lib/jk-pack-host.jar packs/java/bin/jk-manifest-rewrite; do
  [ -e "$B/$f" ] || { echo "FAIL: home B has no $f"; exit 1; }
done
grep -q '"version":"0.70.0"' "$B/packs/java/describe.json" && ok "the installed Java pack describes itself as 0.70.0"
JK_HOME=$B "$B/bin/jkd" --version
du -sh "$B" | cut -f1 | sed 's/^/home B on disk: /'

step "clean machine: install.ps1 under pwsh (linux tar.gz into C, windows/amd64 zip into D)"
C=$S/homes/c; D=$S/homes/d
HOME=$S/homes/c-user JK_HOME=$C pwsh -NoProfile -NonInteractive -File "$S/www/install.ps1"
[ "$(JK_HOME=$C "$C/bin/jk" --version)" = "jk 0.70.0" ] && ok "home C runs jk 0.70.0"
HOME=$S/homes/d-user JK_HOME=$D JK_INSTALL_PLATFORM=windows/amd64 pwsh -NoProfile -NonInteractive -File "$S/www/install.ps1"
for f in jk.exe jkd.exe jk-gocacheprog.exe; do
  [ -e "$D/bin/$f" ] || { echo "FAIL: home D has no $f"; exit 1; }
  tail -c 16 "$D/bin/$f" | grep -q FAKE-PKCS7-BLOB && ok "home D's $f is the swapped (signed) one"
done

step "jk self update: home A from 0.69.9 to 0.70.0, rollback, update again"
run() { HOME=$S/homes/a-user JK_HOME=$A "$A/bin/jk" "$@"; }
run self update --check
run self update
[ "$(run --version)" = "jk 0.70.0" ] && ok "home A updated to 0.70.0"
run self status
run self rollback
[ "$(run --version)" = "jk 0.69.9" ] && ok "home A rolled back to 0.69.9"
run self update
[ "$(run --version)" = "jk 0.70.0" ] && ok "home A on 0.70.0 again"

step "refusals: replayed LATEST, tampered SHA256SUMS, tampered archive, another key"
R=$S/www/releases
cp -r "$R/latest" "$S/latest-0.70.0"
cp "$S/latest-0.69.9/"* "$R/latest/"
refused "self update to a replayed (older, validly signed) LATEST" "stale or replayed" -- run self update
refused "install.sh over home B with the replayed LATEST" "stale or replayed" -- env HOME="$S/homes/b-user" JK_HOME="$B" sh install.sh
refused "install.ps1 over home C with the replayed LATEST" "stale or replayed" -- env HOME="$S/homes/c-user" JK_HOME="$C" pwsh -NoProfile -NonInteractive -File install.ps1
cp "$S/latest-0.70.0/"* "$R/latest/"

name=jk-0.70.0-linux-amd64.tar.gz
cp "$R/0.70.0/SHA256SUMS" "$S/sums.good"
sed -i "s/^[0-9a-f]\{4\}/0000/" "$R/0.70.0/SHA256SUMS"
refused "a SHA256SUMS changed under its signature (self update)" "matches no trusted release key" -- run self update 0.70.0
refused "a SHA256SUMS changed under its signature (install.sh)" "matches no trusted release key" -- env HOME="$S/homes/e-user" JK_HOME="$S/homes/e" sh install.sh
cp "$S/sums.good" "$R/0.70.0/SHA256SUMS"

cp "$R/0.70.0/$name" "$S/archive.good"
printf x >>"$R/0.70.0/$name"
rm -rf "$A/versions/0.70.0"
refused "a tampered archive (self update)" "SHA256SUMS says" -- run self update 0.70.0
refused "a tampered archive (install.sh)" "does not match SHA256SUMS" -- env HOME="$S/homes/f-user" JK_HOME="$S/homes/f" sh install.sh
refused "a tampered archive (jk-dist verify)" "SHA256SUMS says" -- env JK_RELEASE_KEYS="$pub" go run ./internal/release/cmd/jk-dist verify -site "$BASE"
cp "$S/archive.good" "$R/0.70.0/$name"

go run ./internal/release/cmd/jk-dist sign -site "$S/site" -version 0.70.0 -latest -key-file "$S/keys/other.key" >/dev/null 2>&1 || true
cp "$S/site/latest/"* "$R/latest/"
refused "a LATEST signed by another key (self update)" "matches no trusted release key" -- run self update
refused "a LATEST signed by another key (install.sh)" "matches no trusted release key" -- env HOME="$S/homes/g-user" JK_HOME="$S/homes/g" sh install.sh
cp "$S/latest-0.70.0/"* "$R/latest/"
run self update
[ "$(run --version)" = "jk 0.70.0" ] && ok "home A back on 0.70.0 from the restored site"

step "done"
kill "$(cat "$S/http.pid")"
echo "DRYRUN PASSED"
