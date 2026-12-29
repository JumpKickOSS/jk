#!/bin/sh
# Puts the packages the Java tests' fixtures use (javatest.FixturePackages: commons-lang3, JUnit
# Jupiter and its launcher, Lombok, their parents and BOMs, jspecify 1.0.0 and the 1.0.1 the
# plugin SDK's jk-host names), JUnit 4.13.2 with its Hamcrest and the Vintage engine (the JUnit 4
# fixtures' packages, runnerview_test.go's junit4Packages), Groovy 6.0.0 (the Groovy fixtures' one
# dependency, which also compiles them), ANTLR 4.13.2 (plugins_test.go's antlrPackages) and the
# closure of the Kotlin 2.4.21 compiler the Kotlin fixtures build with into a build home's store,
# by having its pinned jk build a one-class Java project and a one-file Kotlin project that
# declare them. Also Spring Boot 4.1.2 by a one-class project of its own: what javatest.BootPackages
# names (the framework, its loader and jarmode tools, devtools, the JUnit its BOM pins), and the
# annotation processors of e2e/testdata/javaprocessors by that workspace itself, its Lombok overlay
# laid over it (javatest.ProcessorPackages). Then
# prints the variables a `go test ./e2e ./packs/java/...` takes them from (one VAR=value per
# line). The tests copy what they need out of that store into private ones and never hand it to a
# child process (packs/java/javatest). Without it, on a machine with no ~/.m2 and no jk store,
# every Java test skips naming what is missing, and the Kotlin ones fail offline.
#
# With --templates it also seeds what the shipped templates resolve with their default answers
# (TestJavaNewEveryTemplate offline): every template of the Java pack's engine that is a language's
# own (packs/java/jvm/server/engine/templates/jk-g8/<language>/<name>.g8: no framework, no Node
# member), except java/plugin, whose plugin SDK pin is the release's own version, which only the
# release publishes. The list is read from that tree, and each is made with this tree's jk new and
# put through jk test, jk build and jk guard by this tree's jk (and the daemon it spawns) with the assembled pack
# (packs/java/lib) and the network, as the test does offline (with [format] enforce off), into the
# same store and Maven repository: what the templates resolve is what this tree's resolver asks
# for, so neither a template's edit nor a resolver change can outrun the seed. It is done again
# whenever packs/java differs from what the last pass seeded (its git tree, and any uncommitted
# change under it), so a cached build home is re-seeded when it must be. It needs go and the
# assembled pack; a template that fails here is said on stderr and still listed, so the test fails
# on it rather than skipping it. It prints one more variable, JK_E2E_TEMPLATES_SEEDED: the file
# listing the templates seeded, by which the test tells a seeded store (a template's missing
# package is a failure naming it and this script) from a developer's own (a skip).
#
#   test-seed.sh <build home> [--templates]  the JK_PACK_BUILD_HOME assemble.sh built with (made if absent)
#
#   env $(packs/java/test-seed.sh /var/tmp/jk-pack-build --templates) go test ./e2e ./packs/java/...
#
# Kept in a parameter first, zsh passes it whole (it does not split an unquoted parameter): write
# env ${=seed} there. The tests refuse a JK_HOME holding a line break rather than seed from ~/.jk.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
dir=${1:?usage: test-seed.sh <build home> [--templates]}
templates=${2:-}
case "$templates" in ""|--templates) ;; *) echo "usage: test-seed.sh <build home> [--templates]" >&2; exit 2 ;; esac
buildenv=$("$here/build-home.sh" "$dir")
dir=$(cd "$dir" && pwd)
# In the jk home, which build-home.sh empties with the store when the pin moves.
seeded=$dir/jkhome/.test-seeded-10
if [ ! -f "$seeded" ]; then
    p=$dir/tmp/test-seed
    rm -rf "$p"
    mkdir -p "$p/src/main/java/fx" "$p/src/test/java/fx"
    cat > "$p/jk.toml" <<'EOF'
name = "fixtures"
version = "0.1.0"

[java]
group = "build.jumpkick.fixtures"
version = 25

[java.dependencies]
commons-lang3 = "3.21.0"
jspecify = { group = "org.jspecify", version = "1.0.0" }
groovy = { group = "org.apache.groovy", version = "6.0.0" }

[java.provided-dependencies]
antlr4 = { group = "org.antlr", version = "4.13.2" }
lombok = "1.18.48"

[java.processor-dependencies]
lombok = "1.18.48"

