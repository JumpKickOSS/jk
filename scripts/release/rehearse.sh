#!/usr/bin/env bash
# The release flow end to end against a local site, with a throwaway key, before the real tag
# (docs/design/release.md, the runbook). In a scratch clone of this commit, under SCRATCH:
#
#   keygen printing nothing; the throwaway public key committed into both installers (in the
#   clone only); the candidate's version: the tree's, or, when the tree is not newer than the
#   previous release (main right after a release), the next patch, set where TestOneVersion holds
#   it and the Java pack assembled again in the clone; the previous release, real (below),
#   installed into home A; the plugin SDK staged for the Maven
#   repository (jk-dist sdk); build.sh (six platforms, twice, compared; the Java pack's jars in
#   their own archive); the Windows executables out and back with a stand-in signature
#   (swap-signed); the tap and bucket files regenerated; sign.sh, refusing a key the installers do
#   not build in; verify (every archive, every stub's pin of the pack archive); publish.sh with a
#   stub gh (a draft); upload-site.sh and upload-repo.sh into a directory a local file server plays
#   jumpkick.build from; the tap and bucket files checked against the signed SHA256SUMS; install.sh
#   and install.ps1 from clean homes; a Go project built (no pack fetched), a Java project built
#   (the pack fetched on first use), a third-party plugin compiled against the published SDK and
#   run; the release index signed by sign.sh and served beside LATEST (a first one when the site
#   serves none), signed again from the served one, the older refused by upload-site.sh, a
#   half-finished index upload repaired only from the kept copy, two index uploads at once (one
#   refused by the precondition), and a withdrawal onto an unserved successor refused; `jk self update` of home A from the previous release to the candidate (fetched, verified,
#   swapped in), a Java project then made, locked, built, tested and guarded by the candidate,
#   rollback refused (the previous release's installer recorded nothing it unpacked); a home that never used Java updated without
#   fetching a pack; a package manager's jk (the archive in libexec, linked from a prefix)
#   installing the candidate into a fresh home at its first command, then following that home's
#   updates (when the previous release carries FORM; else its update to it refused); and the refusals: a replayed LATEST, a SHA256SUMS changed under its signature, a
#   tampered archive, a LATEST signed by another key, a tampered pack archive, a first use with the
#   site unreachable.
#
# The previous release is the newest tag v<x.y.z> (JK_REHEARSE_PREVIOUS names another), as users
# have it:
#   site    (default) its published files from JK_REHEARSE_PREVIOUS_SITE (default
#           https://jumpkick.build/releases), mirrored into the local site and verified there by
#           that tag's own verify.sh (LATEST's and SHA256SUMS's signatures against the key that tag's install.sh
#           builds in, every file against SHA256SUMS, every stub's pin of its pack archive; the
#           Sigstore bundles too when cosign is on PATH), installed by that tag's install.sh. Home A
#           trusts the throwaway key through JK_RELEASE_KEYS, as it would trust the real key built
#           into it.
#   source  JK_REHEARSE_PREVIOUS_FROM=source: built from the tag in a scratch clone (its Java pack
#           assembled there, its build.sh, signed with the throwaway key, verified by its jk-dist):
#           offline, or for a tag that was never published.
#
# Every home is private (HOME too); gh is a stub, so nothing reaches GitHub; nothing is uploaded
# anywhere; the Java builds fetch their few packages from Maven Central into their private stores.
#
#   scripts/release/rehearse.sh SCRATCH [JAVA_REPO]
#
#   JK_REHEARSE_PREVIOUS        the previous release's tag (default: the newest v<x.y.z>)
#   JK_REHEARSE_PREVIOUS_FROM   site (default) or source
#   JK_REHEARSE_PREVIOUS_SITE   where site takes it from
#   JK_REHEARSE_VERSION         the candidate's version (default: the tree's, else the previous
#                               release's next patch); a version other than the tree's is set in
#                               the clone and the pack assembled there
#   JK_REHEARSE_PATCH           a patch (git apply) to the clone before anything is built: a fix
#                               rehearsed before it is committed
#   JK_PACK_BUILD_HOME          the Java pack's build home (packs/java/assemble.sh): needed when
#                               the pack is assembled in a clone
#
# Unless the clone assembles it, the Java pack must be assembled (packs/java/assemble.sh), which
# also builds the SDK modules; JAVA_REPO, a checkout of JumpKickOSS/jk-java, adds the hosting.sh
# step. JAVA_HOME names a JDK 25 or later for the Java steps (default: the newest the pack's build
# home installed, under $JK_PACK_BUILD_HOME/jdks). Needs python3, curl, ssh-keygen, go, network for
# the previous release's files and Maven Central; pwsh for install.ps1 (DOTNET_ROOT for a
# dotnet-tool pwsh). What cannot be proved here: docs/design/release.md, "What only the real
# release proves".
#
# A previous release signed with raw ed25519 signatures (0.71.0 and earlier) cannot update to a
# candidate that publishes SSH signatures, nor the candidate verify it. Then its jk self update to the candidate is asserted refused,
# home A is deleted and the candidate's installer run again (what the release notes tell a user),
# and the candidate's own update and rollback run against the previous release's SHA256SUMS
# re-signed in SSH form with the throwaway key: jk self update <previous> by name, then the previous
# release's jk self rollback back to the candidate.
set -euo pipefail
# The checks read what a person sees: a coding agent's CLI that runs this script (CLAUDECODE and
# the like, output.SpawnedVars) must not turn on jk's agent mode, whose report replaces the notes.
export JK_AGENT=0
S="${1:?usage: rehearse.sh SCRATCH [JAVA_REPO]}"
JAVA_REPO="${2:-}"
WT="$(cd "$(dirname "$0")/../.." && pwd)"
case "$S" in /var/tmp/?*) ;; *) echo "rehearse.sh: $S: use a scratch directory under /var/tmp" >&2; exit 2 ;; esac
if [ -n "${JK_PACK_BUILD_HOME:-}" ]; then
  case "$JK_PACK_BUILD_HOME" in /var/tmp/?*) ;; *) echo "rehearse.sh: JK_PACK_BUILD_HOME=$JK_PACK_BUILD_HOME: use a directory under /var/tmp" >&2; exit 2 ;; esac
fi
if [ -z "${JAVA_HOME:-}" ]; then
  for j in "${JK_PACK_BUILD_HOME:-/var/tmp/jk-pack-build}"/jdks/temurin-2[5-9]*/bin/java; do [ -x "$j" ] && JAVA_HOME=${j%/bin/java}; done
fi
[ -n "${JAVA_HOME:-}" ] && [ -x "$JAVA_HOME/bin/java" ] || { echo "rehearse.sh: set JAVA_HOME to a JDK 25 or later" >&2; exit 2; }
export JAVA_HOME
PREV_FROM="${JK_REHEARSE_PREVIOUS_FROM:-site}"
case "$PREV_FROM" in site|source) ;; *) echo "rehearse.sh: JK_REHEARSE_PREVIOUS_FROM=$PREV_FROM: want site or source" >&2; exit 2 ;; esac
PREV_SITE="${JK_REHEARSE_PREVIOUS_SITE:-https://jumpkick.build/releases}"
PREV_SITE="${PREV_SITE%/}"
PTAG="${JK_REHEARSE_PREVIOUS:-$(git -C "$WT" tag -l 'v[0-9]*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -1)}"
if [ -z "$PTAG" ] || ! git -C "$WT" rev-parse -q --verify "refs/tags/$PTAG" >/dev/null; then
  echo "rehearse.sh: no previous release tag ($PTAG)" >&2; exit 2
