// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.config.FormatStyles;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.tool.ToolResolver;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * {@code jk format} plan: collect sources ({@link FormatSources}), resolve formatter jars, write
 * the spec {@code jk-formatter} reads.
 */
public final class FormatPlans {

    private FormatPlans() {}

    // jk-pinned formatter impl versions (resolved via jk; the plugin uses these).
    public static final String PALANTIR_VERSION = "2.80.0";
    // Spotless refuses google-java-format below 1.30.0 on JDK 25 (its jvm-version check).
    public static final String GOOGLE_VERSION = "1.34.1";
    public static final String KTFMT_VERSION = "0.61";
    public static final int KOTLIN_MAX_WIDTH = 120; // match Palantir's 120-col
    // Spotless 4.6.2's ScalaFmtStep.defaultVersion(); glue is compiled against this line.
    public static final String SCALAFMT_VERSION = "3.8.1";

    /**
     * The formatter's spec over every language it formats under {@code root}: Java, Kotlin (ktfmt),
     * Groovy and Scala (scalafmt), each style's jars resolved only for a language with files.
     * {@code exclusions} are the manifests', which the caller read.
     */
    public static Path formatSpec(
            ToolResolver resolver,
            Path cache,
            Path formatterJar,
            boolean check,
            FormatStyles.Resolved styles,
            Path root,
            FormatExclusions exclusions,
            Path dest)
            throws IOException, InterruptedException {
        FormatSources.CollectedSources s = FormatSources.collectSources(root, exclusions);
        List<Path> javaJars = List.of();
        List<Path> removeUnused = List.of();
        if (!s.javaFiles().isEmpty()) {
            javaJars = resolver.resolve(javaCoord(styles.java()), "java-format", "ignored")
                    .classpath();
            if (!styles.removeUnusedImports()) {
                removeUnused = List.of();
            } else if ("palantir".equals(styles.java())) {
                removeUnused = resolver.resolve(
                                Coordinate.of("com.google.googlejavaformat", "google-java-format", GOOGLE_VERSION),
                                "java-format-remove-unused",
                                "ignored")
                        .classpath();
            } else {
                removeUnused = javaJars;
            }
        }
        List<Path> kotlinJars = s.kotlinFiles().isEmpty()
                ? List.of()
                : resolver.resolve(Coordinate.of("com.facebook", "ktfmt", KTFMT_VERSION), "ktfmt", "ignored")
                        .classpath();
        List<Path> scalaJars = s.scalaFiles().isEmpty()
                ? List.of()
                : resolver.resolve(
                                Coordinate.of("org.scalameta", "scalafmt-core_2.13", SCALAFMT_VERSION),
                                "scalafmt",
                                "ignored")
                        .classpath();
        List<Path> all = new ArrayList<>(s.javaFiles());
        all.addAll(s.kotlinFiles());
        all.addAll(s.groovyFiles());
        all.addAll(s.scalaFiles());
        String key;
        try {
            key = new FormatKey(
                            styles.java(),
                            javaVersion(styles.java()),
                            styles.kotlin(),
                            KTFMT_VERSION,
                            KOTLIN_MAX_WIDTH,
                            styles.optimizeImports(),
                            styles.importOrder(),
                            styles.removeUnusedImports(),
                            GOOGLE_VERSION,
                            SCALAFMT_VERSION,
                            all,
                            formatterJar)
                    .digest();
        } catch (Exception e) {
            key = null;
        }
        return writeSpec(
                check,
                styles.java(),
                styles.kotlin(),
                s.javaFiles(),
                javaJars,
                removeUnused,
                s.kotlinFiles(),
                kotlinJars,
                s.groovyFiles(),
                s.scalaFiles(),
                scalaJars,
                styles.optimizeImports(),
                styles.importOrder(),
                styles.removeUnusedImports(),
                all,
                cache,
                key,
                false,
                dest);
    }

    /** How many files {@link #formatSpec} would format under {@code root}, every language together. */
    public static int formattable(Path root, FormatExclusions exclusions) throws IOException {
        return FormatSources.collectSources(root, exclusions).total();
    }

    private static Coordinate javaCoord(@Nullable String style) {
        return "palantir".equals(style)
                ? Coordinate.of("com.palantir.javaformat", "palantir-java-format", PALANTIR_VERSION)
                : Coordinate.of("com.google.googlejavaformat", "google-java-format", GOOGLE_VERSION);
    }

    private static String javaVersion(@Nullable String style) {
        return "palantir".equals(style) ? PALANTIR_VERSION : GOOGLE_VERSION;
    }

