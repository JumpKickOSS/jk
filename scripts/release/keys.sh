#!/bin/sh
# Prints the release keys to trust, comma separated: $JK_RELEASE_KEYS, else the ones the installers
# build in (install.sh's BUILTIN_KEYS), and nothing when there are none. The two installers must
# build in the same ones, or this fails. With --builtin, the installers' alone.
#
#   scripts/release/keys.sh [--builtin]
set -eu
cd "$(dirname "$0")/../.."
sh=$(sed -n 's/^BUILTIN_KEYS="\(.*\)"$/\1/p' install.sh)
ps=$(sed -n "s/^\$BuiltinKeys = '\([^']*\)'.*/\1/p" install.ps1)
[ "$sh" = "$ps" ] || { echo "keys.sh: install.ps1's \$BuiltinKeys is not install.sh's BUILTIN_KEYS" >&2; exit 1; }
if [ "${1:-}" != --builtin ] && [ -n "${JK_RELEASE_KEYS:-}" ]; then sh=$JK_RELEASE_KEYS; fi
printf '%s\n' "$sh" | tr ' ' ','