fi
P=${PTAG#v}
raw_sig() { ! grep -q -- '-----BEGIN SSH SIGNATURE-----' "$1"; } # FILE: a raw ed25519 signature, not SSH
newer() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -1)" = "$1" ]; } # newer A B: A > B
rm -rf "$S"
mkdir -p "$S"/{keys,www/releases,www/repo,stubbin,homes,tmp,user,work}
GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)" GOPATH="$(go env GOPATH)"
export GOCACHE GOMODCACHE GOPATH
export DOTNET_ROOT="${DOTNET_ROOT:-$HOME/.dotnet}"
export TMPDIR=$S/tmp GOTMPDIR=$S/tmp JK_FORGE_CLI=0
export JK_RELEASE_SCRATCH=$S/release-scratch # upload-site.sh keeps its copy of the served index here
export HOME=$S/user XDG_CONFIG_HOME=$S/user/.config
unset JK_HOME JK_STORE_DIR JK_PACKS JK_M2_LOCAL JK_RELEASE_KEYS JK_OFFICIAL_REPO_URL JK_VERSION
PATH="$(printf '%s' "$PATH" | tr ':' '\n' | grep -v '\.jk/bin' | paste -sd:)" # never the owner's jk
T0=$(date +%s)
step() { printf '\n==== %s  (load %s, %s s in)\n' "$*" "$(cut -d' ' -f1-3 /proc/loadavg)" "$(( $(date +%s) - T0 ))"; }
ok() { printf 'OK: %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*"; exit 1; }
refused() { # WHAT PATTERN -- command…: must fail and print PATTERN
  local what=$1 pat=$2; shift 3
  local out
  if out=$("$@" 2>&1); then echo "FAIL: $what was accepted"; echo "$out"; exit 1; fi
  if ! grep -q -- "$pat" <<<"$out"; then echo "FAIL: $what: refused, but not with '$pat':"; echo "$out"; exit 1; fi
  ok "$what refused: $(grep -m1 -- "$pat" <<<"$out" | cut -c1-240)"
}
sha() { sha256sum "$1" | cut -d' ' -f1; }
jkx_is_jk() { # HOME WHY: jkx beside jk in HOME/bin is jk (a link, else a copy), and runs as jk tool run
  local h=$1 x=jkx j=jk
  [ -e "$h/bin/jk.exe" ] && { x=jkx.exe; j=jk.exe; }
  [ -e "$h/bin/$x" ] || fail "$2: no $x beside $j in $h/bin"
  { [ "$h/bin/$x" -ef "$h/bin/$j" ] || cmp -s "$h/bin/$x" "$h/bin/$j"; } || fail "$2: $h/bin/$x is not $h/bin/$j"
  if [ "$x" = jkx ]; then
    [ "$(HOME="$h-user" JK_HOME="$h" "$h/bin/jkx" --help 2>&1)" = "$(HOME="$h-user" JK_HOME="$h" "$h/bin/jk" tool run --help 2>&1)" ] ||
      fail "$2: jkx --help is not jk tool run --help"
  fi
  ok "$2: $x is $j"
}
assemble() { # DIR: the Java pack assembled in the checkout DIR with the pack's build home
  [ -n "${JK_PACK_BUILD_HOME:-}" ] || fail "assembling the Java pack in $1 needs JK_PACK_BUILD_HOME (a directory under /var/tmp)"
  local t0; t0=$(date +%s)
  (cd "$1" && JK_PACK_BUILD_HOME=$JK_PACK_BUILD_HOME packs/java/assemble.sh) >"$S/work/assemble-$(basename "$1").log" 2>&1 ||
    { tail -40 "$S/work/assemble-$(basename "$1").log"; fail "the Java pack did not assemble in $1"; }
  echo "the Java pack assembled in $1: $(( $(date +%s) - t0 )) s"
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
[ "$(command -v gh)" = "$S/stubbin/gh" ] || fail "the stub gh is not first on PATH"

step "a scratch clone of $(git -C "$WT" rev-parse --short HEAD)"
git clone -q --no-hardlinks "$WT" "$S/src"
cd "$S/src"
[ "$(git rev-parse --show-toplevel)" = "$S/src" ] || fail "the clone is not its own repository"
if [ -n "${JK_REHEARSE_PATCH:-}" ]; then
  git apply "$JK_REHEARSE_PATCH" || fail "JK_REHEARSE_PATCH does not apply"
  git -c user.name=rehearsal -c user.email=rehearsal@invalid commit -q -am "rehearsal: $(basename "$JK_REHEARSE_PATCH")"
  ok "applied $JK_REHEARSE_PATCH"
fi
TV=$(sed -n 's/^version = "\(.*\)"$/\1/p' packs/java/jvm/jk.toml)
if [ -n "${JK_REHEARSE_VERSION:-}" ]; then V=$JK_REHEARSE_VERSION
elif newer "$TV" "$P"; then V=$TV
else V=${P%.*}.$(( ${P##*.} + 1 ))
fi
newer "$V" "$P" || fail "the candidate $V is not newer than the previous release $P"
REASSEMBLE=0
if [ "$V" != "$TV" ]; then
  # What a release's version commit moves (cdce4054 for 0.70.1; TestOneVersion holds them
  # together), and nothing else: what the next release must add beyond it, the rehearsal finds.
  step "the candidate is $V: the tree says $TV, not newer than $P; $V set in the clone where TestOneVersion holds it"
  sed -i "s/^version = \"$TV\"\$/version = \"$V\"/" packs/java/jvm/jk.toml
  sed -i "s/^version\( *\)= \"$TV\"\$/version\1= \"$V\"/" packs/java/jvm/jk-lock.toml
  sed -i "s/static final String VERSION = \"$TV\";/static final String VERSION = \"$V\";/" packs/java/jvm/server/pack-host/src/main/java/cc/jumpkick/pack/PackHostMain.java
  sed -i "s/^const sdkVersion = \"$TV\"\$/const sdkVersion = \"$V\"/" e2e/thirdparty_test.go
  sed -i "s/:$TV\"/:$V\"/; s/:$TV in/:$V in/" e2e/testdata/javaplugin/hello-plugin/jk.toml
  sed -i "s/^sdk\( *\)= \"$TV\"\$/sdk\1= \"$V\"/" e2e/testdata/javaplugin/hello-plugin/src/main/resources/jk-plugin.toml
  python3 -I - "$V" <<'PY'
import sys
s = open("CHANGELOG.md").read(); i = s.index("\n## ") + 1
open("CHANGELOG.md", "w").write(s[:i] + f"## {sys.argv[1]}\n\nA rehearsal of the next release.\n\n" + s[i:])
PY
  (cd packs/java && go test -count=1 -run 'TestOneVersion$' .) || fail "TestOneVersion after setting $V"
  git -c user.name=rehearsal -c user.email=rehearsal@invalid commit -q -am "rehearsal: version $V"
  ok "$V set in $(git show --stat --format= HEAD | tail -1)"
  REASSEMBLE=1
fi

step "keygen by redirection: nothing printed"
out=$(go run ./internal/release/cmd/jk-dist keygen -out "$S/keys/release.key" -pub "$S/keys/release.pub" 2>&1)
[ -z "$out" ] || fail "keygen printed ${#out} bytes"
[ "$(stat -c %a "$S/keys/release.key")" = 600 ] || fail "key file mode"
pub=$(cat "$S/keys/release.pub")
ok "keygen printed nothing; private file 0600; public key read from its file"

step "the throwaway public key committed into both installers (in the clone only)"
patch_keys() {
  sed -i "s|^BUILTIN_KEYS=\"[^\"]*\"|BUILTIN_KEYS=\"$pub\"|" install.sh
  sed -i "s|^\$BuiltinKeys = '[^']*'.*|\$BuiltinKeys = '$pub'|" install.ps1
  grep -q "^BUILTIN_KEYS=\"$pub\"" install.sh && grep -q "^\$BuiltinKeys = '$pub'" install.ps1
  git -c user.name=rehearsal -c user.email=rehearsal@invalid commit -q -am "rehearsal: throwaway release key"
}
patch_keys
ok "committed $(git rev-parse --short HEAD) in the clone"

if [ "$REASSEMBLE" = 1 ]; then
  step "the Java pack assembled in the clone as $V"
  assemble "$S/src"
  # The build rewrites the lock's manifests-sha256 for the new version, as the version commit does.
  if [ "$(git status --porcelain)" = " M packs/java/jvm/jk-lock.toml" ]; then
    git -c user.name=rehearsal -c user.email=rehearsal@invalid commit -q -am "rehearsal: the lock for $V"
    ok "the lock the build rewrote for $V committed in the clone"
  fi
else
  step "the pack's built files and the SDK's build, from $WT"
  (cd "$WT/packs/java" && tar -cf - lib plugins describe.json THIRD_PARTY_NOTICES.md \
    jvm/shared/host/target/*.jar jvm/shared/host/target/*.pom jvm/shared/plugin-sdk/target/*.jar jvm/shared/plugin-sdk/target/*.pom) |
    (cd "$S/src/packs/java" && tar -xf -)
fi
grep -q "\"version\":\"$V\"" packs/java/describe.json || fail "the assembled pack does not describe itself as $V: assemble it again"
[ -z "$(git status --porcelain)" ] || { git status --short | head; fail "the clone is not clean after the pack's files"; }
ok "candidate $V; the pack's lib holds $(find packs/java/lib -name "*.jar" | wc -l) jars"

URLPORT=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
python3 -I -m http.server "$URLPORT" --bind 127.0.0.1 --directory "$S/www" >"$S/http.log" 2>&1 &
echo $! >"$S/http.pid"
cleanup() { # on any exit, a failure's too: no engine left running in a scratch home
  local h
  for h in "$S"/homes/*; do
    [ -x "$h/bin/jk" ] && JK_HOME=$h HOME=$h-user "$h/bin/jk" daemon stop >/dev/null 2>&1
  done
  kill "$(cat "$S/http.pid")" 2>/dev/null || true
}
trap cleanup EXIT
BASE=http://127.0.0.1:$URLPORT/releases
REPO=http://127.0.0.1:$URLPORT/repo
sleep 1
export JK_RELEASES_URL=$BASE
R=$S/www/releases

# The previous release into the local site, as users got it, and the installer that installed it.
git -C "$WT" show "$PTAG:install.sh" >"$S/work/install-$P.sh"
if [ "$PREV_FROM" = site ]; then
  step "$P: the published release from $PREV_SITE, mirrored and verified"
  mkdir -p "$R/$P" "$S/work/prev-latest"
  for f in SHA256SUMS SHA256SUMS.sig; do curl -fsSL --proto =https -o "$R/$P/$f" "$PREV_SITE/$P/$f"; done
  while read -r _ n; do
    case "$n" in */*|.*|"") fail "$P/SHA256SUMS names $n" ;; esac
    curl -fsSL --proto =https -o "$R/$P/$n" "$PREV_SITE/$P/$n"
  done <"$R/$P/SHA256SUMS"
  for f in LATEST LATEST.sig; do curl -fsSL --proto =https -o "$S/work/prev-latest/$f" "$PREV_SITE/latest/$f"; done
  if [ "$(sed -n 's/^version //p' "$S/work/prev-latest/LATEST")" = "$P" ]; then
    mkdir -p "$R/latest" && cp "$S/work/prev-latest/"* "$R/latest/"
  fi
  PREV_KEYS=$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' "$S/work/install-$P.sh" | tr ' ' ',')
  cosign=0
  if command -v cosign >/dev/null 2>&1; then
    cosign=1
    for f in SHA256SUMS $(awk '{ print $2 }' "$R/$P/SHA256SUMS"); do
      curl -fsSL --proto =https -o "$R/$P/$f.sigstore.json" "$PREV_SITE/$P/$f.sigstore.json"
    done
  fi
  PREV_RAW=0; raw_sig "$R/$P/SHA256SUMS.sig" && PREV_RAW=1
  # A release is verified by the tag that made it (its verify.sh and jk-dist): this tree's demands
  # what this tree builds (ENTRY in every archive, SSH signatures), which an earlier tag's lacks.
  git clone -q --shared "$WT" "$S/prevtool" || fail "no clone of $WT"
  git -C "$S/prevtool" checkout -q "$PTAG" || fail "no checkout of $PTAG"
  verifier=$S/prevtool/scripts/release/verify.sh
  JK_RELEASES_URL=$BASE JK_RELEASE_KEYS=$PREV_KEYS JK_RELEASE_REPO=JumpKickOSS/jk JK_VERIFY_COSIGN=$cosign JK_VERIFY_ATTESTATION=0 \
    "$verifier" "$P"
  ok "$P: $(wc -l <"$R/$P/SHA256SUMS") files, verified against the key $PTAG's install.sh builds in by $PTAG's own verify.sh$([ $cosign = 1 ] && echo ', Sigstore bundles included' || echo ' (no cosign here: the Sigstore bundles not checked)')"
  PREV_ENV=(JK_RELEASE_KEYS="$pub") # the throwaway key, as the real key is built into the published binary
else
  step "$P: built from $PTAG in a scratch clone, signed with the throwaway key"
  git clone -q --no-hardlinks "$WT" "$S/prevsrc"
  (
    cd "$S/prevsrc"
    git checkout -q "$PTAG"
    patch_keys
    assemble "$S/prevsrc"
    JK_RELEASE_SNAPSHOT_PACK=1 scripts/release/build.sh "$P" "$S/prevsite" >"$S/work/build-$P.log" 2>&1 || { tail -30 "$S/work/build-$P.log"; exit 1; }
    go run ./internal/release/cmd/jk-dist sign -site "$S/prevsite" -version "$P" -latest -key-file "$S/keys/release.key"
    cp install.sh "$S/work/install-$P.sh"
  ) || fail "$P did not build from $PTAG"
  cp -r "$S/prevsite/$P" "$S/prevsite/latest" "$R/"
  PREV_RAW=0; raw_sig "$R/$P/SHA256SUMS.sig" && PREV_RAW=1
  # Built and signed by $PTAG's own jk-dist: verified by it too (this tree's demands what this tree
  # builds, ENTRY in every archive and SSH signatures).
  (cd "$S/prevsrc" && JK_RELEASE_KEYS=$pub go run ./internal/release/cmd/jk-dist verify -site "$BASE" -version "$P")
  PREV_ENV=()
fi
# A LATEST naming $P signed by the throwaway key, issued before the candidate's: the replay the
# refusals below serve.
mkdir -p "$S/work/replay/$P"
cp "$R/$P/SHA256SUMS" "$S/work/replay/$P/"
go run ./internal/release/cmd/jk-dist sign -site "$S/work/replay" -version "$P" -latest -key-file "$S/keys/release.key" >/dev/null
cp -r "$S/work/replay/latest" "$S/latest-replay"

step "$PTAG's install.sh from the local site: $P into home A, and into home A0 (which never builds Java)"
A=$S/homes/a
A0=$S/homes/a0
pick=()
[ -f "$R/latest/LATEST" ] || pick=(JK_VERSION="$P") # LATEST names a later release than $P: by name
for h in "$A" "$A0"; do
  env HOME="$h-user" JK_HOME="$h" "${pick[@]}" sh "$S/work/install-$P.sh" </dev/null
  [ "$(JK_HOME=$h "$h/bin/jk" --version)" = "jk $P" ] || fail "$h does not run jk $P"
done
ok "homes A and A0 run jk $P"
cmp -s "$A/bin/jk" <(tar -xzOf "$R/$P/jk-$P-linux-amd64.tar.gz" bin/jk) || fail "home A's jk is not the $P archive's"
prev_jkx=0; [ -e "$A/bin/jkx" ] && prev_jkx=1 # whether $P's installer, and so its update, links jkx
run() { env HOME="$S/homes/a-user" JK_HOME="$A" JAVA_HOME="$JAVA_HOME" "${PREV_ENV[@]}" "$A/bin/jk" "$@"; }

step "the plugin SDK staged for the Maven repository (jk-dist sdk; a snapshot build allowed: no tag here)"
go run ./internal/release/cmd/jk-dist sdk -version "$V" -out "$S/repo" -manifest "$S/work/jk-repo-$V.sha256" -existing "$REPO" -allow-snapshot
find "$S/repo" -name "*.jar" -o -name "*.pom" | sed "s|$S/repo/||" | sort

step "$V: scripts/release/build.sh, six platforms, twice, compared"
t0=$(date +%s)
JK_RELEASE_SNAPSHOT_PACK=1 JK_RELEASE_EXTRA="$S/work/jk-repo-$V.sha256" scripts/release/build.sh "$V" "$S/site"
echo "build.sh took $(( $(date +%s) - t0 )) s"
find "$S/site/$V" -type f -printf "%s %f\n" | sort -k2
PACK=jk-pack-java-$V.tar.gz
[ -f "$S/site/$V/$PACK" ] || fail "no $PACK"
tar -tzf "$S/site/$V/jk-$V-linux-amd64.tar.gz" | grep -q '^packs/java/lib/' && fail "the platform archive carries the pack's jars"
tar -tzf "$S/site/$V/jk-$V-linux-amd64.tar.gz" | grep -qx 'packs/java/payload.json' || fail "the platform archive has no payload.json"
ok "the platform archives carry the stub; $PACK carries $(tar -tzf "$S/site/$V/$PACK" | wc -l) files"

step "Authenticode, as CI does it: windows-exes, a stand-in signature, swap-signed"
go run ./internal/release/cmd/jk-dist windows-exes -site "$S/site" -version "$V" -out "$S/exes"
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
go run ./internal/release/cmd/jk-dist swap-signed -site "$S/site" -version "$V" -from "$S/exes"
go run ./internal/release/cmd/jk-dist manifests -site "$S/site" -version "$V" -base "$BASE" -out "$S/site/$V"

step "sign.sh: refuses a key the installers do not build in, then signs with the release key"
go run ./internal/release/cmd/jk-dist keygen -out "$S/keys/other.key" -pub "$S/keys/other.pub"
cp -r "$S/site" "$S/site-otherkey"
refused "signing with another key" "not a key the installers build in" -- env JK_RELEASE_SIGNING_KEY_FILE="$S/keys/other.key" scripts/release/sign.sh "$V" "$S/site-otherkey" --latest
rm -rf "$S/site-otherkey"
sleep 1 # LATEST's issued second must be later than the replay's
newindex=() # the release index: the served one changed, or a first one when the site serves none
curl -fsS -o /dev/null "$BASE/latest/INDEX" 2>/dev/null || newindex=(JK_RELEASE_NEW_INDEX=1)
env "${newindex[@]}" JK_RELEASE_SIGNING_KEY_FILE="$S/keys/release.key" scripts/release/sign.sh "$V" "$S/site" --latest
grep -qx "form [0-9]* $V live" "$S/site/latest/INDEX" || fail "the release index does not name $V: $(cat "$S/site/latest/INDEX")"
JK_RELEASE_KEYS=$pub go run ./internal/release/cmd/jk-dist verify -site "$S/site"
ok "every file SHA256SUMS lists matches, and every stub's payload.json pins $PACK as SHA256SUMS lists it"

step "publish.sh with no upload command: a draft GitHub release (stub gh)"
GITHUB_OUTPUT=$S/gh-output JK_AUTHENTICODE=unsigned scripts/release/publish.sh "$V" "$S/site"
grep -q -- "--draft" "$S/gh.log" && grep -q "site=pending" "$S/gh-output" && ok "draft, site=pending"
[ -f "$S/ghrelease/$PACK" ] && ok "the GitHub release carries $PACK"

step "upload-site.sh and upload-repo.sh, from the release's files, into the local site"
JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh "$V" "$S/ghrelease"
JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh "$V" "$S/ghrelease" | tail -1
JK_RELEASE_KEYS=$pub JK_SITE_DEST="$S/www/repo" JK_REPO_URL="$REPO" scripts/release/upload-repo.sh "$V" "$S/repo"
JK_VERIFY_COSIGN=0 JK_VERIFY_ATTESTATION=0 JK_RELEASE_KEYS=$pub scripts/release/verify.sh
JK_RELEASE_KEYS=$pub go run ./internal/release/cmd/jk-dist verify -site "$BASE" -pointers

step "the release index, a second time: built from the served one, never over a newer one"
# The site serves the index the first signing started: a second signing builds on it (no
# JK_RELEASE_NEW_INDEX), and starting another is refused.
cp -r "$S/site" "$S/site2" # signed again in a copy: the release's own files stay as published
refused "a second first index" "serves a release index already" -- env JK_RELEASE_NEW_INDEX=1 JK_RELEASE_SIGNING_KEY_FILE="$S/keys/release.key" JK_RELEASES_URL="$BASE" scripts/release/sign.sh "$V" "$S/site2" --latest
mkdir -p "$S/index-old/latest"
cp "$S/www/releases/latest/INDEX" "$S/www/releases/latest/INDEX.sig" "$S/index-old/latest/"
sleep 1 # a new index is issued a second after the served one
JK_RELEASE_SIGNING_KEY_FILE="$S/keys/release.key" JK_RELEASES_URL="$BASE" scripts/release/sign.sh "$V" "$S/site2" --latest
grep -qx "release $V [0-9]* [0-9]*" "$S/site2/latest/INDEX" || fail "the second index does not name $V as a release: $(cat "$S/site2/latest/INDEX")"
cmp -s "$S/site2/latest/INDEX" "$S/index-old/latest/INDEX" && fail "the second signing did not issue a new index"
mkdir -p "$S/index-new/latest"
cp "$S/site2/latest/INDEX" "$S/site2/latest/INDEX.sig" "$S/index-new/latest/"
rm -rf "$S/site2"
JK_RELEASE_KEYS=$pub JK_RELEASES_URL="$BASE" JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh --index "$S/index-new" | tail -1
refused "an index older than the served one (upload-site.sh --index)" "stale index" -- env JK_RELEASE_KEYS="$pub" JK_RELEASES_URL="$BASE" JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh --index "$S/index-old"
cmp -s "$S/www/releases/latest/INDEX" "$S/index-new/latest/INDEX" || fail "the site does not serve the newer index"
refused "a withdrawal onto a release that is not served" "served and signed" -- env JK_RELEASE_SIGNING_KEY_FILE="$S/keys/release.key" JK_RELEASES_URL="$BASE" scripts/release/index.sh "$S/index-bad" --withdraw "$V=9.9.9"
ok "the second index builds on the served one, and the first, older, is never served again"

step "the release index: a half-finished upload repaired from the kept copy; two uploads at once"
cmp -s "$JK_RELEASE_SCRATCH/served/INDEX" "$S/index-new/latest/INDEX" || fail "upload-site.sh kept no copy of the index it served"
idx() { # DIR FROM: an index signed from FROM (a site or none), naming $V again
  go run ./internal/release/cmd/jk-dist index -site "$1" -from "$2" -version "$V" -key-file "$S/keys/release.key" -keys "$pub" >/dev/null
}
upidx() { env JK_RELEASE_KEYS="$pub" JK_RELEASES_URL="$BASE" JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh --index "$@"; }
sitew() { # SRC DEST: a write to the site's store by someone else, its generation bumped
  local g="$S/www/releases/.generation/$2"
  mkdir -p "$(dirname "$g")"
  cp "$1" "$S/www/releases/$2"
  echo $(($(cat "$g" 2>/dev/null || echo 1) + 1)) >"$g"
}
sleep 1
idx "$S/idx-x" "$BASE"
idx "$S/idx-y" none # a first index: made from nothing the site served
# Cut short: X's INDEX.sig served, its INDEX not.
sitew "$S/idx-x/latest/INDEX.sig" latest/INDEX.sig
refused "an index over a served pair that does not verify" "--repair" -- upidx "$S/idx-x"
refused "a repair with an index not made from the kept copy" "another index" -- upidx "$S/idx-y" --repair "$JK_RELEASE_SCRATCH/served/INDEX"
upidx "$S/idx-x" --repair "$JK_RELEASE_SCRATCH/served/INDEX" | tail -1
cmp -s "$S/www/releases/latest/INDEX" "$S/idx-x/latest/INDEX" || fail "the repair did not serve X"
cmp -s "$JK_RELEASE_SCRATCH/served/INDEX" "$S/idx-x/latest/INDEX" || fail "the repair kept no copy of X"
refused "a repair of a site whose pair verifies" "nothing to repair" -- upidx "$S/idx-x" --repair "$JK_RELEASE_SCRATCH/served/INDEX"
ok "a half-finished upload is refused by name and repaired only from the kept copy"
# Two operators sign from X; the second uploads between the first's check and its copy.
sleep 1
idx "$S/idx-z" "$BASE"
sleep 1 # W differs from Z (issued a second later)
idx "$S/idx-w" "$BASE"
refused "an upload whose served index changed after its check" "changed since the check read it" -- env JK_UPLOAD_TEST_BETWEEN="env -u JK_UPLOAD_TEST_BETWEEN JK_RELEASE_KEYS=$pub JK_RELEASES_URL=$BASE JK_SITE_DEST=$S/www/releases scripts/release/upload-site.sh --index $S/idx-w >/dev/null" JK_RELEASE_KEYS="$pub" JK_RELEASES_URL="$BASE" JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh --index "$S/idx-z"
cmp -s "$S/www/releases/latest/INDEX" "$S/idx-w/latest/INDEX" || fail "the second operator's index is not the one served"
JK_RELEASE_KEYS=$pub go run ./internal/release/cmd/jk-dist verify -site "$BASE" -pointers >/dev/null || fail "the site's pointers do not verify after the race"
refused "the first operator's index, made from X, over W" "another index\\|stale index" -- upidx "$S/idx-z"
ok "of two uploads at once one lands; the other is refused by the precondition, then as made from another index"
# The store counts generations: the same bytes written again between the check and the copy still
# fail the precondition.
sleep 1
idx "$S/idx-v" "$BASE"
cp "$S/www/releases/latest/INDEX" "$S/served-same-INDEX"
refused "an upload whose served index was rewritten with the same bytes after its check" "changed since the check read it" -- env JK_UPLOAD_TEST_BETWEEN="cp $S/served-same-INDEX $S/www/releases/latest/INDEX && g=$S/www/releases/.generation/latest/INDEX && echo \$((\$(cat \$g) + 1)) >\$g" JK_RELEASE_KEYS="$pub" JK_RELEASES_URL="$BASE" JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh --index "$S/idx-v"
ok "a rewrite of the same bytes moves the generation, and the precondition holds"
# An operator stopped between INDEX and LATEST: the same directory uploaded again finishes it.
sleep 1
mkdir -p "$S/idx-l/$V" # a new LATEST naming $V, signed now, beside an index made from the served one
for f in SHA256SUMS SHA256SUMS.sig; do curl -fsSL -o "$S/idx-l/$V/$f" "$BASE/$V/$f"; done
go run ./internal/release/cmd/jk-dist sign -site "$S/idx-l" -version "$V" -latest -key-file "$S/keys/release.key" >/dev/null
rm -rf "${S:?}/idx-l/$V"
idx "$S/idx-l" "$BASE"
refused "an upload stopped after its index" "stopped after the index" -- env JK_UPLOAD_TEST_STOP_AFTER_INDEX=1 JK_RELEASE_KEYS="$pub" JK_RELEASES_URL="$BASE" JK_SITE_DEST="$S/www/releases" scripts/release/upload-site.sh --index "$S/idx-l"
cmp -s "$S/www/releases/latest/INDEX" "$S/idx-l/latest/INDEX" || fail "the stopped upload did not serve its INDEX"
cmp -s "$S/www/releases/latest/LATEST" "$S/idx-l/latest/LATEST" && fail "the stopped upload moved LATEST"
upidx "$S/idx-l" | tail -1
cmp -s "$S/www/releases/latest/LATEST" "$S/idx-l/latest/LATEST" || fail "the upload run again did not move LATEST"
JK_RELEASE_KEYS=$pub go run ./internal/release/cmd/jk-dist verify -site "$BASE" -pointers >/dev/null || fail "the site's pointers do not verify after the upload run again"
ok "an upload stopped between INDEX and LATEST is finished by running it again"
rm -rf "$S/idx-v" "$S/idx-l" "$S/served-same-INDEX"
rm -rf "$S/idx-x" "$S/idx-y" "$S/idx-z" "$S/idx-w"
cp "$S/repo/cc/jumpkick/jk-plugin-sdk/$V/jk-plugin-sdk-$V.jar" "$S/work/sdk.jar"
printf x >>"$S/repo/cc/jumpkick/jk-plugin-sdk/$V/jk-plugin-sdk-$V.jar"
refused "a repository file that is not the signed one (upload-repo.sh)" "does not match jk-repo-$V.sha256" -- env JK_RELEASE_KEYS="$pub" JK_SITE_DEST="$S/www/repo" JK_REPO_URL="$REPO" scripts/release/upload-repo.sh "$V" "$S/repo"
cp "$S/work/sdk.jar" "$S/repo/cc/jumpkick/jk-plugin-sdk/$V/jk-plugin-sdk-$V.jar"

step "the tap and bucket files, as the owner's tap and bucket repositories would hold them"
mkdir -p "$S/tap/Formula" "$S/bucket"
cp "$S/www/releases/$V/jk.rb" "$S/tap/Formula/jk.rb"
cp "$S/www/releases/$V/jk.json" "$S/bucket/jk.json"
python3 -I - "$S/www/releases/$V/SHA256SUMS" "$S/tap/Formula/jk.rb" "$S/bucket/jk.json" "$BASE" "$V" <<'PY'
import json, re, sys
sums = dict(reversed(l.split()) for l in open(sys.argv[1]))
rb, js, base, v = open(sys.argv[2]).read(), json.load(open(sys.argv[3])), sys.argv[4], sys.argv[5]
pairs = re.findall(r'url "([^"]+)"\s+sha256 "([0-9a-f]{64})"', rb)
assert len(pairs) == 4, pairs
for url, digest in pairs:
    name = url.rsplit('/', 1)[1]
    assert url == f"{base}/{v}/{name}" and sums[name] == digest, (url, digest)
assert f'version "{v}"' in rb and rb.count(' do\n') + rb.count(' do ') >= 6
assert js["version"] == v
for arch, a in js["architecture"].items():
    name = a["url"].rsplit('/', 1)[1]
    assert a["url"] == f"{base}/{v}/{name}" and sums[name] == a["hash"], (arch, a)
assert js["autoupdate"]["hash"]["url"] == "$baseurl/SHA256SUMS"
print("tap formula: 4 archives, bucket manifest:", len(js["architecture"]), "archives; every digest the signed SHA256SUMS's")
PY

if [ -n "$JAVA_REPO" ]; then
  step "hosting.sh: the site staged with these installers"
  scripts/release/hosting.sh "$S/hosting" "$JAVA_REPO" | tail -2
  cmp "$S/hosting/hosting/public/install.sh" install.sh && cmp "$S/hosting/hosting/public/install.ps1" install.ps1 && ok "staged installers are the clone's"
fi
cp install.sh install.ps1 "$S/www/"

step "clean machine: curl …/install.sh | sh, $V into home B"
B=$S/homes/b; mkdir -p "$S/homes/b-user"
curl -fsSL "http://127.0.0.1:$URLPORT/install.sh" | HOME=$S/homes/b-user JK_HOME=$B sh
jkb() { HOME=$S/homes/b-user JK_HOME=$B JAVA_HOME=$JAVA_HOME "$B/bin/jk" "$@"; }
[ "$(jkb --version)" = "jk $V" ] && ok "home B runs jk $V"
jkx_is_jk "$B" "install.sh"
for f in packs/java/pack.json packs/java/describe.json packs/java/payload.json; do
  [ -e "$B/$f" ] || fail "home B has no $f"
done
[ -e "$B/packs/java/lib" ] && fail "home B got the pack's jars from the platform archive"
jkb pack list
du -sh "$B" | cut -f1 | sed 's/^/home B on disk before any Java: /'

step "a Go project in home B: built, the Java pack not fetched"
cp -r "$S/src/e2e/testdata/tiny" "$S/work/tiny"
(cd "$S/work/tiny" && jkb build)
[ -e "$B/pack-payloads" ] && fail "a Go build fetched a pack"
ok "Go build, no pack fetched"

step "first use of the Java pack: the site unreachable, then a tampered pack archive, then the real one"
cp -r "$S/src/e2e/testdata/javaapp" "$S/work/javaapp-off"
refused "a first Java build with the site unreachable" "jk pack install java" -- env JK_RELEASES_URL=http://127.0.0.1:9 bash -c "cd '$S/work/javaapp-off' && HOME='$S/homes/b-user' JK_HOME='$B' '$B/bin/jk' build"
[ -e "$B/pack-payloads/java/$V" ] && fail "a failed first use left the pack's directory"
cp "$S/www/releases/$V/$PACK" "$S/work/pack.good"
printf x >>"$S/www/releases/$V/$PACK"
refused "a pack archive longer than the release's (jk pack install)" "refused, nothing unpacked" -- env HOME="$S/homes/b-user" JK_HOME="$B" "$B/bin/jk" pack install java
# The same length, one byte changed: the digest refuses it.
cp "$S/work/pack.good" "$S/work/pack.flip"; python3 -I -c 'import sys; p=sys.argv[1]; b=bytearray(open(p,"rb").read()); b[len(b)//2]^=1; open(p,"wb").write(b)' "$S/work/pack.flip"
cp "$S/work/pack.flip" "$S/www/releases/$V/$PACK"
refused "a tampered pack archive (jk pack install)" "refused, nothing unpacked" -- env HOME="$S/homes/b-user" JK_HOME="$B" "$B/bin/jk" pack install java
cp "$S/work/pack.good" "$S/www/releases/$V/$PACK"
[ -e "$B/pack-payloads/java/$V" ] && fail "a refused pack was unpacked"
cp -r "$S/src/e2e/testdata/javaapp" "$S/work/javaapp"
t0=$(date +%s)
# The fetch is an operational note in a job: a person sees it under -v.
(cd "$S/work/javaapp" && jkb test -v) 2>&1 | tee "$S/work/first-java.log"
grep -q "first use of the java pack $V" "$S/work/first-java.log" || fail "the first Java build did not say it fetched the pack"
[ "$(cat "$B/pack-payloads/java/$V/.payload")" = "$(sha "$S/www/releases/$V/$PACK")" ] || fail "the installed pack is not the published archive's"
echo "first Java build, pack fetch included: $(( $(date +%s) - t0 )) s"
(cd "$S/work/javaapp" && jkb build) | tail -2
jkb pack list
du -sh "$B" | cut -f1 | sed 's/^/home B on disk after the Java build: /'
du -sh "$B/pack-payloads" | cut -f1 | sed 's/^/the Java pack under the home: /'
ok "Java built and tested on the pack fetched from the site"

step "a third-party plugin compiled against the published SDK (a file:// repository) and run"
cp -r "$S/src/e2e/testdata/javaplugin" "$S/work/javaplugin"
repo_url="file://$S/www/repo/"
# JK_OFFICIAL_REPO_URL is read by the pack host from jkd's environment: a daemon started with it.
jkb daemon stop >/dev/null 2>&1 || true
# The plugin names only jk-plugin-sdk, as an author's does, and its build runs its test on a JVM
# started through the SDK's worker host: it fails when the published POM loses jk-host (JK-SKECW).
(cd "$S/work/javaplugin/hello-plugin" && JK_OFFICIAL_REPO_URL=$repo_url jkb build)
jar="$S/work/javaplugin/hello-plugin/target/hello-plugin-0.1.0-SNAPSHOT.jar"
[ -f "$jar" ] || fail "the plugin built no jar"
pin=$(sha "$jar")
sed -i "s/sha256 = \"SHA256\"/sha256 = \"$pin\"/" "$S/work/javaplugin/consumer/jk.toml"
(cd "$S/work/javaplugin/consumer" && JK_OFFICIAL_REPO_URL=$repo_url jkb trust plugin "sha256:$pin")
(cd "$S/work/javaplugin/consumer" && JK_OFFICIAL_REPO_URL=$repo_url jkb build)
out=$(cd "$S/work/javaplugin/consumer" && JK_OFFICIAL_REPO_URL=$repo_url jkb run)
grep -q "Hello from a jk plugin" <<<"$out" || fail "the plugin's output is not in the program's: $out"
grep -q "jk-plugin-sdk" "$S/work/javaplugin/consumer/jk-lock.toml" && grep -A3 "jk-plugin-sdk" "$S/work/javaplugin/consumer/jk-lock.toml" | head -4
want=$(awk -v n="cc/jumpkick/jk-plugin-sdk/$V/jk-plugin-sdk-$V.jar" '$2 == n { print $1 }' "$S/work/jk-repo-$V.sha256")
grep -q "$want" "$S/work/javaplugin/consumer/jk-lock.toml" && ok "the consumer's lock pins jk-plugin-sdk $V at the published digest"
ok "the plugin compiled against the published SDK and ran under jk $V"
jkb daemon stop >/dev/null 2>&1 || true

step "clean machine: install.ps1 under pwsh (linux tar.gz into C with the Java pack, windows/amd64 zip into D)"
C=$S/homes/c; D=$S/homes/d
HOME=$S/homes/c-user JK_HOME=$C JK_INSTALL_WITH=java pwsh -NoProfile -NonInteractive -File "$S/www/install.ps1"
[ "$(JK_HOME=$C "$C/bin/jk" --version)" = "jk $V" ] && ok "home C runs jk $V"
[ -f "$C/pack-payloads/java/$V/lib/jk-pack-host.jar" ] && ok "home C has the Java pack, installed with jk (JK_INSTALL_WITH=java)"
jkx_is_jk "$C" "install.ps1"
HOME=$S/homes/d-user JK_HOME=$D JK_INSTALL_PLATFORM=windows/amd64 pwsh -NoProfile -NonInteractive -File "$S/www/install.ps1"
[ -e "$D/versions/$V/bin/jk.exe" ] || fail "home D has no unpacked jk.exe"
[ -e "$D/versions/$V/INSTALLED" ] || fail "home D's unpacked version has no INSTALLED record"
tail -c 16 "$D/versions/$V/bin/jk.exe" | grep -q FAKE-PKCS7-BLOB && ok "home D's unpacked jk.exe is the swapped (signed) one (made current by itself on Windows)"
E=$S/homes/e
curl -fsSL "http://127.0.0.1:$URLPORT/install.sh" | HOME=$S/homes/e-user JK_HOME=$E sh -s -- --with-java
[ -f "$E/pack-payloads/java/$V/lib/jk-pack-host.jar" ] && ok "install.sh --with-java installed the Java pack"

java_project() { # WHY: a Java project made, locked, built, tested and guarded by $V in home A
  local t0; t0=$(date +%s)
  (cd "$S/work" && run new updapp -l java) | tail -3
  (cd "$S/work/updapp" && run lock && run build && run test && run guard) >"$S/work/after-update.log" 2>&1 ||
    { tail -30 "$S/work/after-update.log"; fail "jk $V in home A did not lock, build, test and guard its own project"; }
  grep -E "Guard >|guards:" "$S/work/after-update.log" | tail -2
  [ -d "$A/pack-payloads/java/$V" ] || fail "home A has no Java pack $V after a Java build"
  ok "jk $V in home A ($1) made, locked, built, tested and guarded a Java project: $(( $(date +%s) - t0 )) s, the pack's fetch from the local site included"
}
if [ "$PREV_RAW" = 0 ]; then
step "jk self update: home A from $P to $V; a Java project made by $V; rollback; update"
run self update --check
run self update 2>&1 | tee "$S/work/update.log"
grep -Eq "Updated jk $P (→|->) $V" "$S/work/update.log" || fail "the update did not say Updated jk $P → $V"
[ "$(run --version)" = "jk $V" ] || fail "home A does not run jk $V after the update"
ok "home A updated to $V"
if [ "$prev_jkx" = 1 ]; then
  jkx_is_jk "$A" "jk self update $P to $V"
else
  ok "jkx: $P's install.sh made none, and $P's jk self update links none (the next update or rollback does)"
fi
java_project "updated from $P"
run self status
# $P's installer wrote no record of what it unpacked: $V never makes such a version current again.
refused "$V's jk self rollback to $P, which $P's installer left without an INSTALLED record" "no record of what was installed" -- run self rollback
[ "$(run --version)" = "jk $V" ] || fail "home A left $V after a refused rollback"
ok "home A stays on $V: $P has no INSTALLED record to roll back to"
env HOME="$A0-user" JK_HOME="$A0" "${PREV_ENV[@]}" "$A0/bin/jk" self update
[ "$(JK_HOME=$A0 "$A0/bin/jk" --version)" = "jk $V" ] || fail "home A0 did not update to $V"
[ -e "$A0/pack-payloads" ] && fail "the update fetched a pack home A0 never used"
ok "home A0 updated from $P to $V, no pack fetched"
else
step "jk self update from $P: refused ($P verifies raw ed25519 signatures, $V publishes SSH ones); home A deleted and the installer run again, as the release notes say"
refused "$P's jk self update to $V (home A)" "the signature is not base64" -- run self update
[ "$(run --version)" = "jk $P" ] || fail "home A is not on $P after the refused update"
refused "$P's jk self update to $V (home A0)" "the signature is not base64" -- env HOME="$A0-user" JK_HOME="$A0" "${PREV_ENV[@]}" "$A0/bin/jk" self update
[ "$(JK_HOME=$A0 "$A0/bin/jk" --version)" = "jk $P" ] || fail "home A0 is not on $P after the refused update"
run daemon stop >/dev/null 2>&1 || true
rm -rf "$A" "$S/homes/a-user"
curl -fsSL "http://127.0.0.1:$URLPORT/install.sh" | HOME=$S/homes/a-user JK_HOME=$A sh
[ "$(run --version)" = "jk $V" ] || fail "home A does not run jk $V after the installer"
ok "home A deleted and installed again: jk $V"
jkx_is_jk "$A" "install.sh again"
java_project "installed again"

step "$V's own update and rollback: $P's SHA256SUMS re-signed in SSH form with the throwaway key"
refused "$V's jk self update to $P as published (raw signature)" "not an SSH signature" -- run self update "$P"
go run ./internal/release/cmd/jk-dist sign -site "$R" -version "$P" -key-file "$S/keys/release.key"
raw_sig "$R/$P/SHA256SUMS.sig" && fail "$P's SHA256SUMS.sig is still raw"
run self update "$P" 2>&1 | tee "$S/work/update.log"
grep -Eq "Updated jk $V (→|->) $P" "$S/work/update.log" || fail "the update did not say Updated jk $V → $P"
[ "$(run --version)" = "jk $P" ] || fail "home A does not run jk $P after jk self update $P"
jkx_is_jk "$A" "$V's jk self update to $P"
cmp -s "$A/bin/jk" <(tar -xzOf "$R/$P/jk-$P-linux-amd64.tar.gz" bin/jk) || fail "home A's jk is not the $P archive's"
ok "$V fetched, verified (SSH signature) and swapped in $P's published binary"
run self status
run self rollback
[ "$(run --version)" = "jk $V" ] || fail "$P's jk self rollback did not return home A to $V"
jkx_is_jk "$A" "$P's jk self rollback to $V"
ok "$P's jk self rollback returned home A to $V"
(cd "$S/work/updapp" && run build) >"$S/work/after-rollback.log" 2>&1 || { tail -30 "$S/work/after-rollback.log"; fail "jk $V did not build its project after the rollback"; }
ok "jk $V built its project after the rollback"
fi

step "a package manager's jk: $V's archive in libexec, linked from a prefix; a fresh home installed by its first command, then updated"
# As Homebrew and Scoop lay it out: the archive unpacked whole (ENTRY at its root), jk linked into
# a prefix. The home names only the site (a release's own is https://jumpkick.build/releases); the
# key is the one built into $V.
F=$S/homes/f; PM=$S/pm
mkdir -p "$F" "$S/homes/f-user" "$PM/libexec" "$PM/prefix/bin"
tar -xzf "$R/$V/jk-$V-linux-amd64.tar.gz" -C "$PM/libexec"
[ -f "$PM/libexec/ENTRY" ] || fail "$V's archive has no ENTRY at its root"
ln -s "$PM/libexec/bin/jk" "$PM/prefix/bin/jk"
printf '[release]\nsite = "%s"\n' "$BASE" >"$F/config.toml"
jkf() { env HOME="$S/homes/f-user" JK_HOME="$F" JK_RELEASE_KEYS= "$PM/prefix/bin/jk" "$@"; }
[ "$(jkf --version)" = "jk $V" ] || fail "the entry point's --version is not jk $V"
jkf self status | grep -q "Entry point" || fail "the entry point's self status has no Entry point row"
[ -e "$F/versions" ] && fail "--version or self status installed something"
jkf config >/dev/null 2>"$S/work/entry-first.log" || { cat "$S/work/entry-first.log"; fail "the entry point's first command failed"; }
grep -q "jk $V installed in" "$S/work/entry-first.log" || fail "the first command did not say it installed jk $V: $(cat "$S/work/entry-first.log")"
[ "$(JK_HOME=$F HOME=$S/homes/f-user "$F/bin/jk" --version)" = "jk $V" ] || fail "home F does not run jk $V"
jkf config >/dev/null 2>"$S/work/entry-second.log"
grep -q "installed in" "$S/work/entry-second.log" && fail "the second command installed again"
ok "a package manager's jk installed $V into a fresh home at its first command, and runs it there"
# An update of the home, through the entry point: to $P by name and back to $V ($P's files are
# signed by the key its tag built in when they are the published ones; $V's by the throwaway key).
upkeys=$pub${PREV_KEYS:+,$PREV_KEYS}
jkf_up() { env HOME="$S/homes/f-user" JK_HOME="$F" JK_RELEASE_KEYS="$upkeys" "$PM/prefix/bin/jk" self update "$@"; }
if ! tar -tzf "$R/$P/jk-$P-linux-amd64.tar.gz" | grep -qx FORM; then
  # $P predates release forms: $V never installs it, so the home has no other release to follow
  # until the previous release carries FORM.
  refused "jk self update $P through the entry point ($P's archive has no FORM)" "predates release forms" -- jkf_up "$P"
  [ -e "$F/versions/$P" ] && fail "the refused update to $P left versions/$P"
  [ "$(jkf --version)" = "jk $V" ] || fail "the entry point does not run the home's jk $V after the refused update"
  ok "the home stays on $V; following its updates is rehearsed once the previous release carries FORM"
else
  jkf_up "$P" >"$S/work/entry-update.log" 2>&1 || { cat "$S/work/entry-update.log"; fail "jk self update $P through the entry point"; }
  [ "$(jkf --version)" = "jk $P" ] || fail "the entry point does not run the home's jk $P after its update"
  if [ "$PREV_RAW" = 0 ]; then
    jkf_up "$V" >"$S/work/entry-update.log" 2>&1 || { cat "$S/work/entry-update.log"; fail "jk self update $V through the entry point"; }
    [ "$(jkf --version)" = "jk $V" ] || fail "the entry point does not run the home's jk $V after its update"
  fi
  ok "the entry point runs whatever the home's updates make current"
fi
jkf daemon stop >/dev/null 2>&1 || true

step "refusals: replayed LATEST, tampered SHA256SUMS, tampered archive, another key"
cp -r "$R/latest" "$S/latest-$V"
cp "$S/latest-replay/"* "$R/latest/"
refused "self update to a replayed (older, validly signed) LATEST" "stale or replayed" -- run self update
refused "install.sh over home B with the replayed LATEST" "stale or replayed" -- env HOME="$S/homes/b-user" JK_HOME="$B" sh install.sh
refused "install.ps1 over home C with the replayed LATEST" "stale or replayed" -- env HOME="$S/homes/c-user" JK_HOME="$C" pwsh -NoProfile -NonInteractive -File install.ps1
cp "$S/latest-$V/"* "$R/latest/"

name=jk-$V-linux-amd64.tar.gz
cp "$R/$V/SHA256SUMS" "$S/sums.good"
sed -i "s/^[0-9a-f]\{4\}/0000/" "$R/$V/SHA256SUMS"
refused "a SHA256SUMS changed under its signature (self update)" "matches no trusted release key" -- run self update "$V"
refused "a SHA256SUMS changed under its signature (install.sh)" "matches no trusted release key" -- env HOME="$S/homes/f-user" JK_HOME="$S/homes/f" sh install.sh
cp "$S/sums.good" "$R/$V/SHA256SUMS"

cp "$R/$V/$name" "$S/archive.good"
printf x >>"$R/$V/$name"
rm -rf "$A/versions/$V"
refused "a tampered archive (self update)" "SHA256SUMS says" -- run self update "$V"
refused "a tampered archive (install.sh)" "does not match SHA256SUMS" -- env HOME="$S/homes/g-user" JK_HOME="$S/homes/g" sh install.sh
refused "a tampered archive (jk-dist verify)" "SHA256SUMS says" -- env JK_RELEASE_KEYS="$pub" go run ./internal/release/cmd/jk-dist verify -site "$BASE"
cp "$S/archive.good" "$R/$V/$name"
printf x >>"$R/$V/$PACK"
refused "a tampered pack archive (jk-dist verify)" "SHA256SUMS says" -- env JK_RELEASE_KEYS="$pub" go run ./internal/release/cmd/jk-dist verify -site "$BASE"
refused "a tampered pack archive (install.sh --with-java)" "does not match SHA256SUMS" -- env HOME="$S/homes/h-user" JK_HOME="$S/homes/h" sh install.sh --with-java
cp "$S/work/pack.good" "$R/$V/$PACK"

go run ./internal/release/cmd/jk-dist sign -site "$S/site" -version "$V" -latest -key-file "$S/keys/other.key" >/dev/null 2>&1 || true
cp "$S/site/latest/"* "$R/latest/"
refused "a LATEST signed by another key (self update)" "matches no trusted release key" -- run self update
refused "a LATEST signed by another key (install.sh)" "matches no trusted release key" -- env HOME="$S/homes/i-user" JK_HOME="$S/homes/i" sh install.sh
cp "$S/latest-$V/"* "$R/latest/"
run self update
[ "$(run --version)" = "jk $V" ] && ok "home A back on $V from the restored site"

step "done"
for h in "$S"/homes/*; do [ -x "$h/bin/jk" ] && JK_HOME=$h HOME=$h-user "$h/bin/jk" daemon stop >/dev/null 2>&1 || true; done
echo "REHEARSAL PASSED"
