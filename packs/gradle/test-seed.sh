#!/bin/sh
# Seeds what the gradle pack's e2e fixture (e2e/testdata/gradlebuild) needs offline, by building a
# copy of it with plain Gradle, then prints the variable the tests take it from
# (JK_E2E_GRADLE_SEED=<dir>). The seed holds:
#
#   <dir>/modules-2   Gradle's dependency cache after the build (the tests copy it into each test's
#                     private GRADLE_USER_HOME/caches and build offline)
#   <dir>/wrapper     gradlew, gradlew.bat and gradle/wrapper/ for the Gradle that seeded it (the
#                     tests put them into the fixture's copy, and the installed Gradle in the
#                     wrapper's distribution directory, so the wrapper downloads nothing)
#
#   test-seed.sh <seed dir>
#
#   env $(packs/gradle/test-seed.sh /var/tmp/me/gradle-seed) go test ./e2e -run TestGradle
#
# Gradle (the `gradle` on PATH, or $GRADLE_HOME/bin/gradle) runs with a private home under the
# seed's parent (never ~/.gradle) and without a daemon, from Maven Central. Without the seed the
# tests skip.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
seed=${1:?usage: test-seed.sh <seed dir>}
if [ -n "${GRADLE_HOME:-}" ]; then
    gradle=$GRADLE_HOME/bin/gradle
else
    gradle=$(command -v gradle) || { echo "test-seed.sh: no gradle on PATH (or GRADLE_HOME)" >&2; exit 2; }
fi
mkdir -p "$seed"
seed=$(cd "$seed" && pwd)
work=$(dirname "$seed")/gradle-seed-work.$$
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/home"
cp -R "$here/../../e2e/testdata/gradlebuild" "$work/project"
(
    cd "$work/project"
    export HOME="$work/home" GRADLE_USER_HOME="$work/home/.gradle" JAVA_TOOL_OPTIONS="-Duser.home=$work/home" JK_FORGE_CLI=0
    { "$gradle" --no-daemon --console=plain wrapper && "$gradle" --no-daemon --console=plain build; } >"$work/seed.log" 2>&1 ||
        { cat "$work/seed.log" >&2; exit 1; }
)
rm -rf "$seed/modules-2" "$seed/wrapper"
cp -R "$work/home/.gradle/caches/modules-2" "$seed/modules-2"
find "$seed/modules-2" \( -name '*.lock' -o -name gc.properties \) -exec rm -f {} +
mkdir -p "$seed/wrapper"
cp -R "$work/project/gradlew" "$work/project/gradlew.bat" "$work/project/gradle" "$seed/wrapper/"
echo "JK_E2E_GRADLE_SEED=$seed"
