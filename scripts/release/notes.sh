#!/usr/bin/env bash
# Prints the release notes of VERSION: its "## VERSION" section of CHANGELOG.md, without the
# heading. Fails when there is none.
#
#   scripts/release/notes.sh VERSION
set -euo pipefail
cd "$(dirname "$0")/../.."
version="${1:?usage: notes.sh VERSION}"
version="${version#v}"
notes="$(awk -v h="## $version" '$0 == h { on = 1; next } on && /^## / { exit } on { print }' CHANGELOG.md)"
[ -n "$(printf '%s' "$notes" | tr -d '[:space:]')" ] || { echo "notes.sh: CHANGELOG.md has no '## $version' section" >&2; exit 1; }
printf '%s\n' "$notes" | sed -e '/./,$!d'
