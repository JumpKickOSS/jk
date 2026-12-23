// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.config.TestSelection;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.config.WorkspaceScan;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.DeclaredSuite;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.function.Predicate;

/**
 * Mill-shaped test suite roots for a module.
 *
 * <p>Default suite is always {@code test}:
 *
 * <ul>
 * <li>Simple layout: {@code test/src/} (sources by extension)
 * <li>Traditional: {@code src/test/java} + {@code src/test/kotlin} + {@code src/test/groovy} + {@code src/test/scala}
 * </ul>
 *
 * <p>Additional suites are sibling module dirs (e.g. {@code integration}):
 *
 * <ul>
 * <li>Simple: {@code <name>/src/}
 * <li>Traditional: {@code src/<name>/java} + {@code src/<name>/kotlin}
 * </ul>
 *
 * <p>A suite is "present" when at least one {@code .java}/{@code .kt}/{@code .groovy}/{@code .scala}
 * file exists under its roots.
 */
public final class TestSuites {

    /** Canonical default suite name (maps to {@code test/src} or {@code src/test/…}). */
    public static final String DEFAULT = "test";

    /** Canonical integration suite — the extra rung {@code --guard} includes when it exists. */
    public static final String INTEGRATION = "integration";

    /** Default {@code --guard} suite list: unit plus integration (integration is optional). */
    public static final List<String> GUARD_SUITES = List.of(DEFAULT, INTEGRATION);

    /**
     * The guard suite: {@code src/guard/java} holds guard tests, which nothing in jk runs; {@code jk
     * guard} warns of the members that have some. Reserved,
     * like {@code fixtures}: discovery does not return it and a {@code --suite guard} is an error.
     */
    public static final String GUARD = "guard";

    /** Top-level names that are never treated as optional test suites in simple layout. */
    static final Set<String> SIMPLE_RESERVED = Set.of(
            "src",
            "test",
            "resources",
            BuildLayout.TARGET,
            "build",
            "docs",
            "doc",
            "out",
            "bin",
            "lib",
            "libs",
            "gradle",
            "node_modules",
            ".git",
            ".jk",
            ".idea",
            ".vscode");

    private TestSuites() {}

    /**
     * The test-fixtures source set, which is not a test suite: it has its own step ({@code
     * compile-test-fixtures}) and output, so discovery must not fold {@code src/fixtures/java} into
     * {@code compile-test}. Matched by directory name; {@code BuildBlock.DEFAULT_FIXTURES} is the
     * spelling {@code fixtures = true} stores.
     */
    static final String FIXTURES_DIR = "fixtures";

    /**
     * Suite names that exist on disk for this module (always includes {@link #DEFAULT} when that
     * suite has sources; always lists {@link #DEFAULT} first when present).
     */
    public static List<String> discover(Path projectDir, boolean compact) {
        return discover(projectDir, compact, Set.of());
    }

    /**
     * As {@link #discover(Path, boolean)}, where {@code known} are the suites the user or the
     * manifest names. In the simple layout any other sibling directory is only a candidate (a
     * database's data directory beside the sources): one that cannot be read is no suite.
     */
    private static List<String> discover(Path projectDir, boolean compact, Set<String> known) {
        LinkedHashSet<String> names = new LinkedHashSet<>();
        if (hasSources(
                javaRoots(projectDir, compact, DEFAULT),
                kotlinRoots(projectDir, compact, DEFAULT),
                groovyRoots(projectDir, compact, DEFAULT),
                scalaRoots(projectDir, compact, DEFAULT))) {
            names.add(DEFAULT);
        }
        if (compact) {
            simpleCandidates(projectDir).forEach(n -> {
                boolean suite = known.contains(n) || INTEGRATION.equals(n)
                        ? holdsSources(projectDir, true, n)
                        : showsSources(simpleSuiteSrc(projectDir, n));
                if (suite) names.add(n);
            });
        } else {
            InputTrees.childDirectoryNames(projectDir.resolve("src")).stream()
                    .filter(n -> !"main".equals(n) && !"test".equals(n))
                    .filter(n -> !FIXTURES_DIR.equals(n) && !GUARD.equals(n))
                    .filter(TestSuites::isSuiteName)
                    .sorted()
                    .forEach(n -> {
                        if (hasSources(
                                javaRoots(projectDir, false, n),
                                kotlinRoots(projectDir, false, n),
                                groovyRoots(projectDir, false, n),
                                scalaRoots(projectDir, false, n))) {
                            names.add(n);
                        }
                    });
            // Ensure default is first if present
            if (names.remove(DEFAULT)) {
                List<String> ordered = new ArrayList<>();
                ordered.add(DEFAULT);
                ordered.addAll(names);
                return List.copyOf(ordered);
            }
        }
        return List.copyOf(names);
    }

