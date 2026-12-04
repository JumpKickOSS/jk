#!/bin/sh
# Puts the packages the Java tests' fixtures use (javatest.FixturePackages: commons-lang3, JUnit
# Jupiter and its launcher, Lombok, their parents and BOMs, jspecify 1.0.0 and the 1.0.1 the plugin
# SDK's jk-host names), Groovy 6.0.0 (the Groovy fixtures'
# one dependency, which also compiles them) and the closure of the Kotlin 2.4.21
# compiler the Kotlin fixtures build with into a build home's store, by having its pinned Java jk
# build a one-class Java project and a one-file Kotlin project that declare them. Then prints the
# variables a `go test ./e2e ./packs/java/...` takes them from (one VAR=value per line). The tests
# copy what they need out of that store into private ones and never hand it to a child process
# (packs/java/javatest). Without it, on a machine with no ~/.m2 and no jk store, every Java test
# skips naming what is missing, and the Kotlin ones fail offline.
#
#   test-seed.sh <build home>       the JK_PACK_BUILD_HOME assemble.sh built with (made if absent)
#
#   env $(packs/java/test-seed.sh /var/tmp/jk-pack-build) go test ./e2e ./packs/java/...
set -eu
here=$(cd "$(dirname "$0")" && pwd)
dir=${1:?usage: test-seed.sh <build home>}
buildenv=$("$here/build-home.sh" "$dir")
dir=$(cd "$dir" && pwd)
if [ ! -f "$dir/.test-seeded-4" ]; then
    p=$dir/tmp/test-seed
    rm -rf "$p"
    mkdir -p "$p/src/main/java/fx" "$p/src/test/java/fx"
    cat > "$p/jk.toml" <<'EOF'
group = "build.jumpkick.fixtures"
name = "fixtures"
version = "0.1.0"
java = 25

[dependencies]
commons-lang3 = "3.21.0"
jspecify = { group = "org.jspecify", version = "1.0.0" }
groovy = { group = "org.apache.groovy", version = "6.0.0" }

[provided-dependencies]
lombok = "1.18.48"

[processor-dependencies]
lombok = "1.18.48"

[test-dependencies]
junit-jupiter = "6.1.3"
junit-platform-launcher = { group = "org.junit.platform", version = "6.1.3" }
EOF
    printf 'package fx;\n\npublic class A {\n    public static String s() {\n        return org.apache.commons.lang3.StringUtils.upperCase("a");\n    }\n}\n' > "$p/src/main/java/fx/A.java"
    printf 'package fx;\n\nclass ATest {\n    @org.junit.jupiter.api.Test\n    void t() {\n        org.junit.jupiter.api.Assertions.assertEquals("A", A.s());\n    }\n}\n' > "$p/src/test/java/fx/ATest.java"
    k=$dir/tmp/test-seed-kotlin
    rm -rf "$k"
    mkdir -p "$k/src/main/kotlin/fx" "$k/src/test/kotlin/fx"
    cat > "$k/jk.toml" <<'EOF'
group = "build.jumpkick.fixtures"
name = "fixtures-kotlin"
version = "0.1.0"
java = 25
kotlin = "2.4.21"

[dependencies]
jspecify = { group = "org.jspecify", version = "1.0.1" }

[test-dependencies]
junit-jupiter = "6.1.3"
EOF
    printf 'package fx\n\nfun k(): String = "k"\n' > "$k/src/main/kotlin/fx/K.kt"
    printf 'package fx\n\nimport org.junit.jupiter.api.Assertions.assertEquals\nimport org.junit.jupiter.api.Test\n\nclass KTest {\n    @Test\n    fun t() = assertEquals("k", k())\n}\n' > "$k/src/test/kotlin/fx/KTest.kt"
    trap '"$here/build-home.sh" "$dir" --stop' EXIT
    # shellcheck disable=SC2086
    (cd "$p" && env $buildenv "$dir/jkhome/bin/jk" build >&2)
    # shellcheck disable=SC2086
    (cd "$k" && env $buildenv "$dir/jkhome/bin/jk" build >&2)
    : > "$dir/.test-seeded-4"
fi
printf 'JK_HOME=%s\nJK_STORE_DIR=%s\nJK_M2_LOCAL=%s\n' "$dir/jkhome" "$dir/jkhome/store" "$dir/m2/repository"
