// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.junit.platform.engine.FilterResult;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.TestSource;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.MethodSource;
import org.junit.platform.launcher.PostDiscoveryFilter;

/**
 * The classes a run's engines found tests in, before a tag, a method or a suite drops any: what no
 * engine claims is lost, what a filter drops is not. The first post-discovery filter of every
 * discovery of a run, and one that drops nothing.
 *
 * <p>An engine need not answer a scan of the root: Kotest 6.0's answers one with nothing, and a
 * class selector with the specification. The classes nobody claimed are therefore asked of the
 * engines that found none ({@link #mute}, {@link #unclaimed}); one that is claimed is not asked
 * about again, so that it runs once. A test class still unclaimed is said ({@link #unrun}).
 */
final class Claims implements PostDiscoveryFilter {

    private final Set<String> engines = new HashSet<>();
    private final Set<String> classes = new HashSet<>();
    /** The classes a test was found in or under, by their own names, nested ones' too. */
    private final Set<String> ran = new HashSet<>();
    /** The test methods found, but for Vintage's, whose engine fails a class for one it refuses. */
    private final Set<RefusedTests.Place> methods = new HashSet<>();

    private boolean anyTest;
    /** The tests the run's discoveries found in no class. */
    final OutsideClasses outside = new OutsideClasses();
    /** What the engines said of the classes and methods they were asked for. */
    final RefusedTests refused = new RefusedTests();

    @Override
    public FilterResult apply(TestDescriptor descriptor) {
        // Not an engine's own node, which may say it registers tests with no class under it.
        if (!descriptor.isRoot() && (descriptor.isTest() || descriptor.mayRegisterTests())) {
            anyTest = true;
            String engine = descriptor.getUniqueId().getEngineId().orElse("");
            engines.add(engine);
            for (TestDescriptor at = descriptor; at != null; at = at.getParent().orElse(null)) {
                TestSource source = at.getSource().orElse(null);
                String type = source == null ? null : classOf(source).orElse(null);
                if (type != null && ran.add(type)) classes.add(topLevel(type));
                if (source instanceof MethodSource method && !MemberClasses.VINTAGE_ID.equals(engine)) {
                    methods.add(RefusedTests.place(method));
                }
            }
        }
        return FilterResult.included("claimed");
    }

    private static Optional<String> classOf(TestSource source) {
        if (source instanceof ClassSource type) return Optional.of(type.getClassName());
        return source instanceof MethodSource method ? Optional.of(method.getClassName()) : Optional.empty();
    }

    private static String topLevel(String name) {
        int nested = name.indexOf('$');
        return nested <= 0 ? name : name.substring(0, nested);
    }

    /** Whether an engine found a test, dropped since or not. */
    boolean anyTest() {
        return anyTest;
    }

    /** Whether a test was found in or under {@code type}, a binary name. */
    boolean ran(String type) {
        return ran.contains(type);
    }

    /** Whether the test method {@code place} was found. */
    boolean found(RefusedTests.Place place) {
        return methods.contains(place);
    }

    /** Those of {@code registered}, engine ids, that found no test. */
    List<String> mute(Set<String> registered) {
        return registered.stream().filter(id -> !engines.contains(id)).toList();
    }

    /**
     * The classes of {@code selection} under {@code root}, nested ones too, no engine claimed; with
     * Vintage on the class path, without those it is asked about class by class.
     */
    List<String> unclaimed(Path root, ClassSelection selection, boolean vintage, TestClassShape shape) {
        return selection.names(root).stream()
                .filter(name -> !classes.contains(topLevel(name)))
                .filter(name -> !vintage || !shape.mayBeJUnit4(name))
                .toList();
    }

    /**
     * The classes that declare tests of their own and ran none: no engine claimed them, nor are they
     * in {@code found}, the classes the run lists. JUnit 3 and 4's apart, whose remedy is known;
     * they are none of these where JUnit 4 is not on the class path or Vintage runs it.
     */
    record Unrun(List<String> junit4, List<String> others) {}

    Unrun unrun(
            Path root, ClassSelection selection, ClassByClass.Engines engines, Set<String> found, ClassLoader loader) {
        boolean junit4 = loader.getResource("org/junit/Test.class") != null;
        TestClassShape shape = new TestClassShape(root, loader);
        List<String> old = new ArrayList<>();
        Set<String> others = new LinkedHashSet<>();
        for (String name : DiscoveryFailures.topLevelClassNames(root)) {
            if (classes.contains(name) || found.contains(name) || !selection.admits(name)) continue;
            if (!shape.declaresTests(name)) continue;
            // One with tests of a later framework too is that framework's.
            if (!shape.mayBeJUnit4(name) || shape.says(name, NEWER)) others.add(name);
            else if (junit4 && !engines.vintage()) old.add(name);
        }
        return new Unrun(old, List.copyOf(others));
    }

    private static final List<String> NEWER = List.of("Lorg/junit/jupiter/", "Lorg/testng/");

    /**
     * The classes that declare tests which no engine found and none said a word of: a scan leaves a
     * class out in silence when an engine throws as it judges it (Jupiter does where a Kotlin {@code
     * suspend} test has no coroutines on the class path). Asked for by name, the engine says why.
     */
    List<String> passedOver(Path root, ClassSelection selection, ClassByClass.Engines engines, ClassLoader loader) {
        return unrun(root, selection, engines, Set.of(), loader).others().stream()
                .filter(name -> !refused.speaksOf(name))
                .toList();
    }

    /** The words for {@link Unrun#junit4}, classes and the methods of others', and what makes them run. */
    static String junit4Message(List<String> tests) {
        return (tests.size() == 1 ? "a JUnit 4 test was" : tests.size() + " JUnit 4 tests were")
                + " not run: "
                + named(tests)
                + "; no engine on the test class path runs JUnit 4 (jk add junit:junit --test brings it)";
    }

    /** The words for {@link Unrun#others}; {@code commands} bring their engines, where the classes say ({@link EngineAdvice}). */
    static String message(List<String> unrun, @Nullable String commands) {
        return (unrun.size() == 1 ? "a test class was" : unrun.size() + " test classes were")
                + " not run: "
                + named(unrun)
                + "; no engine on the test class path finds a test in "
                + (unrun.size() == 1 ? "it" : "them")
                + (commands == null ? "" : " (" + commands + " brings one)");
    }

    /** {@code classes}, the first of them by name and the rest by number. */
    static String named(List<String> classes) {
        int named = Math.min(classes.size(), LauncherPath.NAMED_CLASSES);
        return String.join(", ", classes.subList(0, named))
                + (classes.size() > named ? " and " + (classes.size() - named) + " more" : "");
    }
}