[java.test-dependencies]
junit = { group = "junit", version = "4.13.2" }
junit-jupiter = "6.1.3"
junit-platform-launcher = { group = "org.junit.platform", version = "6.1.3" }
EOF
    printf 'package fx;\n\npublic class A {\n    public static String s() {\n        return org.apache.commons.lang3.StringUtils.upperCase("a");\n    }\n}\n' > "$p/src/main/java/fx/A.java"
    printf 'package fx;\n\nclass ATest {\n    @org.junit.jupiter.api.Test\n    void t() {\n        org.junit.jupiter.api.Assertions.assertEquals("A", A.s());\n    }\n}\n' > "$p/src/test/java/fx/ATest.java"
    k=$dir/tmp/test-seed-kotlin
    rm -rf "$k"
    mkdir -p "$k/src/main/kotlin/fx" "$k/src/test/kotlin/fx"
    cat > "$k/jk.toml" <<'EOF'
name = "fixtures-kotlin"
version = "0.1.0"

[java]
group = "build.jumpkick.fixtures"
version = 25
kotlin = "2.4.21"

[java.dependencies]
jspecify = { group = "org.jspecify", version = "1.0.1" }

[java.test-dependencies]
junit-jupiter = "6.1.3"
EOF
    printf 'package fx\n\nfun k(): String = "k"\n' > "$k/src/main/kotlin/fx/K.kt"
    printf 'package fx\n\nimport org.junit.jupiter.api.Assertions.assertEquals\nimport org.junit.jupiter.api.Test\n\nclass KTest {\n    @Test\n    fun t() = assertEquals("k", k())\n}\n' > "$k/src/test/kotlin/fx/KTest.kt"
    b=$dir/tmp/test-seed-boot
    rm -rf "$b"
    mkdir -p "$b/src/main/java/fx" "$b/src/test/java/fx"
    # The packager's tools as provided dependencies: their POMs are fetched beside their jars.
    cat > "$b/jk.toml" <<'EOF'
name = "fixtures-boot"
version = "0.1.0"

[java]
group = "build.jumpkick.fixtures"
version = 25

[java.application]
main = "fx.App"

[java.spring-boot]
version = "4.1.2"

[java.dependencies]
commons-lang3 = { group = "org.apache.commons" }
spring-boot = { group = "org.springframework.boot" }
spring-boot-devtools = { group = "org.springframework.boot" }

[java.provided-dependencies]
spring-boot-loader = { group = "org.springframework.boot" }
spring-boot-jarmode-tools = { group = "org.springframework.boot" }

[java.test-dependencies]
junit-jupiter = { group = "org.junit.jupiter" }
junit-platform-launcher = { group = "org.junit.platform" }
EOF
    printf 'package fx;\n\npublic class App {\n    public static void main(String[] args) {\n        org.springframework.boot.SpringApplication.run(App.class, args);\n    }\n}\n' > "$b/src/main/java/fx/App.java"
    printf 'package fx;\n\nclass AppTest {\n    @org.junit.jupiter.api.Test\n    void t() {}\n}\n' > "$b/src/test/java/fx/AppTest.java"
    trap '"$here/build-home.sh" "$dir" --stop' EXIT
    a=$dir/tmp/test-seed-processors
    rm -rf "$a"
    cp -R "$here/../../e2e/testdata/javaprocessors/members" "$a"
    cp -R "$here/../../e2e/testdata/javaprocessors/lombok/." "$a/"
    # The pinned release may not compile what this member is there to show.
    for t in Main Extra; do printf 'package doclinks;\n\npublic class %s {}\n' $t > "$a/doclinks/src/main/java/doclinks/$t.java"; done
    # A project without a lock is resolved, which keeps every POM and jar it reads in the store.
    for project in "$p" "$k" "$b" "$a"; do
        # shellcheck disable=SC2086
        (cd "$project" && env $buildenv "$dir/jkhome/bin/jk" build >&2)
    done
    : > "$seeded"
fi
printf 'JK_HOME=%s\nJK_STORE_DIR=%s\nJK_M2_LOCAL=%s\n' "$dir/jkhome" "$dir/jkhome/store" "$dir/m2/repository"
[ "$templates" = --templates ] || exit 0

