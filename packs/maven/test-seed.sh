#!/bin/sh
# Seeds a Maven local repository with what the maven pack's e2e fixture (e2e/testdata/mavenreactor)
# resolves, by building a copy of it with plain Maven, then prints the variable the tests take it
# from (JK_E2E_MAVEN_REPO=<dir>). The tests copy it into each test's private ~/.m2/repository and
# build offline; without it they skip.
#
#   test-seed.sh <repository dir> [<mirror URL>]
#
#   env $(packs/maven/test-seed.sh /var/tmp/me/maven-seed) go test ./e2e -run TestMaven
#
# Maven runs with a private home under the repository's parent (never ~/.m2), from Maven Central,
# or from the mirror given (a file:// URL of another local repository stays off the network). The
# resolver's tracking files are removed, so an offline build accepts what the seed holds whatever
# repository it came from.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
repo=${1:?usage: test-seed.sh <repository dir> [<mirror URL>]}
mirror=${2:-}
mvn=$(command -v mvn) || { echo "test-seed.sh: no mvn on PATH" >&2; exit 2; }
mkdir -p "$repo"
repo=$(cd "$repo" && pwd)
work=$(dirname "$repo")/maven-seed-work.$$
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/home"
cp -R "$here/../../e2e/testdata/mavenreactor" "$work/project"
settings=""
if [ -n "$mirror" ]; then
    cat >"$work/settings.xml" <<EOF
<settings><mirrors><mirror><id>seed</id><mirrorOf>*</mirrorOf><url>$mirror</url></mirror></mirrors></settings>
EOF
    settings="-s $work/settings.xml"
fi
(
    cd "$work/project"
    # shellcheck disable=SC2086 # -s and its file, or nothing
    HOME="$work/home" MAVEN_OPTS="-Duser.home=$work/home" JK_FORGE_CLI=0 \
        "$mvn" -B -ntp -Dmaven.repo.local="$repo" $settings package >"$work/seed.log" 2>&1 ||
        { cat "$work/seed.log" >&2; exit 1; }
)
find "$repo" \( -name _remote.repositories -o -name '*.lastUpdated' -o -name resolver-status.properties \) -exec rm -f {} +
echo "JK_E2E_MAVEN_REPO=$repo"
