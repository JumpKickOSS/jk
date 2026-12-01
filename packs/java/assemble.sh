#!/bin/sh
# Builds the Java pack host (module server/pack-host of the Java tree in jvm/), lays its runtime jars
# down in lib/ beside pack.json, where the host and worker launches find them as ${pack}/lib/*, and
# writes describe.json: the host's own pack/describe answer, which jkd reads before any host runs
# (claims, toolchain kinds, the JDK the host itself needs).
#
#   JK_PACK_HOST_TREE   the Java tree to build (default: jvm/ beside this script)
#   JK_PACK_NO_BUILD=1  copy what the tree last built without building
#   JK_PACK_PLUGINS     the jk plugins laid down in plugins/ (default: the ones the pack's plugin
#                       bridge carries, and jk's Kotlin and Groovy compilers); "none" lays down none
#   JAVA_HOME           the JDK (25 or later) that runs the host once to describe it; unset, the
#                       last JDK the build home's jk installed (JK_PACK_BUILD_HOME), else java
#                       on PATH
#   JK_PACK_BUILD_HOME  the documented way to build: a directory (under /var/tmp, say) that
#                       build-home.sh makes once: the released Java jk that jvm/.jk/ci pins,
#                       downloaded and checked against its pinned digests, with an empty store and
#                       Maven repository (or seeded: build-home.sh); every jk and java run below
#                       gets that home, a private HOME, user.home and GRADLE_USER_HOME, and its
#                       engine is stopped at the end
#   JK_HOME             without JK_PACK_BUILD_HOME, the jk home an installed jk builds with:
#                       required, so an agent's build never lands in the owner's ~/.jk by default;
#                       JK_PACK_OWNER_HOME=1 builds with the default home on purpose
set -eu
# On Windows (Git for Windows' sh) the C:/... form: java.exe reads -cp "$here/lib/*" as given.
case "$(uname -s)" in
MINGW*|MSYS*|CYGWIN*) here=$(cd "$(dirname "$0")" && pwd -W) ;;
*) here=$(cd "$(dirname "$0")" && pwd) ;;
esac
# run: a jk or java command under the private build home, when there is one.
if [ -n "${JK_PACK_BUILD_HOME:-}" ]; then
    buildenv=$("$here/build-home.sh" "$JK_PACK_BUILD_HOME")
    trap '"$here/build-home.sh" "$JK_PACK_BUILD_HOME" --stop' EXIT
    jkbin=$(printf '%s\n' "$buildenv" | sed -n 's/^JK_HOME=//p')/bin/jk
    run() { env $buildenv "$@"; }
else
    jkbin=jk
    run() { "$@"; }
fi
tree=${JK_PACK_HOST_TREE:-$here/jvm}
target="$tree/server/pack-host/target"
plugins=${JK_PACK_PLUGINS:-protobuf antlr avro openapi jooq jaxb json-schema asyncapi generator localizer taglib spring-boot micronaut quarkus hibernate javafx grails intellij lint minified image-builder kotlin-compiler groovy-compiler}
[ "$plugins" = none ] && plugins=
if [ "${JK_PACK_NO_BUILD:-}" != 1 ]; then
    if [ -z "${JK_PACK_BUILD_HOME:-}" ] && [ -z "${JK_HOME:-}" ] && [ "${JK_PACK_OWNER_HOME:-}" != 1 ]; then
        echo "assemble.sh: set JK_PACK_BUILD_HOME=/var/tmp/<dir> (or JK_HOME and JK_STORE_DIR, JK_M2_LOCAL, JK_HTTP_PORT) to a private jk home to build with, or JK_PACK_OWNER_HOME=1 to build with the default one" >&2
        exit 2
    fi
    (cd "$tree" && run "$jkbin" build -m server/pack-host -S)
    # jk's plugin workers, which the pack's plugin bridge forks (server/pack-host Plugins).
    if [ -n "$plugins" ]; then
        set --
        for p in $plugins; do set -- "$@" -m "plugins/$p"; done
        (cd "$tree" && run "$jkbin" build -S "$@")
    fi
fi
if [ ! -f "$target/jk-pack-host.jar" ] || [ ! -d "$target/lib" ]; then
    echo "assemble.sh: $target has no jk-pack-host.jar and lib/; build server/pack-host first" >&2
    exit 1
fi
rm -rf "$here/lib"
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
# The pack's own manifest rewriter (Go): the host runs it on every jk.toml that jk's template and
# import code writes in jk's flat format (bin/, beside lib/).
rm -rf "$here/bin"
mkdir -p "$here/bin"
(cd "$here" && go build -o "$here/bin/jk-manifest-rewrite$(go env GOEXE)" ./cmd/jk-manifest-rewrite)
if [ -z "${JAVA_HOME:-}" ] && [ -n "${JK_PACK_BUILD_HOME:-}" ]; then
    # The JDK the build home's jk installed for the build (jvm/jk.toml asks for 25).
    for j in "$JK_PACK_BUILD_HOME"/jdks/*/bin/java "$JK_PACK_BUILD_HOME"/jdks/*/Contents/Home/bin/java; do
        [ -x "$j" ] && JAVA_HOME=${j%/bin/java}
    done
fi
java=${JAVA_HOME:+$JAVA_HOME/bin/}java
# Each plugin's jar and its runtime closure in plugins/<id>/ (PluginBundles walks the POM jk wrote
# beside the jar, through the jk store the build used).
rm -rf "$here/plugins"
if [ -n "$plugins" ]; then
    set --
    for p in $plugins; do
        jar=$(ls "$tree/plugins/$p/target/jk-$p-"*.jar 2>/dev/null | grep -v -- '-sources.jar$' | head -1)
        if [ -z "$jar" ]; then
            echo "assemble.sh: $tree/plugins/$p has no built jar; build it first" >&2
            exit 1
        fi
        set -- "$@" "$jar"
    done
    run "$java" -cp "$here/lib/*" cc.jumpkick.pack.PluginBundles "$here/plugins" "$@"
fi
run "$java" -cp "$here/lib/*" cc.jumpkick.pack.PackHostMain --describe > "$here/describe.json.tmp"
mv "$here/describe.json.tmp" "$here/describe.json"
# The licences of every jar laid down above, for the release archives (internal/release/dist):
# fails on a jar whose licence it cannot name (packs/java/licenses.toml).
(cd "$here" && go run ./cmd/jk-pack-notices)
echo "assemble.sh: $(ls "$here/lib" | wc -l | tr -d ' ') jars in $here/lib, bin/jk-manifest-rewrite and describe.json written"
