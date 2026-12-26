#!/usr/bin/env bash
# Runs the images of e2e/testdata/imagepairs in podman: a Go and a Java backend, each behind a static
# front end (nginx) and behind a Node server, and each with the static front end inside it. Every front
# end must reach its backend. The e2e tests run the same images' files without an engine.
#
#   scripts/image-pairs.sh <jk> [<packs dir>]     # packs: this tree's, assembled, when left out
#
# Go, Node and a JDK 25 ($JAVA_HOME) are the machine's; the default bases are pulled (no login). Every
# image, container and network it makes is named jk-pairs-<pid> and is removed at the end, with its
# homes and files under /var/tmp. It touches nothing else of podman's.
set -euo pipefail
jk=$(realpath "${1:?usage: scripts/image-pairs.sh <jk> [<packs dir>]}")
root=$(realpath "$(dirname "$0")/..")
packs=$(realpath "${2:-$root/packs}")
name=jk-pairs-$$
work=$(mktemp -d /var/tmp/jkpairs.XXXXXX)
podman=$(command -v podman)
containers=() images=() network=
private=(env -u DOCKER_CONFIG -u REGISTRY_AUTH_FILE -u XDG_RUNTIME_DIR
  HOME="$work/user" JK_HOME="$work/jk" JK_STORE_DIR="$work/jk/store" JK_M2_LOCAL="$work/m2" GRADLE_USER_HOME="$work/gradle"
  JAVA_TOOL_OPTIONS="-Duser.home=$work/user" XDG_CONFIG_HOME="$work/user/.config" TMPDIR="$work/tmp"
  GOPATH="$work/go" GOCACHE="$work/gocache" JK_PACKS="$packs" JK_FORGE_CLI=0 JK_AUTO_UPDATE=0 JK_AGENTS=none JK_NONINTERACTIVE=1)
# shellcheck disable=SC2329 # the trap calls it
clean() {
  local status=$?
  [ ${#containers[@]} = 0 ] || "$podman" rm -f -i -t 1 "${containers[@]}" >/dev/null || true
  [ -z "$network" ] || "$podman" network rm "$network" >/dev/null || true
  [ ${#images[@]} = 0 ] || "$podman" rmi "${images[@]}" >/dev/null || true
  "${private[@]}" "$jk" daemon stop >/dev/null 2>&1 || true
  chmod -R u+w "$work" 2>/dev/null || true
  rm -rf "$work"
  exit "$status"
}
trap clean EXIT
mkdir -p "$work"/{user,jk,tmp,out}
cp -R "$root/e2e/testdata/imagepairs" "$work/pairs"

(cd "$work/pairs" && "${private[@]}" "$jk" image --registry "localhost/$name" --tag t --tarball "$work/out")
"$podman" network create "$name" >/dev/null
network=$name
for i in api java-api shop java-shop site server; do
  "$podman" load -q -i "$work/out/$i.tar" >/dev/null
  images+=("localhost/$name/$i:t")
done

# start <container> <image> [podman run options...]: without capabilities, as the image's own user
start() {
  local c=$name-$1 i=$2
  shift 2
  "$podman" run -d --name "$c" --network "$name" --cap-drop=all "$@" "localhost/$name/$i:t" >/dev/null
  containers+=("$c")
}
failed=0
# expect <container> <port> <path> <text>: what it answers
expect() {
  local at got=
  at=$("$podman" port "$name-$1" "$2/tcp" | head -1)
  for _ in $(seq 100); do
    if got=$(curl -fsS --max-time 5 "http://$at$3" 2>/dev/null) && [[ $got == *"$4"* ]]; then
      echo "ok    $1$3: $4 (uid $("$podman" inspect -f '{{.Config.User}}' "$name-$1"))"
      return
    fi
    [ "$("$podman" inspect -f '{{.State.Running}}' "$name-$1")" = true ] || break
    sleep 0.1
  done
  echo "FAIL  $1$3: want $4, got: $got" >&2
  "$podman" logs "$name-$1" 2>&1 | tail -5 >&2
  failed=1
}
for lang in Go Java; do
  prefix=
  [ $lang = Go ] || prefix=java-
  # Two images: the front end finds its backend under the name api, given here by address: podman's own
  # name service fails on a machine where it outlived its network namespace.
  start "${prefix}api" "${prefix}api"
  api=$("$podman" inspect -f "{{(index .NetworkSettings.Networks \"$name\").IPAddress}}" "$name-${prefix}api")
  for front in site:8080 server:3000; do
    f=${front%:*}
    start "$lang-$f" "$f" --add-host "api:$api" -p "127.0.0.1::${front#*:}"
  done
  expect "$lang-site" 8080 / "the shop"
  expect "$lang-site" 8080 /api/hello "hello from $lang"
  expect "$lang-server" 3000 / "the shop: hello from $lang"
  "$podman" rm -f -t 1 "$name-${prefix}api" >/dev/null
  # One image.
  start "$lang-shop" "${prefix}shop" -p 127.0.0.1::8080
  expect "$lang-shop" 8080 / "the shop"
  expect "$lang-shop" 8080 /api/hello "hello from $lang"
done
exit $failed
