// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.Locale;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * Maven packaging type → published file extension.
 *
 * <p>A packaging type is not an extension. Maven publishes {@code test-jar} packaging as
 * {@code artifact-version-tests.jar}, and {@code bundle} / {@code maven-plugin} / {@code ejb} as
 * plain jars. Treating the type as the extension asks a repository for a file that was never
 * published — the fetch 404s and the dependency silently drops off the classpath.
 *
 * <p>Types not listed here are their own extension ({@code jar}, {@code war}, {@code aar},
 * {@code pom}, {@code zip}, …), which is the common case.
 */
public final class MavenPackaging {

    /** Packaging types whose published file is something other than the type name. */
    private static final Map<String, String> EXTENSIONS = Map.ofEntries(
            Map.entry("test-jar", "jar"),
            Map.entry("bundle", "jar"),
            Map.entry("maven-plugin", "jar"),
            Map.entry("ejb", "jar"),
            Map.entry("ejb-client", "jar"),
            Map.entry("java-source", "jar"),
            Map.entry("javadoc", "jar"),
            Map.entry("gwt-lib", "jar"),
            Map.entry("eclipse-plugin", "jar"),
            Map.entry("orbit", "jar"),
            Map.entry("hk2-jar", "jar"),
            Map.entry("jdk-module", "jar"));

    /** The classifier Maven publishes a type under. */
    private static final Map<String, String> CLASSIFIERS =
            Map.of("test-jar", "tests", "ejb-client", "client", "java-source", "sources", "javadoc", "javadoc");

    private MavenPackaging() {}

    /** The classifier a packaging type stands for, a dependency on it naming none; empty for the others. */
    public static String classifierOf(@Nullable String type) {
        return type == null ? "" : CLASSIFIERS.getOrDefault(type.trim().toLowerCase(Locale.ROOT), "");
    }

    /** File extension for a packaging type; {@code jar} when the type is absent. */
    public static String extensionOf(@Nullable String type) {
        if (type == null || type.isBlank()) return "jar";
        String key = type.trim().toLowerCase(Locale.ROOT);
        return EXTENSIONS.getOrDefault(key, key);
    }
}