    /**
     * The sibling directories of a simple-layout module's {@code src} that are suites when they
     * hold sources under their own {@code src}, sorted. Under a workspace root a sibling the
     * workspace lists is a member, not a suite of the root.
     */
    public static List<String> simpleCandidates(Path projectDir) {
        Predicate<String> member = WorkspaceModules.members(projectDir);
        return InputTrees.childDirectoryNames(projectDir).stream()
                .filter(TestSuites::maySimpleSuite)
                .filter(n -> !member.test(n))
                .sorted()
                .toList();
    }

    /**
     * Whether {@code root}, which nobody named as a suite's, holds a source. One that cannot be
     * read holds none, unless a source shows in the part that can be: then it is a suite, and the
     * part that refused is an error.
     */
    private static boolean showsSources(Path root) {
        try {
            return hasSources(List.of(root));
        } catch (UnreadableDirectory refused) {
            if (PathUtil.anyReadableFile(root, TestSuites::isSource)) throw refused;
            return false;
        }
    }

    /**
     * The directories a run of {@code selected}, the suites {@code selection} resolves to, would
     * read as suites, were they not closed: {@code --all} takes every directory suite, and so does a
     * declared suite that claims tags. Those something names are no part of this: they are errors.
     */
    public static List<UnreadableDirectory> leftOut(
            TestSelection selection,
            Path projectDir,
            boolean compact,
            List<String> selected,
            Map<String, DeclaredSuite> declared) {
        if (!compact || !selection.allSuites() && !everySource(selected, declared)) return List.of();
        List<UnreadableDirectory> out = new ArrayList<>();
        for (String n : simpleCandidates(projectDir)) {
            try {
                hasSources(List.of(simpleSuiteSrc(projectDir, n)));
            } catch (UnreadableDirectory refused) {
                out.add(refused);
            }
        }
        return out;
    }

    /** Whether a suite of {@code selected} claims tests by tag, from every source the module has. */
    private static boolean everySource(List<String> selected, Map<String, DeclaredSuite> declared) {
        return selected.stream()
                .map(declared::get)
                .anyMatch(suite -> suite != null && !suite.tags().isEmpty());
    }

    private static boolean isSource(Path file) {
        String name = file.toString();
        return name.endsWith(".java") || name.endsWith(".kt") || name.endsWith(".groovy") || name.endsWith(".scala");
    }

    private static boolean maySimpleSuite(String name) {
        return !name.startsWith(".")
                && !SIMPLE_RESERVED.contains(name.toLowerCase(Locale.ROOT))
                && !FIXTURES_DIR.equals(name)
                && !GUARD.equals(name)
                && isSuiteName(name);
    }

    /** Whether {@code suite} has a Java, Kotlin, Groovy or Scala source under its roots. */
    public static boolean holdsSources(Path projectDir, boolean compact, String suite) {
        return hasSources(
                javaRoots(projectDir, compact, suite),
                kotlinRoots(projectDir, compact, suite),
                groovyRoots(projectDir, compact, suite),
                scalaRoots(projectDir, compact, suite));
    }

    /**
     * The suites a selection can name in this module: the directory suites {@link #discover} finds,
     * then each suite a {@code [test.suites.<name>]} table declares, in manifest order. A declared
     * suite is always present: it claims tests of the sources the module already has.
     */
    public static List<String> available(Path projectDir, boolean compact, Map<String, DeclaredSuite> declared) {
        return available(projectDir, compact, declared, List.of());
    }

    private static List<String> available(
            Path projectDir, boolean compact, Map<String, DeclaredSuite> declared, List<String> named) {
        List<String> found = discover(projectDir, compact, union(declared.keySet(), named));
        if (declared.isEmpty()) return found;
        LinkedHashSet<String> names = new LinkedHashSet<>(found);
        names.addAll(declared.keySet());
        return List.copyOf(names);
    }

    private static Set<String> union(Set<String> a, List<String> b) {
        Set<String> out = new LinkedHashSet<>(a);
        out.addAll(b);
        return out;
    }

    /**
     * {@code selection}'s suites in this module: the {@link #available} ones it names, every one
     * but the {@code explicit} declared suites under {@code --all}.
     */
    public static TestSelection.Resolved resolve(
            TestSelection selection, Path projectDir, boolean compact, Map<String, DeclaredSuite> declared) {
        Set<String> explicit = new LinkedHashSet<>();
        declared.forEach((name, suite) -> {
            if (suite.explicit()) explicit.add(name);
        });
        return selection.resolve(available(projectDir, compact, declared, selection.suites()), explicit);
    }

