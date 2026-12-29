// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.TomlFile;
import cc.jumpkick.config.WorkspaceLocator;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Layout;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * Canonical module input roots.
 *
 * <p><b>SIMPLE (Mill-shaped — no {@code src/main/{java,kotlin,scala,groovy,resources}} dir):</b>
 *
 * <ul>
 * <li>main sources {@code src/}
 * <li>main resources {@code resources/}
 * <li>default tests {@code test/src/}
 * <li>default test resources {@code test/resources/}
 * <li>named suite {@code <name>/src/}, resources {@code <name>/resources/}
 * </ul>
 *
 * <p><b>TRADITIONAL (Maven import):</b> {@code src/main/{java,kotlin,groovy,resources}},
 * {@code src/test/…}, {@code src/<suite>/{java,kotlin,scala,groovy,resources}}.
 *
 * <p>Language is by file extension inside each source dir. Outputs remain under {@code target/}.
 * Flat-siblings ({@code test/} as source root, top-level {@code test-resources/}, {@code
 * integration-resources/}) are <b>not</b> recognized.
 */
public final class ModuleLayout {

    public enum Kind {
        SOURCE,
        RESOURCE,
        TEST,
        TEST_RESOURCE
    }

    /** Relative path under the module dir. */
    public record Root(String relative, Kind kind) {}

    private ModuleLayout() {}

    /**
     * Compact/SIMPLE layout. Honors an explicit {@code layout =} in {@code jk.toml} when present; a
     * workspace member that omits the key inherits the workspace root's {@code layout} (mirroring the
     * resolved project's inheritance, so raw-scan call sites don't disagree with compile);
     * otherwise probes the tree.
     */
    public static boolean isCompact(Path moduleDir) {
        Boolean local = explicitLayout(moduleDir);
        if (local != null) return local;
        try {
            Optional<Path> root = WorkspaceLocator.findRoot(moduleDir);
            if (root.isPresent() && !root.get().equals(moduleDir)) {
                Boolean inherited = explicitLayout(root.get());
                if (inherited != null) return inherited;
            }
        } catch (IOException ignored) {
            // not in a workspace / unreadable root — fall through to the tree probe
        }
        return !SourceLayout.looksTraditional(moduleDir);
    }

    private static final String LAYOUT_KEY = JavaTable.key("layout");

    /**
     * The explicit {@code layout} choice for a module dir: {@code TRUE} = simple, {@code FALSE} =
     * traditional, {@code null} = no key or an unrecognized value (let the tree decide).
     */
    private static @Nullable Boolean explicitLayout(Path dir) {
        String layout = TomlFile.read(ManifestPaths.manifestIn(dir)).get(LAYOUT_KEY);
        if (layout == null || layout.isBlank()) return null;
        try {
            return switch (Layout.parse(layout)) {
                case SIMPLE -> Boolean.TRUE;
                case TRADITIONAL -> Boolean.FALSE;
                case AUTO -> null;
            };
        } catch (IllegalArgumentException e) {
            return null;
        }
    }

    /**
     * Main Scala source roots. SIMPLE shares {@code src/} by extension; TRADITIONAL is
     * {@code src/main/scala} plus {@code src/main/java} (stray {@code .scala} under the Java
     * root compiles too, mirroring Kotlin and Groovy).
     */
    public static List<Path> mainScalaRoots(Path moduleDir, boolean compact) {
        if (compact) return List.of(moduleDir.resolve("src"));
        return List.of(moduleDir.resolve("src/main/scala"), moduleDir.resolve("src/main/java"));
    }

    /**
     * Every main source root, one per language: SIMPLE's {@code src/}, or TRADITIONAL's {@code
     * src/main/java}, {@code kotlin}, {@code groovy} and {@code scala} (may not exist).
     */
    public static List<Path> mainSourceRoots(Path moduleDir, boolean compact) {
        if (compact) return List.of(moduleDir.resolve("src"));
        return List.of(
                moduleDir.resolve("src/main/java"),
                moduleDir.resolve("src/main/kotlin"),
                moduleDir.resolve("src/main/groovy"),
                moduleDir.resolve("src/main/scala"));
    }

