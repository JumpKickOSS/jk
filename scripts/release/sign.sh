#!/usr/bin/env bash
# Signs release VERSION in SITE. The ed25519 signatures the clients check are mandatory:
# SHA256SUMS.sig, and with --latest latest/LATEST and LATEST.sig, from the key in
# $JK_RELEASE_SIGNING_KEY (base64 seed; a GitHub Actions secret). Then, as evidence a third party
# can check without trusting that key, a Sigstore keyless signature bundle per archive and for
# SHA256SUMS (<file>.sigstore.json), made by cosign with the workflow's OIDC identity; on a CI
# runner (CI=true) that part is mandatory too, elsewhere it is skipped when cosign is absent.
#
#   scripts/release/sign.sh VERSION SITE [--latest]
set -euo pipefail
cd "$(dirname "$0")/../.."
version="${1:?usage: sign.sh VERSION SITE [--latest]}"
site="${2:?usage: sign.sh VERSION SITE [--latest]}"
version="${version#v}"
latest=()
[ "${3:-}" = --latest ] && latest=(-latest)

[ -n "${JK_RELEASE_SIGNING_KEY:-}" ] || { echo "sign.sh: JK_RELEASE_SIGNING_KEY is empty: no release is published unsigned" >&2; exit 1; }
go run ./internal/release/cmd/jk-dist sign -site "$site" -version "$version" "${latest[@]}"

if ! command -v cosign >/dev/null 2>&1; then
  if [ "${CI:-}" = true ]; then
    echo "sign.sh: cosign is not installed on a CI runner" >&2
    exit 1
  fi
  echo "sign.sh: no cosign: the Sigstore bundles are not made (CI makes them)" >&2
  exit 0
fi
for f in "$site/$version/jk-$version-"* "$site/$version/SHA256SUMS"; do
  case "$f" in *.sigstore.json | *.sig) continue ;; esac
  cosign sign-blob --yes --bundle "$f.sigstore.json" "$f" >/dev/null
  echo "sign.sh: $(basename "$f").sigstore.json"
done
