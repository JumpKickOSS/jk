#!/usr/bin/env bash
set -euo pipefail
. ./scripts/lib.sh
source "$(dirname "$0")/common.sh"

build() {
  local v=$1
  go build -ldflags "-X main.version=${v}" ./cmd/shop
  if [ -n "$X" ]; then
    echo "{"
  fi
}

function publish {
  ./scripts/upload.sh "$1"
}

build "$VERSION"
publish dist/shop