# The templates' pass. Its marker is what packs/java was when it last ran.
root=$(cd "$here/../.." && pwd)
tdir=$here/jvm/server/engine/templates/jk-g8
list=$dir/test-seed-templates.txt
want=$( { git -C "$root" rev-parse HEAD:packs/java 2>/dev/null || date +%s; git -C "$root" status --porcelain -- packs/java 2>/dev/null; git -C "$root" diff HEAD -- packs/java 2>/dev/null; } | cksum | tr -d ' ')
ids=
for t in "$tdir"/*/*.g8; do
    [ -f "$t/.jk-template.toml" ] || continue
    lang=$(basename "$(dirname "$t")")
    name=$(basename "$t" .g8)
    [ "$lang/$name" = java/plugin ] && continue
    [ -n "$(find "$t" -name package.json)" ] && continue
    ids="$ids $lang/$name"
done
if [ -f "$list" ] && [ "$(sed -n 's/^# marker //p' "$list")" = "$want" ]; then
    printf 'JK_E2E_TEMPLATES_SEEDED=%s\n' "$list"
    exit 0
fi
w=$dir/tmp/test-seed-templates
rm -rf "$w"
mkdir -p "$w/bin" "$w/user" "$w/projects"
failed=
bad() { failed="$failed $1"; echo "test-seed.sh: template $1: $2 (listed anyway: TestJavaNewEveryTemplate fails on it offline)" >&2; }
if ! command -v go >/dev/null 2>&1 || [ ! -f "$here/describe.json" ]; then
    for id in $ids; do bad "$id" "not seeded: the templates' pass needs go and the assembled pack (packs/java/assemble.sh)"; done
elif ! (cd "$root" && go build -o "$w/bin/" ./cmd/jk >&2); then
    for id in $ids; do bad "$id" "not seeded: this tree's jk did not build"; done
else
    # shellcheck disable=SC2086
    env $buildenv "$dir/jkhome/bin/jk" toolchain ensure jdk 25 >&2 # a download it makes is on its stdout
    # shellcheck disable=SC2086
    jdk=$(env $buildenv "$dir/jkhome/bin/jk" toolchain home jdk 25)
    # This tree's jk, as the e2e harness runs it: a private jk home and user home, the build home's
    # store and Maven repository, the assembled pack, no forge CLI, no user or system git config.
    tjk() {
        env -u JK_PACK_JAVA_OFFLINE HOME="$w/user" USERPROFILE="$w/user" JAVA_TOOL_OPTIONS="-Duser.home=$w/user" \
            XDG_CONFIG_HOME="$w/user/.config" XDG_CACHE_HOME="$w/user/.cache" XDG_DATA_HOME="$w/user/.local/share" XDG_STATE_HOME="$w/user/.local/state" \
            JK_HOME="$w/jkhome" JK_STORE_DIR="$dir/jkhome/store" JK_M2_LOCAL="$dir/m2/repository" \
            JK_PACKS="$root/packs" JK_FORGE_CLI=0 NO_COLOR=1 \
            GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null JAVA_HOME="$jdk" "$w/bin/jk" "$@"
    }
    trap '"$here/build-home.sh" "$dir" --stop >/dev/null 2>&1 || true; tjk daemon stop >/dev/null 2>&1 || true' EXIT
    for id in $ids; do
        name=t-$(printf '%s' "$id" | tr '/.' '--')
        p=$w/projects/$name
        if ! (cd "$w/projects" && tjk new -t "$id" -U com.acme "$name" >&2); then bad "$id" "jk new failed"; continue; fi
        # As the test runs it offline: the formatters' jars are not seeded.
        awk 'BEGIN{f=0} /^\[/{f=($0=="[format]")} f && /^enforce *= *true/{print "enforce = false"; next} {print}' "$p/jk.toml" > "$p/jk.toml.new" && mv "$p/jk.toml.new" "$p/jk.toml"
        for verb in test build guard; do
            if ! (cd "$p" && tjk "$verb" >&2); then bad "$id" "jk $verb failed with the network"; break; fi
        done
    done
    # This tree's jkd keeps every package file the templates' builds used in its own home's
    # package cache (by sha256), which the tests do not copy; they copy the store's records and the
    # Maven repository, and the pack takes a file from the Maven repository when its digest is the
    # record's. So each of those files is laid down there, at the path of the record naming it,
    # beside its POM.
    central=$dir/jkhome/store/repos/central
    find "$central" -name '*.jk' -type f | while IFS= read -r memo; do
        sha=$(sed -n 4p "$memo")
        [ ${#sha} -eq 64 ] || continue
        for src in "$w/jkhome/cache/packages/$(printf '%s' "$sha" | cut -c1-2)/$sha"/*; do
            [ -f "$src" ] || continue
            rel=$(dirname "${memo#"$central"/}")/$(basename "$src")
            dst=$dir/m2/repository/$rel
            [ -f "$dst" ] && continue
            mkdir -p "$(dirname "$dst")"
            cp --reflink=auto "$src" "$dst" 2>/dev/null || cp "$src" "$dst"
            # With the version's POM and module from the store, so the directory is a whole one
            # (a test seeds a package from the Maven repository when it holds the POM).
            for f in "$(dirname "$memo")"/*.pom "$(dirname "$memo")"/*.module; do
                if [ -f "$f" ] && [ ! -f "$(dirname "$dst")/$(basename "$f")" ]; then cp "$f" "$(dirname "$dst")/"; fi
            done
        done
    done
fi
{
    echo "# The templates packs/java/test-seed.sh --templates seeded into this build home's store."
    echo "# marker $want"
    for id in $ids; do echo "$id"; done
} > "$list"
[ -z "$failed" ] || echo "test-seed.sh: templates that did not pass with the network:$failed" >&2
printf 'JK_E2E_TEMPLATES_SEEDED=%s\n' "$list"
