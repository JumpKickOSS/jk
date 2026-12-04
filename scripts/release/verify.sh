#!/usr/bin/env bash
# Verifies a published release the way a client does and more: LATEST's and SHA256SUMS's ed25519
# signatures against the trusted keys, every archive against SHA256SUMS, every platform present
# (jk-dist verify); then each Sigstore bundle with cosign, pinned to the release workflow of this
# repository and GitHub's OIDC issuer; then the SLSA provenance attestation with gh.
#
#   scripts/release/verify.sh [VERSION]      (default: LATEST's)
#
#   JK_RELEASES_URL   the site (default https://jumpkick.build/releases)
#   JK_RELEASE_KEYS   the trusted public keys (base64, comma separated)
#   JK_RELEASE_REPO   owner/name of the repository whose workflow signed (default $GITHUB_REPOSITORY)
#   JK_VERIFY_COSIGN=0, JK_VERIFY_ATTESTATION=0 skip those parts (a site that has no bundles yet)
set -euo pipefail
cd "$(dirname "$0")/../.."
base="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
base="${base%/}"
version="${1:-}"
version="${version#v}"
: "${JK_RELEASE_KEYS:?set JK_RELEASE_KEYS to the trusted release keys}"

args=(-site "$base")
[ -n "$version" ] && args+=(-version "$version")
go run ./internal/release/cmd/jk-dist verify "${args[@]}"
if [ -z "$version" ]; then
  version="$(curl -fsSL "$base/latest/LATEST" | sed -n 's/^version //p')"
fi

work="$(mktemp -d "${RUNNER_TEMP:-/var/tmp}/jk-verify.XXXXXX")"
trap 'rm -rf "$work"' EXIT
curl -fsSL -o "$work/SHA256SUMS" "$base/$version/SHA256SUMS"
files=(SHA256SUMS)
while read -r _ name; do files+=("$name"); done <"$work/SHA256SUMS"

repo="${JK_RELEASE_REPO:-${GITHUB_REPOSITORY:-}}"
if [ "${JK_VERIFY_COSIGN:-1}" != 0 ]; then
  [ -n "$repo" ] || { echo "verify.sh: set JK_RELEASE_REPO (owner/name)" >&2; exit 1; }
  command -v cosign >/dev/null 2>&1 || { echo "verify.sh: cosign is needed (JK_VERIFY_COSIGN=0 to skip)" >&2; exit 1; }
  for f in "${files[@]}"; do
    [ -e "$work/$f" ] || curl -fsSL -o "$work/$f" "$base/$version/$f"
    curl -fsSL -o "$work/$f.sigstore.json" "$base/$version/$f.sigstore.json"
    cosign verify-blob --bundle "$work/$f.sigstore.json" \
      --certificate-identity-regexp "^https://github.com/$repo/\.github/workflows/release\.yml@refs/tags/v" \
      --certificate-oidc-issuer https://token.actions.githubusercontent.com "$work/$f" >/dev/null
    echo "verify.sh: $f: Sigstore bundle verified"
  done
fi
if [ "${JK_VERIFY_ATTESTATION:-1}" != 0 ]; then
  command -v gh >/dev/null 2>&1 || { echo "verify.sh: gh is needed for the provenance (JK_VERIFY_ATTESTATION=0 to skip)" >&2; exit 1; }
  for f in "${files[@]}"; do
    [ "$f" = SHA256SUMS ] && continue
    [ -e "$work/$f" ] || curl -fsSL -o "$work/$f" "$base/$version/$f"
    gh attestation verify "$work/$f" --repo "$repo" \
      --signer-workflow "$repo/.github/workflows/release.yml" >/dev/null
    echo "verify.sh: $f: SLSA provenance verified"
  done
fi
echo "verify.sh: jk $version verified"
