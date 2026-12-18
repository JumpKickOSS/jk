#!/usr/bin/env bash
# Signs release VERSION in SITE. The ed25519 signatures the clients check are mandatory:
# SHA256SUMS.sig, and with --latest latest/LATEST and LATEST.sig and the release index
# (latest/INDEX and INDEX.sig: the index $JK_RELEASES_URL serves, its line of this release's form
# moved to VERSION; JK_RELEASE_NEW_INDEX=1 starts the first one, refused when the site serves one),
# from the key in
# $JK_RELEASE_SIGNING_KEY (base64 seed; a secret of the release environment) or in the file
# $JK_RELEASE_SIGNING_KEY_FILE names (jk-dist keygen -out). Neither is ever printed. The key must
# be one the installers build in (install.sh's BUILTIN_KEYS), or nothing a client trusts would
# verify the release; JK_RELEASE_KEYS names others to accept. Then, as evidence a third party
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

key=()
if [ -n "${JK_RELEASE_SIGNING_KEY_FILE:-}" ]; then
  key=(-key-file "$JK_RELEASE_SIGNING_KEY_FILE")
elif [ -z "${JK_RELEASE_SIGNING_KEY:-}" ]; then
  echo "sign.sh: JK_RELEASE_SIGNING_KEY is empty and JK_RELEASE_SIGNING_KEY_FILE unset: no release is published unsigned" >&2
  exit 1
fi
trusted="${JK_RELEASE_KEYS:-$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' install.sh)}"
signed="$(go run ./internal/release/cmd/jk-dist sign -site "$site" -version "$version" "${latest[@]}" "${key[@]}")"
echo "sign.sh: $signed"
pub="${signed##* }"
case ",${trusted// /,}," in
  *",$pub,"*) ;;
  *)
    echo "sign.sh: the signing key's public half $pub is not a key the installers build in ($trusted): no client would trust this release" >&2
    exit 1
    ;;
esac

if [ "${#latest[@]}" -gt 0 ]; then
  from="${JK_RELEASES_URL:-https://jumpkick.build/releases}"
  from="${from%/}"
  if [ "${JK_RELEASE_NEW_INDEX:-}" = 1 ]; then
    if curl -fsSL -o /dev/null "$from/latest/INDEX" 2>/dev/null; then
      echo "sign.sh: JK_RELEASE_NEW_INDEX=1 but $from serves a release index already: it is changed, never started again" >&2
      exit 1
    fi
    from=none
  fi
  go run ./internal/release/cmd/jk-dist index -site "$site" -from "$from" -version "$version" "${key[@]}" | sed 's/^/sign.sh: /'
fi

if ! command -v cosign >/dev/null 2>&1; then
  if [ "${CI:-}" = true ]; then
    echo "sign.sh: cosign is not installed on a CI runner" >&2
    exit 1
  fi
  echo "sign.sh: no cosign: the Sigstore bundles are not made (CI makes them)" >&2
  exit 0
fi
# Every file SHA256SUMS lists (the platform archives and the packs' archives), and SHA256SUMS: what
# verify.sh checks a bundle of.
for f in $(awk '{ print $2 }' "$site/$version/SHA256SUMS" | sed "s|^|$site/$version/|") "$site/$version/SHA256SUMS"; do
  cosign sign-blob --yes --bundle "$f.sigstore.json" "$f" >/dev/null
  echo "sign.sh: $(basename "$f").sigstore.json"
done
