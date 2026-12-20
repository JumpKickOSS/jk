#!/usr/bin/env bash
# Stages jumpkick.build's Firebase Hosting site with this repository's installers, and with
# --deploy deploys it: run by the orchestrator under the owner's Firebase login, after
# upload-site.sh has made the release live, so the new installers never meet a pointer they
# cannot verify.
#
# The site's other files (the home page, its media, firebase.json with the /releases redirect to
# the bucket) are the Java-only jk's, read from its repository with git archive, which writes
# nothing there. Only /install.sh and /install.ps1 change; a Firebase deploy replaces the whole
# site, so everything else is deployed again as it was.
#
#   scripts/release/hosting.sh STAGE JAVA_REPO [REF] [--deploy]
#
#   STAGE       an empty directory to lay the site out in
#   JAVA_REPO   a checkout of JumpKickOSS/jk-java (~/src/oss/jk-java)
#   REF         the commit there to take the site from (default HEAD; hosting/ differs from
#               v0.60.0 only in the installers this replaces)
#   FIREBASE_PROJECT  default jkbuild (jk-java's .firebaserc)
#   JK_RELEASES_URL   the site the installers read (default https://jumpkick.build/releases)
set -euo pipefail
cd "$(dirname "$0")/../.."
stage="${1:?usage: hosting.sh STAGE JAVA_REPO [REF] [--deploy]}"
java="${2:?usage: hosting.sh STAGE JAVA_REPO [REF] [--deploy]}"
ref=HEAD
deploy=0
for a in "${@:3}"; do
  case "$a" in
    --deploy) deploy=1 ;;
    *) ref="$a" ;;
  esac
done
base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
die() { echo "hosting.sh: $*" >&2; exit 1; }

keys="$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' install.sh)"
[ -n "$keys" ] || die "install.sh builds in no release key: commit the public key first"
# shellcheck disable=SC2016 # PowerShell's $BuiltinKeys, matched literally
grep -q "^\$BuiltinKeys = '$keys'" install.ps1 || die "install.ps1's \$BuiltinKeys is not install.sh's BUILTIN_KEYS"
mkdir -p "$stage"
[ -z "$(ls -A "$stage")" ] || die "$stage is not empty"
git -C "$java" archive "$ref" firebase.json .firebaserc hosting/public | tar -x -C "$stage"
grep -q '"source": "/releases/:path\*"' "$stage/firebase.json" || die "$java's firebase.json at $ref has no /releases redirect"
cp install.sh "$stage/hosting/public/install.sh"
cp install.ps1 "$stage/hosting/public/install.ps1"
chmod 755 "$stage/hosting/public/install.sh"
echo "hosting.sh: $stage: jk-java's site at $ref with this repository's install.sh and install.ps1 ($(git rev-parse --short HEAD))"

cmd=(npx --yes firebase-tools@15.30.2 deploy --only hosting --project "${FIREBASE_PROJECT:-jkbuild}" --non-interactive)
if [ "$deploy" != 1 ]; then
  echo "hosting.sh: to deploy: (cd $stage && ${cmd[*]})   or run this again with --deploy"
  exit 0
fi
# The new installers verify LATEST with the built-in key: the site must already serve one it signs.
JK_RELEASE_KEYS="$keys" go run ./internal/release/cmd/jk-dist verify -site "$base" -pointers ||
  die "$base does not serve a LATEST signed by the built-in key: run upload-site.sh first"
# And the release LATEST names must be whole: every file its signed SHA256SUMS lists, as served,
# checked by the jk-dist of the tag that made it (a tree checks what it builds, and an earlier
# release lacks a later tree's files).
latest="$(curl -fsSL "$base/latest/LATEST" | sed -n 's/^version //p')"
[ -n "$latest" ] || die "$base/latest/LATEST names no version"
git rev-parse -q --verify "refs/tags/v$latest" >/dev/null || die "no tag v$latest here: git fetch --tags, then run this again"
tool="$(mktemp -d "${TMPDIR:-/var/tmp}/jk-hosting.XXXXXX")"
trap 'git worktree remove --force "$tool" >/dev/null 2>&1 || rm -rf "$tool"' EXIT
git worktree add -q --detach "$tool" "v$latest"
(cd "$tool" && JK_RELEASE_KEYS="$keys" go run ./internal/release/cmd/jk-dist verify -site "$base" -version "$latest") ||
  die "$base's $latest does not verify (by v$latest's jk-dist): the installers would install a release that fails"
(cd "$stage" && "${cmd[@]}")
for f in install.sh install.ps1; do
  curl -fsSL "${base%/releases}/$f?nocache=$RANDOM" | cmp - "$f" || die "${base%/releases}/$f is not this repository's $f after the deploy"
done
echo "hosting.sh: ${base%/releases}/install.sh and install.ps1 are this repository's"
