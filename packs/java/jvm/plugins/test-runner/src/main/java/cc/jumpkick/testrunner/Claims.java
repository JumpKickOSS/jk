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
    private boolean anyTest;
    /** The tests the run's discoveries found in no class. */
    final OutsideClasses outside = new OutsideClasses();
    /** The tests an engine refused in one of them. */
    final RefusedTests refused = new RefusedTests();

    @Override
    public FilterResult apply(TestDescriptor descriptor) {
        // Not an engine's own node, which may say it registers tests with no class under it.
        if (!descriptor.isRoot() && (descriptor.isTest() || descriptor.mayRegisterTests())) {
            anyTest = true;
            engines.add(descriptor.getUniqueId().getEngineId().orElse(""));
            for (TestDescriptor at = descriptor; at != null; at = at.getParent().orElse(null)) {
                at.getSource().flatMap(Claims::classOf).map(Claims::topLevel).ifPresent(classes::add);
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

    Unrun unrun(Path root, ClassSelection selection, boolean vintage, Set<String> found, ClassLoader loader) {
        boolean junit4 = loader.getResource("org/junit/Test.class") != null;
        TestClassShape shape = new TestClassShape(root, loader);
        List<String> old = new ArrayList<>();
        Set<String> others = new LinkedHashSet<>();
        for (String name : DiscoveryFailures.topLevelClassNames(root)) {
            if (classes.contains(name) || found.contains(name) || !selection.admits(name)) continue;
            if (!shape.declaresTests(name)) continue;
            if (!shape.mayBeJUnit4(name)) others.add(name);
            else if (junit4 && !vintage) old.add(name);
        }
        return new Unrun(old, List.copyOf(others));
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
