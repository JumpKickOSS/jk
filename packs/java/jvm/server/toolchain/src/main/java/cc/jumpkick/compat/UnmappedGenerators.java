// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The row for a code generator of the build that no import rule maps. The module's compile fails
 * without what it writes, with errors that name neither the generator nor the way out, so the
 * import says both.
 */
public final class UnmappedGenerators {

    /** The jk table for what a Gradle plugin generates, by the package of the plugin's tasks. */
    private static final Map<String, String> TABLES = Map.of(
            "com.google.protobuf.gradle.", "protobuf",
            "org.gradle.api.plugins.antlr.", "antlr",
            "org.openapitools.generator.gradle.", "openapi",
            "nu.studer.gradle.jooq.", "jooq",
            "org.jooq.codegen.gradle.", "jooq");

    private UnmappedGenerators() {}

    /**
     * That {@code who}, one of the build's generators or {@code several}, writes sources for the main
     * compile, or with {@code tests} for the tests', and what to do: configure {@code table}, or where
     * jk has none, name the generator's own tool.
     */
    public static String row(String who, boolean several, boolean tests, @Nullable String table) {
        return who + (several ? " generate" : " generates") + " sources that "
                + (tests ? "the tests" : "the main classes")
                + " need to compile, and jk does not import " + (several ? "them" : "it")
                + ": jk build fails until you "
                + (table != null
                        ? "configure [java." + table + "] in jk.toml"
                        : "name the generator's command-line tool in a [java.generate.<name>] table"
                                + " (docs/user/java/plugins.md)")
                + " or keep the generated sources in the tree";
    }

    /** The name of the jk table that does what a Gradle task of class {@code type} does; null when none does. */
    public static @Nullable String tableFor(String type) {
        for (Map.Entry<String, String> e : TABLES.entrySet()) if (type.startsWith(e.getKey())) return e.getValue();
        return null;
    }
}