    /**
     * The suites whose source roots compile-test collects for the resolved {@code selected} suites.
     * A declared suite claiming {@code tags} claims them from every test source, so it brings every
     * directory suite on disk, {@link #DEFAULT} first. One claiming only {@code classes} reads the
     * default suite's classes, so it brings {@link #DEFAULT} and its own directory when that has
     * sources; it and the default suite then compile the same roots, so switching between them is
     * one compile. A selection with no declared suite is returned as is.
     */
    public static List<String> compiled(
            Path projectDir, boolean compact, List<String> selected, Map<String, DeclaredSuite> declared) {
        return compiledAsSelected(
                projectDir, compact, withGuardSuites(projectDir, compact, selected, declared), declared);
    }

    /**
     * {@code selected} widened by the suites the workspace's guard ({@code jk test -g}, {@link
     * TestSelection#guardSuites}) runs in this module, those first, in the guard's order. The shared
     * test-classes tree is one tree for every verb: {@code jk build}, {@code jk test} and {@code jk
     * install}, with or without {@code -g}, compile the same sources into it, so a gate's output is
     * the plain build's and neither recompiles the other's. Which tests a run runs is the suite
     * filter's business, not the tree's.
     */
    static List<String> withGuardSuites(
            Path projectDir, boolean compact, List<String> selected, Map<String, DeclaredSuite> declared) {
        List<String> guard;
        try {
            Path root = WorkspaceScan.owningRoot(projectDir).orElse(projectDir);
            TestSelection gate =
                    TestSelection.of(TestSelection.guardSuites(root), false, List.of(), List.of(), true, false, false);
            guard = resolve(gate, projectDir, compact, declared).suites();
        } catch (UnreadableDirectory refused) {
            throw refused; // a suite of the guard that is there and cannot be read
        } catch (RuntimeException refused) {
            // A guard list jk test -g itself refuses widens nothing.
            return selected;
        }
        if (guard.isEmpty() || selected.equals(guard)) return selected;
        LinkedHashSet<String> out = new LinkedHashSet<>(guard);
        out.addAll(selected);
        return List.copyOf(out);
    }

    private static List<String> compiledAsSelected(
            Path projectDir, boolean compact, List<String> selected, Map<String, DeclaredSuite> declared) {
        if (selected.stream().noneMatch(declared::containsKey)) return selected;
        LinkedHashSet<String> out = new LinkedHashSet<>();
        out.add(DEFAULT);
        if (everySource(selected, declared))
            out.addAll(discover(projectDir, compact, union(declared.keySet(), selected)));
        for (String suite : selected) {
            if (!declared.containsKey(suite) || hasSuiteSources(projectDir, compact, suite)) out.add(suite);
        }
        return List.copyOf(out);
    }

    private static boolean hasSuiteSources(Path projectDir, boolean compact, String suite) {
        return hasSources(
                javaRoots(projectDir, compact, suite),
                kotlinRoots(projectDir, compact, suite),
                groovyRoots(projectDir, compact, suite),
                scalaRoots(projectDir, compact, suite));
    }

    /**
     * Whether the module carries a guard suite: Java sources under its {@link #GUARD} root. In the
     * simple layout a sibling named {@code guard} may be anything: a workspace member is none, nor
     * is a directory that cannot be read.
     */
    public static boolean hasGuardSuite(Path projectDir, boolean compact) {
        if (compact) {
            return Files.isDirectory(projectDir.resolve(GUARD))
                    && !WorkspaceModules.members(projectDir).test(GUARD)
                    && showsSources(simpleSuiteSrc(projectDir, GUARD));
        }
        return hasSources(javaRoots(projectDir, compact, GUARD), List.of(), List.of(), List.of());
    }

    /** The guard suite's Java sources, in path order; empty when there is no suite. */
    public static List<Path> guardSources(Path projectDir, boolean compact) throws IOException {
        List<Path> out = new ArrayList<>();
        for (Path root : javaRoots(projectDir, compact, GUARD)) {
            if (Files.isDirectory(root)) out.addAll(collectExt(root, ".java"));
        }
        return out;
    }