    /**
     * The language directories of a source set (of {@code src/main}, a suite's, the fixtures') whose
     * {@code .java} files javac compiles: Java's own, and Groovy's and Scala's, where both Gradle
     * and Maven compile Java jointly with the language it lies beside. Not Kotlin's: Gradle leaves the
     * Java under {@code src/main/kotlin} out, and Maven compiles it only in a project that makes
     * that folder a source directory, as {@code [java.build] extra-src} does here.
     */
    public static final List<String> JAVA_DIRS = List.of("java", "groovy", "scala");

    /**
     * The main roots whose {@code .java} files are compiled, module-relative: SIMPLE's {@code src},
     * or TRADITIONAL's {@link #JAVA_DIRS}, Java's own first.
     */
    public static List<String> mainJavaRoots(boolean compact) {
        return compact
                ? List.of("src")
                : JAVA_DIRS.stream().map(d -> "src/main/" + d).toList();
    }

    /** Main resources directory (SIMPLE: {@code resources/}; TRADITIONAL: {@code src/main/resources}). */
    public static Path mainResourcesDir(Path moduleDir, boolean compact) {
        return compact ? moduleDir.resolve("resources") : moduleDir.resolve("src/main/resources");
    }

    /**
     * Test-resource root for a suite Mill-like).
     *
     * <ul>
     * <li>SIMPLE default: {@code test/resources/}
     * <li>SIMPLE named {@code integration}: {@code integration/resources/}
     * <li>TRADITIONAL default: {@code src/test/resources}
     * <li>TRADITIONAL named: {@code src/<name>/resources}
     * </ul>
     */
    public static Path suiteResourcesDir(Path moduleDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? TestSuites.DEFAULT : suite;
        if (compact) {
            if (TestSuites.DEFAULT.equals(s)) return moduleDir.resolve("test").resolve("resources");
            return moduleDir.resolve(s).resolve("resources");
        }
        if (TestSuites.DEFAULT.equals(s)) return moduleDir.resolve("src/test/resources");
        return moduleDir.resolve("src").resolve(s).resolve("resources");
    }

    /**
     * On-disk roots only — no plugin-schema parse. CLI IDE generators use this so
     * {@code PluginDescriptor} stays off the native reachability set.
     */
    public static List<Root> diskRoots(Path moduleDir) {
        boolean compact = isCompact(moduleDir);
        LinkedHashSet<String> seen = new LinkedHashSet<>();
        List<Root> out = new ArrayList<>();

        if (compact) {
            addIfDir(out, seen, moduleDir, "src", Kind.SOURCE);
            addIfDir(out, seen, moduleDir, "resources", Kind.RESOURCE);
        } else {
            addIfDir(out, seen, moduleDir, "src/main/java", Kind.SOURCE);
            addIfDir(out, seen, moduleDir, "src/main/kotlin", Kind.SOURCE);
            addIfDir(out, seen, moduleDir, "src/main/groovy", Kind.SOURCE);
            addIfDir(out, seen, moduleDir, "src/main/scala", Kind.SOURCE);
            addIfDir(out, seen, moduleDir, "src/main/resources", Kind.RESOURCE);
            addIfDir(out, seen, moduleDir, BuildBlock.DEFAULT_FIXTURES, Kind.TEST);
            addIfDir(out, seen, moduleDir, "src/fixtures/kotlin", Kind.TEST);
            addIfDir(out, seen, moduleDir, "src/fixtures/groovy", Kind.TEST);
            addIfDir(out, seen, moduleDir, "src/fixtures/scala", Kind.TEST);
            addIfDir(out, seen, moduleDir, "src/fixtures/resources", Kind.TEST_RESOURCE);
        }
        appendSuiteRoots(moduleDir, compact, seen, out);
        return List.copyOf(out);
    }