    // Package-private so FormatKeyTest can assert the worker is actually told the key.
    static Path writeSpec(
            boolean check,
            @Nullable String javaStyle,
            @Nullable String kotlinStyle,
            List<Path> javaFiles,
            List<Path> javaJars,
            List<Path> removeUnusedJars,
            List<Path> kotlinFiles,
            List<Path> kotlinJars,
            List<Path> groovyFiles,
            List<Path> scalaFiles,
            List<Path> scalaJars,
            boolean optimizeImports,
            boolean importOrder,
            boolean removeUnusedImports,
            List<Path> indexFiles,
            Path cacheDir,
            @Nullable String configKey,
            boolean redo,
            @Nullable Path dest)
            throws IOException {
        if (groovyFiles == null) groovyFiles = List.of();
        if (scalaFiles == null) scalaFiles = List.of();
        if (scalaJars == null) scalaJars = List.of();
        SpecWriter w = new SpecWriter()
                .op(PluginProtocol.OP_COMMAND, "format", "jk-formatter")
                .configBool("apply", !check);
        if (!javaFiles.isEmpty()) {
            w.configString("javaStyle", javaStyle)
                    .configString("javaVersion", javaVersion(javaStyle))
                    .configList("javaJars", absPaths(javaJars))
                    .configList("javaFiles", absPaths(javaFiles))
                    .configBool("importOrder", importOrder)
                    .configBool("removeUnusedImports", removeUnusedImports);
            // Distinct GJF classpath for removeUnusedImports when style is Palantir; empty when the
            // style jars already are GJF (plugin falls back to javaJars).
            if (removeUnusedImports
                    && removeUnusedJars != null
                    && !removeUnusedJars.isEmpty()
                    && !samePaths(javaJars, removeUnusedJars)) {
                w.configList("removeUnusedJars", absPaths(removeUnusedJars));
            }
        }
        if (!kotlinFiles.isEmpty()) {
            w.configString("kotlinStyle", kotlinStyle)
                    .configString("kotlinVersion", KTFMT_VERSION)
                    .configInt("kotlinMaxWidth", KOTLIN_MAX_WIDTH)
                    .configList("kotlinJars", absPaths(kotlinJars))
                    .configList("kotlinFiles", absPaths(kotlinFiles));
        }
        if (!groovyFiles.isEmpty()) {
            w.configList("groovyFiles", absPaths(groovyFiles));
        }
        if (!scalaFiles.isEmpty()) {
            w.configString("scalaVersion", SCALAFMT_VERSION)
                    .configList("scalaJars", absPaths(scalaJars))
                    .configList("scalaFiles", absPaths(scalaFiles));
        }
        if (optimizeImports
                && (indexFiles != null && !indexFiles.isEmpty()
                        || !javaFiles.isEmpty()
                        || !kotlinFiles.isEmpty()
                        || !groovyFiles.isEmpty()
                        || !scalaFiles.isEmpty())) {
            w.configBool("optimizeImports", true);
            if (indexFiles != null && !indexFiles.isEmpty()) {
                w.configList("indexFiles", absPaths(indexFiles));
            }
        }
        // The stamp store's root and its key. The worker derives neither: a second derivation of
        // "the formatter config" is what let kotlinMaxWidth and the GJF version go unkeyed.
        if (cacheDir != null && configKey != null) {
            w.configString("cacheDir", cacheDir.toAbsolutePath().toString());
            w.configString("configKey", configKey);
        }
        // A redo formats every file it was sent, settled stamps or not.
        if (redo) w.configBool("redo", true);
        Path spec = dest != null ? dest : Files.createTempFile("jk-format-", ".spec");
        if (dest != null && dest.getParent() != null) Files.createDirectories(dest.getParent());
        Files.write(spec, w.lines(), StandardCharsets.UTF_8);
        return spec;
    }

    private static List<String> absPaths(List<Path> paths) {
        return paths.stream().map(p -> p.toAbsolutePath().toString()).toList();
    }

    /** True when both lists contain the same absolute paths (order-insensitive). */
    private static boolean samePaths(List<Path> a, List<Path> b) {
        if (a == b) return true;
        if (a == null || b == null || a.size() != b.size()) return false;
        var left = new LinkedHashSet<String>();
        for (Path p : a) left.add(p.toAbsolutePath().toString());
        var right = new LinkedHashSet<String>();
        for (Path p : b) right.add(p.toAbsolutePath().toString());
        return left.equals(right);
    }
}