    /** True if {@code name} is a legal suite identifier ({@code [a-z][a-z0-9_-]*}). */
    public static boolean isSuiteName(String name) {
        if (name == null || name.isEmpty()) return false;
        // A capitalized or non-ASCII sibling directory (Demo/, Beispiele/) is not a suite.
        char first = name.charAt(0);
        if (first < 'a' || first > 'z') return false;
        for (int i = 1; i < name.length(); i++) {
            char c = name.charAt(i);
            boolean ok = (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_';
            if (!ok) return false;
        }
        return true;
    }

    /**
     * Source root directory for a suite in SIMPLE layout: {@code test/src} or {@code <suite>/src}.
     */
    public static Path simpleSuiteSrc(Path projectDir, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (DEFAULT.equals(s)) return projectDir.resolve("test").resolve("src");
        return projectDir.resolve(s).resolve("src");
    }

    /** Java source roots for one suite (may not exist). */
    public static List<Path> javaRoots(Path projectDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (compact) {
            return List.of(simpleSuiteSrc(projectDir, s));
        }
        return List.of(projectDir.resolve("src").resolve(s).resolve("java"));
    }

    /** Kotlin source roots for one suite (may not exist). */
    public static List<Path> kotlinRoots(Path projectDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (compact) {
            // Simple layout:.kt lives alongside.java under test/src or <suite>/src
            return List.of(simpleSuiteSrc(projectDir, s));
        }
        Path base = projectDir.resolve("src").resolve(s);
        return List.of(base.resolve("kotlin"), base.resolve("java"));
    }

    /** Groovy source roots for one suite (may not exist). */
    public static List<Path> groovyRoots(Path projectDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (compact) {
            return List.of(simpleSuiteSrc(projectDir, s));
        }
        Path base = projectDir.resolve("src").resolve(s);
        return List.of(base.resolve("groovy"), base.resolve("java"));
    }

    /** Scala source roots for one suite (may not exist). */
    public static List<Path> scalaRoots(Path projectDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (compact) {
            return List.of(simpleSuiteSrc(projectDir, s));
        }
        Path base = projectDir.resolve("src").resolve(s);
        return List.of(base.resolve("scala"), base.resolve("java"));
    }

    /**
     * Collect {@code .java} under the selected suites (deduped, stable order), those in a suite's
     * Scala root included: they compile jointly with its Scala.
     */
    public static List<Path> collectJavaSources(Path projectDir, boolean compact, List<String> suites)
            throws IOException {
        LinkedHashSet<Path> out = new LinkedHashSet<>();
        for (String suite : effectiveSuites(suites)) {
            for (Path root : javaRoots(projectDir, compact, suite)) {
                out.addAll(collectExt(root, ".java"));
            }
            for (Path root : scalaRoots(projectDir, compact, suite)) {
                out.addAll(collectExt(root, ".java"));
            }
        }
        return new ArrayList<>(out);
    }

    /** Collect {@code .scala} under the selected suites (deduped, stable order). */
    public static List<Path> collectScalaSources(Path projectDir, boolean compact, List<String> suites)
            throws IOException {
        LinkedHashSet<Path> out = new LinkedHashSet<>();
        for (String suite : effectiveSuites(suites)) {
            for (Path root : scalaRoots(projectDir, compact, suite)) {
                out.addAll(collectExt(root, ".scala"));
            }
        }
        return new ArrayList<>(out);
    }

    private static List<String> effectiveSuites(List<String> suites) {
        if (suites == null || suites.isEmpty()) return List.of(DEFAULT);
        return suites;
    }

    @SafeVarargs
    private static boolean hasSources(List<Path>... rootSets) {
        LinkedHashSet<Path> roots = new LinkedHashSet<>();
        for (List<Path> set : rootSets) roots.addAll(set);
        try {
            for (Path r : roots) {
                if (!collectExt(r, ".java").isEmpty()) return true;
                if (!collectExt(r, ".kt").isEmpty()) return true;
                if (!collectExt(r, ".groovy").isEmpty()) return true;
                if (!collectExt(r, ".scala").isEmpty()) return true;
            }
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return false;
    }

    /**
     * Every file under {@code root} with the given extension, sorted. Public because a test source
     * root need not belong to a suite — {@code [java.test] extra-src} and {@code [java.test] fixtures} name
     * roots that compile with the test tier and are never selected to run — and that collection
     * rule has one owner, here.
     */
    public static List<Path> collectExt(Path root, String ext) throws IOException {
        // Once per (root, extension) per request — see CompileSupport for why the same roots are
        // asked repeatedly. TestSuites.hasSources alone calls this four times per root, and
        // discover is reached from every test-count estimate.
        return InputTrees.of(root).withExtension(ext);
    }
}