    /** On-disk roots including suites. Plugin-contributed roots: {@link ModuleLayoutPlugins}. */
    public static List<Root> roots(Path moduleDir) {
        return diskRoots(moduleDir);
    }

    private static void appendSuiteRoots(Path moduleDir, boolean compact, LinkedHashSet<String> seen, List<Root> out) {
        List<String> suites = TestSuites.discover(moduleDir, compact);
        if (!suites.contains(TestSuites.DEFAULT) && hasDefaultSuiteDir(moduleDir, compact)) {
            List<String> withDefault = new ArrayList<>();
            withDefault.add(TestSuites.DEFAULT);
            withDefault.addAll(suites);
            suites = withDefault;
        }
        LinkedHashSet<String> suiteNames = new LinkedHashSet<>(suites);
        suiteNames.add(TestSuites.DEFAULT);
        for (String suite : suiteNames) {
            for (Path root : TestSuites.javaRoots(moduleDir, compact, suite)) {
                addAbs(out, seen, moduleDir, root, Kind.TEST);
            }
            for (Path root : TestSuites.kotlinRoots(moduleDir, compact, suite)) {
                addAbs(out, seen, moduleDir, root, Kind.TEST);
            }
            for (Path root : TestSuites.groovyRoots(moduleDir, compact, suite)) {
                addAbs(out, seen, moduleDir, root, Kind.TEST);
            }
            for (Path root : TestSuites.scalaRoots(moduleDir, compact, suite)) {
                addAbs(out, seen, moduleDir, root, Kind.TEST);
            }
            addAbs(out, seen, moduleDir, suiteResourcesDir(moduleDir, compact, suite), Kind.TEST_RESOURCE);
        }
    }

    /**
     * The directories every source and resource of the module lies under in its layout, whether
     * they are there or not: one a build keys on absent is seen once it appears. In the simple
     * layout a suite of its own is one only while its directory holds sources.
     */
    public static List<Path> fingerprintDirs(Path moduleDir) {
        LinkedHashSet<String> dirs = new LinkedHashSet<>(List.of("src"));
        if (isCompact(moduleDir)) {
            dirs.add("resources");
            dirs.add(TestSuites.DEFAULT);
            dirs.addAll(TestSuites.discover(moduleDir, true));
        }
        return dirs.stream()
                .map(d -> moduleDir.resolve(d).toAbsolutePath().normalize())
                .toList();
    }

    private static boolean hasDefaultSuiteDir(Path moduleDir, boolean compact) {
        for (Path r : TestSuites.javaRoots(moduleDir, compact, TestSuites.DEFAULT)) {
            if (Files.isDirectory(r)) return true;
        }
        for (Path r : TestSuites.kotlinRoots(moduleDir, compact, TestSuites.DEFAULT)) {
            if (Files.isDirectory(r)) return true;
        }
        for (Path r : TestSuites.groovyRoots(moduleDir, compact, TestSuites.DEFAULT)) {
            if (Files.isDirectory(r)) return true;
        }
        for (Path r : TestSuites.scalaRoots(moduleDir, compact, TestSuites.DEFAULT)) {
            if (Files.isDirectory(r)) return true;
        }
        return false;
    }

    private static void addIfDir(List<Root> out, LinkedHashSet<String> seen, Path moduleDir, String rel, Kind kind) {
        if (!Files.isDirectory(moduleDir.resolve(rel))) return;
        if (!seen.add(rel)) return;
        out.add(new Root(rel, kind));
    }

    private static void addAbs(List<Root> out, LinkedHashSet<String> seen, Path moduleDir, Path abs, Kind kind) {
        if (!Files.isDirectory(abs)) return;
        Path relPath = moduleDir
                .toAbsolutePath()
                .normalize()
                .relativize(abs.toAbsolutePath().normalize());
        if (relPath.startsWith("..")) return;
        String rel = relPath.toString().replace('\\', '/');
        if (rel.isEmpty() || !seen.add(rel)) return;
        out.add(new Root(rel, kind));
    }
}
