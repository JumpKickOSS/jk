// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.config.TestSelection;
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
import java.util.TreeSet;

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
 * file exists under its roots. A folder the manifest names as sources itself ({@link NamedRoots}) is
 * never a suite's.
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
        if (holdsSources(projectDir, compact, DEFAULT) || namesTests(projectDir)) names.add(DEFAULT);
        if (compact) {
            simpleCandidates(projectDir).forEach(n -> {
                boolean suite = known.contains(n) || INTEGRATION.equals(n)
                        ? holdsSources(projectDir, true, n)
                        : showsSources(projectDir, n);
                if (suite) names.add(n);
            });
        } else {
            InputTrees.childDirectoryNames(projectDir.resolve("src")).stream()
                    .filter(TestSuites::maySuite)
                    .filter(n -> !MemberFolders.holds(
                            projectDir, projectDir.resolve("src").resolve(n)))
                    .sorted()
                    .forEach(n -> {
                        if (holdsSources(projectDir, false, n)) names.add(n);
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
     * hold sources under their own {@code src}, sorted. One that is another project, a member of the
     * workspace or not, is no suite, whichever manifest lists it ({@link MemberFolders}).
     */
    public static List<String> simpleCandidates(Path projectDir) {
        return InputTrees.childDirectoryNames(projectDir).stream()
                .filter(TestSuites::maySimpleSuite)
                .filter(n -> !MemberFolders.holds(projectDir, simpleSuiteSrc(projectDir, n)))
                .sorted()
                .toList();
    }

    /**
     * Whether the simple layout's folder of {@code suite}, which nobody named as a suite's, holds a
     * source. One that cannot be read holds none, unless a source shows in the part that can be: then it is a suite, and the
     * part that refused is an error.
     */
    private static boolean showsSources(Path projectDir, String suite) {
        Path root = simpleSuiteSrc(projectDir, suite);
        try {
            return holdsSources(projectDir, true, suite);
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
                holdsSources(projectDir, true, n);
            } catch (UnreadableDirectory refused) {
                out.add(refused);
            }
        }
        return out;
    }

    /** Whether a suite of {@code selected} claims tests by tag, from every source the module has. */
    private static boolean everySource(List<String> selected, Map<String, DeclaredSuite> declared) {
        return selected.stream().map(declared::get).anyMatch(suite -> suite != null && suite.claimsTags());
    }

    /** Whether {@code file} is a source of a language a suite may be written in. */
    public static boolean isSource(Path file) {
        String name = file.toString();
        return EXTENSIONS.stream().anyMatch(name::endsWith);
    }

    /**
     * Whether {@code name}, a folder of {@code src} or a table of {@code [test.suites]}, may be a
     * suite. One that is another source set's, however it is written, is not: {@code src/Test} is
     * {@code src/test} where a file system ignores case.
     */
    public static boolean maySuite(String name) {
        return isSuiteName(name) && !SOURCE_SETS.contains(name.toLowerCase(Locale.ROOT)) && !onDevice(name);
    }

    /** Gradle's folder of a module's test fixtures, which {@code [java.test] fixtures} takes. */
    public static final String GRADLE_FIXTURES = "testFixtures";

    /** The folders of {@code src} that are a source set of their own, and no suite, in lower case. */
    private static final Set<String> SOURCE_SETS =
            Set.of("main", DEFAULT, FIXTURES_DIR, GUARD, GRADLE_FIXTURES.toLowerCase(Locale.ROOT));

    private static final String ANDROID_TEST = "androidTest";

    /**
     * Whether {@code name} is a folder of an Android build's instrumented tests, {@code androidTest}
     * or a variant's ({@code androidTestDebug}): they run in an app on a device, never in a JVM here.
     */
    public static boolean onDevice(String name) {
        return name.startsWith(ANDROID_TEST)
                && (name.length() == ANDROID_TEST.length() || isCapital(name.charAt(ANDROID_TEST.length())));
    }

    /** What a name keeps to beside {@link #NAME_RULE}. */
    public static final String TAKEN_NAMES = "not main, test, guard, fixtures, testFixtures or androidTest";

    /** A sibling of {@code src} that starts with a capital ({@code Demo/}, {@code Beispiele/}) is no suite. */
    private static boolean maySimpleSuite(String name) {
        return maySuite(name) && !SIMPLE_RESERVED.contains(name.toLowerCase(Locale.ROOT)) && !isCapital(name.charAt(0));
    }

    /** Whether {@code suite} has a Java, Kotlin, Groovy or Scala source under its roots. */
    public static boolean holdsSources(Path projectDir, boolean compact, String suite) {
        return hasSources(projectDir, suite, roots(projectDir, compact, suite));
    }

    /** Whether a folder or file {@code [java.test] extra-src} names holds a source, a test of the default suite. */
    private static boolean namesTests(Path projectDir) {
        for (Path named : NamedRoots.tests(projectDir)) {
            if (Files.isRegularFile(named) ? isSource(named) : hasSources(projectDir, DEFAULT, List.of(named)))
                return true;
        }
        return false;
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
        TreeSet<String> spelled = new TreeSet<>(String.CASE_INSENSITIVE_ORDER);
        for (String name : names) {
            if (spelled.add(name)) continue;
            // Both are one folder, and one report, where a file system ignores case.
            throw new JkBuildParseException("the test suites " + spelled.floor(name) + " and " + name + " of "
                    + projectDir + " differ in case alone: a suite is named as its folder is written");
        }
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
            if (!declared.containsKey(suite) || holdsSources(projectDir, compact, suite)) out.add(suite);
        }
        return List.copyOf(out);
    }

    /**
     * Whether the module carries a guard suite: Java sources under its {@link #GUARD} root. In the
     * simple layout a sibling named {@code guard} may be anything: a workspace member is none, nor
     * is a directory that cannot be read.
     */
    public static boolean hasGuardSuite(Path projectDir, boolean compact) {
        if (compact) {
            return Files.isDirectory(projectDir.resolve(GUARD))
                    && !simpleRoots(projectDir, GUARD).isEmpty()
                    && showsSources(projectDir, GUARD);
        }
        return hasSources(projectDir, GUARD, javaRoots(projectDir, compact, GUARD));
    }

    /**
     * True if {@code name} is a legal suite name: ASCII letters, digits, {@code -} and {@code _}, a
     * letter first, as its folder writes it ({@code integrationTest}).
     */
    public static boolean isSuiteName(String name) {
        if (name == null || name.isEmpty() || !isLetter(name.charAt(0))) return false;
        for (int i = 1; i < name.length(); i++) {
            char c = name.charAt(i);
            if (!isLetter(c) && !(c >= '0' && c <= '9') && c != '-' && c != '_') return false;
        }
        return true;
    }

    /** {@link #isSuiteName}'s rule, for a refusal. */
    public static final String NAME_RULE = "letters, digits, - and _, a letter first";

    private static boolean isLetter(char c) {
        return c >= 'a' && c <= 'z' || isCapital(c);
    }

    private static boolean isCapital(char c) {
        return c >= 'A' && c <= 'Z';
    }

    /**
     * Source root directory for a suite in SIMPLE layout: {@code test/src} or {@code <suite>/src}.
     */
    public static Path simpleSuiteSrc(Path projectDir, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (DEFAULT.equals(s)) return projectDir.resolve("test").resolve("src");
        return projectDir.resolve(s).resolve("src");
    }

    /** {@link #simpleSuiteSrc}, or none where that is another project's folder ({@code test} may be a member). */
    private static List<Path> simpleRoots(Path projectDir, String suite) {
        Path src = simpleSuiteSrc(projectDir, suite);
        return MemberFolders.holds(projectDir, src) ? List.of() : unnamed(projectDir, suite, List.of(src));
    }

    /** The folders {@code dirs} of {@code src/<suite>}. */
    private static List<Path> ofSuite(Path projectDir, String suite, List<String> dirs) {
        Path base = projectDir.resolve("src").resolve(suite);
        return unnamed(projectDir, suite, dirs.stream().map(base::resolve).toList());
    }

    /**
     * {@code roots} without those the manifest names as sources itself ({@link NamedRoots}). The default
     * suite keeps its own: named there as well, they are the same tests.
     */
    private static List<Path> unnamed(Path projectDir, String suite, List<Path> roots) {
        if (DEFAULT.equals(suite)) return roots;
        List<Path> named = NamedRoots.of(projectDir);
        return named.isEmpty()
                ? roots
                : roots.stream().filter(r -> !NamedRoots.hold(named, r)).toList();
    }

    /** The roots of one suite whose {@code .java} files are compiled, Java's own first (may not exist). */
    public static List<Path> javaRoots(Path projectDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (compact) {
            return simpleRoots(projectDir, s);
        }
        return ofSuite(projectDir, s, ModuleLayout.JAVA_DIRS);
    }

    /** Kotlin source roots for one suite (may not exist). */
    public static List<Path> kotlinRoots(Path projectDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (compact) {
            // Simple layout:.kt lives alongside.java under test/src or <suite>/src
            return simpleRoots(projectDir, s);
        }
        return ofSuite(projectDir, s, List.of("kotlin", "java"));
    }

    /** Groovy source roots for one suite (may not exist). */
    public static List<Path> groovyRoots(Path projectDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (compact) {
            return simpleRoots(projectDir, s);
        }
        return ofSuite(projectDir, s, List.of("groovy", "java"));
    }

    /** Scala source roots for one suite (may not exist). */
    public static List<Path> scalaRoots(Path projectDir, boolean compact, String suite) {
        String s = suite == null || suite.isBlank() ? DEFAULT : suite;
        if (compact) {
            return simpleRoots(projectDir, s);
        }
        return ofSuite(projectDir, s, List.of("scala", "java"));
    }

    /** Every root of {@code suite}, whatever the language, each once. */
    public static List<Path> roots(Path projectDir, boolean compact, String suite) {
        LinkedHashSet<Path> roots = new LinkedHashSet<>(javaRoots(projectDir, compact, suite));
        roots.addAll(kotlinRoots(projectDir, compact, suite));
        roots.addAll(groovyRoots(projectDir, compact, suite));
        roots.addAll(scalaRoots(projectDir, compact, suite));
        return List.copyOf(roots);
    }

    /**
     * The sources of {@code suite} under {@code root}, one of its {@link #roots}, in the order of
     * {@link #EXTENSIONS}: not a file the manifest names for another source set ({@link NamedRoots}).
     */
    public static List<Path> sources(Path projectDir, String suite, Path root) throws IOException {
        List<Path> named = DEFAULT.equals(suite) ? List.of() : NamedRoots.of(projectDir);
        List<Path> out = new ArrayList<>();
        for (String ext : EXTENSIONS) {
            for (Path source : collectExt(root, ext)) if (!NamedRoots.hold(named, source)) out.add(source);
        }
        return out;
    }

    /** The suffixes of the languages a suite may be written in. */
    private static final List<String> EXTENSIONS = List.of(".java", ".kt", ".groovy", ".scala");

    private static boolean hasSources(Path projectDir, String suite, List<Path> roots) {
        try {
            for (Path r : roots) if (!sources(projectDir, suite, r).isEmpty()) return true;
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
