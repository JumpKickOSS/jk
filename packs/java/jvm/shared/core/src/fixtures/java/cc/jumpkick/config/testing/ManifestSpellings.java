// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config.testing;

/**
 * One manifest in every way TOML can spell it. A reader of single keys must answer for each as it
 * does for the others, and as the model does.
 */
public enum ManifestSpellings {
    HEADERS("""
            name = "app"
            version = "1.0"
            description = "a { b ] # c"

            [java]
            version = 25
            layout = "traditional"
            group = "g"

            [java.jdk]
            vendor = "graalvm"
            version = "25"
            required = true

            [java.build]
            logic = "lg"
            extra-src = ["x"]

            [java.native]
            main = "g.Main"

            [java.cache]
            jdk-match = "build"

            [java.node]
            version = "24"
            dir = "ui"

            [test]
            guard-suites = ["it"]
            """),
    DOTTED("""
            name = "app"
            version = "1.0"
            description = "a { b ] # c"
            java.version = 25
            java.layout = "traditional"
            java.group = "g"
            java.jdk.vendor = "graalvm"
            java.jdk.version = "25"
            java.jdk.required = true
            java.build.logic = "lg"
            java.build.extra-src = ["x"]
            java.native.main = "g.Main"
            java.cache.jdk-match = "build"
            java.node.version = "24"
            java.node.dir = "ui"
            test.guard-suites = ["it"]
            """),
    INLINE("""
            name = "app"
            version = "1.0"
            description = "a { b ] # c"
            test = { guard-suites = ["it"] }

            [java]
            version = 25
            layout = "traditional"
            group = "g"
            jdk = { vendor = "graalvm", version = "25", required = true } # { pinned }
            build = { logic = "lg", extra-src = ["x"] }
            native = { main = "g.Main" }
            cache = { jdk-match = "build" }
            node = { version = "24", dir = "ui" }
            """),
    NESTED_INLINE("""
            name = "app"
            version = "1.0"
            description = "a { b ] # c"
            java = { version = 25, layout = "traditional", group = "g", \\
            jdk = { vendor = "graalvm", version = "25", required = true }, \\
            build = { extra-src = ["x"], logic = "lg" }, native = { main = "g.Main" }, \\
            cache = { jdk-match = "build" }, node = { version = "24", dir = "ui" } }
            test = { guard-suites = [
              "it", # not "unit" ]
            ] }
            """.replace(" \\\n", " ")),
    QUOTED("""
            "name" = 'app'
            'version' = "1.0"
            description = '''a { b ] # c'''

            ["java"]
            version = 25
            'layout' = 'traditional'
            "group" = "g"
            "jdk" = { "vendor" = 'graalvm', 'version' = "25", required = true }

            [java."build"]
            "logic" = 'lg'
            extra-src = ['x']

            ['java'.native]
            "main" = "g.Main"

            [ java . "cache" ]
            "jdk-match" = "build"

            [java.'node']
            version = \"""24\"""
            dir = "ui"

            ["test"]
            "guard-suites" = ["it"]
            """);

    private final String toml;

    ManifestSpellings(String toml) {
        this.toml = toml;
    }

    /** The manifest's text. */
    public String toml() {
        return toml;
    }
}
