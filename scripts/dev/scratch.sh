#!/bin/sh
# The three-day rule for scratch: homes, caches and build folders under /var/tmp go after three days
# without use, unless someone renewed them (AGENTS.md, rule 7).
#
#   scripts/dev/scratch.sh                                   what a sweep would delete, and why (deletes nothing)
#   scripts/dev/scratch.sh keep PATH --why TEXT [--days N]   renew PATH, for 3 days at most
#   scripts/dev/scratch.sh sweep                             delete them (refused until the host's owner allowed it)
#   scripts/dev/scratch.sh gocache [--max GIB]               hold Go's build cache to 40 GiB, oldest use first
#
# The rules it follows are at the head of scripts/dev/scratch/main.go.
set -eu
from=$(pwd)
cd "$(dirname "$0")/../.."
exec go run ./scripts/dev/scratch -from "$from" "$@"
