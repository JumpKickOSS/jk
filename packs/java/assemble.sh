#!/bin/sh
# Builds the Java pack host (module server/pack-host of the Java tree in jvm/), lays its runtime jars
# down in lib/ beside pack.json, where the host and worker launches find them as ${pack}/lib/*, and
# writes describe.json: the host's own pack/describe answer, which jkd reads before any host runs
# (claims, toolchain kinds, the JDK the host itself needs).
#
#   JK_PACK_BUILD_HOME  the directory build-home.sh makes once and reuses (under /var/tmp, say): the
#                       released jk that build-jk.sha256 pins, with a store, a Maven repository and a
#                       HOME of its own; every jk and java below runs in it, and its daemon is
#                       stopped at the end
#   JK_PACK_NO_BUILD=1  copy what the tree last built without building (needs no build home)
#   JK_PACK_HOST_TREE   the Java tree to build (default: jvm/ beside this script)
#   JK_PACK_BUILT_BY    a directory of packs (<dir>/java/pack.json) the jk builds with instead of its
#                       release's own (prove-bootstrap.sh: the pack rebuilt by itself)
#   JK_PACK_MODEL       what the build resolves, when it is known (prove-bootstrap.sh): the file is
#                       taken in place of asking the jk that builds
#   JK_PACK_PLUGINS     the jk plugins laid down in plugins/ (default: the ones the pack's plugin
#                       bridge carries, and jk's Kotlin and Groovy compilers); "none" lays down none
#   JAVA_HOME           the JDK (25 or later) that builds the pack and runs the host once to
#                       describe it; unset, jk downloads one into the build home
set -eu
# On Windows (Git for Windows' sh) the C:/... form: java.exe reads -cp "$here/lib/*" as given.
case "$(uname -s)" in
MINGW*|MSYS*|CYGWIN*) here=$(cd "$(dirname "$0")" && pwd -W) ;;
*) here=$(cd "$(dirname "$0")" && pwd) ;;
esac
tree=${JK_PACK_HOST_TREE:-$here/jvm}
target=$tree/target/server/pack-host
# What the build resolved, by member: PluginBundles takes each plugin's runtime jars from it.
model=$tree/target/pack-model.json
plugins=${JK_PACK_PLUGINS:-protobuf antlr avro openapi jooq jaxb json-schema asyncapi generator localizer taglib spring-boot micronaut quarkus hibernate javafx grails intellij lint minified image-builder kotlin-compiler groovy-compiler}
[ "$plugins" = none ] && plugins=
java=${JAVA_HOME:+$JAVA_HOME/bin/}java
# run: a command in the build home's environment, when there is one.
if [ -n "${JK_PACK_BUILD_HOME:-}" ]; then
    buildenv=$("$here/build-home.sh" "$JK_PACK_BUILD_HOME")
    trap '"$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop' EXIT
    "$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop # one a killed run left could hold another pack
    # shellcheck disable=SC2086 # one VAR=value per word is wanted
    run() { env $buildenv ${JK_PACK_BUILT_BY:+"JK_PACKS=$JK_PACK_BUILT_BY"} "$@"; }
    jk=$(printf '%s\n' "$buildenv" | sed -n 's/^JK_HOME=//p')/bin/jk
    java=$(run "$jk" toolchain ensure jdk 25)/bin/java
else
    run() { "$@"; }
fi
if [ "${JK_PACK_NO_BUILD:-}" != 1 ]; then
    if [ -z "${JK_PACK_BUILD_HOME:-}" ]; then
        echo "assemble.sh: set JK_PACK_BUILD_HOME=/var/tmp/<dir>, a directory of its own to build in" >&2
        exit 2
    fi
    # The host, and jk's plugin workers, which the pack's plugin bridge forks (server/pack-host
    # Plugins).
    set -- -m server/pack-host
    for p in $plugins; do set -- "$@" -m "plugins/$p"; done
    # A pack that builds itself is no proof when its jars come from the cache: -F runs every action.
    (cd "$tree" && run "$jk" build -S ${JK_PACK_BUILT_BY:+-F} "$@")
    if [ -n "${JK_PACK_MODEL:-}" ]; then
        cp "$JK_PACK_MODEL" "$model"
    else
        (cd "$tree" && run "$jk" ide --print-model --no-sources > "$model")
    fi
fi
if [ ! -f "$target/jk-pack-host.jar" ] || [ ! -d "$target/lib" ]; then
    echo "assemble.sh: $target has no jk-pack-host.jar and lib/; build server/pack-host first" >&2
    exit 1
fi
rm -rf "${here:?}/lib"
mkdir -p "$here/lib"
cp "$target/lib/"*.jar "$here/lib/"
cp "$target/jk-pack-host.jar" "$here/lib/"
# Which source this pack is (javatest.Source): a pack copied from a worktree that builds another
# branch's Java then says so in the tests' logs.
{
    printf 'tree %s\n' "$tree"
    printf 'commit %s\n' "$(git -C "$tree" rev-parse HEAD 2>/dev/null || echo unknown)"
    if [ -n "$(git -C "$tree" status --porcelain -- server 2>/dev/null)" ]; then
        printf 'uncommitted changes under server/\n'
    fi
} > "$here/lib/SOURCE"
# The jars that run outside lib/*, each with the tree's classes it needs inside: the test runner's
# in lib/, and each plugin's in plugins/<id>/ beside its libraries. Run from the build's output, so
# no jar in lib/ is open while it is written.
rm -rf "${here:?}/plugins"
set --
for p in $plugins; do set -- "$@" "plugins/$p"; done
run "$java" -cp "$target/jk-pack-host.jar" cc.jumpkick.pack.PluginBundles "$here" "$model" "$@"
run "$java" -cp "$here/lib/*" cc.jumpkick.pack.PackHostMain --describe > "$here/describe.json.tmp"
mv "$here/describe.json.tmp" "$here/describe.json"
# The licences of every jar laid down above, for the release archives (internal/release/dist):
# fails on a jar whose licence it cannot name (packs/java/licenses.toml).
(cd "$here" && go run ./cmd/jk-pack-notices)
echo "assemble.sh: $(find "$here/lib" -name '*.jar' | wc -l | tr -d ' ') jars in $here/lib and describe.json written"
