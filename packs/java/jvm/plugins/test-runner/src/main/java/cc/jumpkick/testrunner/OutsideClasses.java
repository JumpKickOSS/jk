// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.junit.platform.engine.FilterResult;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.MethodSource;
import org.junit.platform.launcher.PostDiscoveryFilter;

/**
 * The tests an engine finds in no class: Cucumber's scenarios, in feature files. A scan of the root
 * gives an engine those files; Surefire and Gradle give it the classes, so a scenario runs where a
 * JUnit {@code @Suite} class selects it, and where the engine answers class selectors with it
 * ({@code cucumber.features}), and nowhere else. A run does the same, or a feature a suite selects
 * would run twice: what a scan finds in no class is dropped ({@link #dropping}), and the engines
 * that found it are asked by class selectors, once, for what they still find there ({@link #ONLY}).
 *
 * <p>A split suite's test JVMs are given classes one by one, and an engine that answers any class
 * selector with its files would run them once a class: they are a turn of their own in the queue
 * ({@link #turn}), and no class's turn holds them.
 */
final class OutsideClasses {

    /** The first part of an engine's {@link #turn}; no class name holds a colon. */
    private static final String TURN = "engine:";

    /** Keeps the tests in no class alone. */
    static final PostDiscoveryFilter ONLY = descriptor -> holds(descriptor)
            ? FilterResult.included("in no class")
            : FilterResult.excluded("a class's, which runs with it");

    /** Drops them, and says nothing of it. */
    static final PostDiscoveryFilter NONE = descriptor -> holds(descriptor)
            ? FilterResult.excluded("in no class: the engine's own turn runs it")
            : FilterResult.included("in a class");

    /** The tests dropped, by engine and then by unique id. */
    private final Map<String, Set<String>> dropped = new LinkedHashMap<>();
    /** The engines a suite class ran as one of its own. */
    private final Set<String> underSuites = new LinkedHashSet<>();

    /** Drops the tests in no class, and holds the engines that found them. */
    PostDiscoveryFilter dropping() {
        return descriptor -> {
            suiteOf(descriptor).ifPresent(underSuites::add);
            if (!holds(descriptor)) return FilterResult.included("in a class");
            dropped.computeIfAbsent(descriptor.getUniqueId().getEngineId().orElse(""), k -> new LinkedHashSet<>())
                    .add(descriptor.getUniqueId().toString());
            return FilterResult.excluded("in no class");
        };
    }

    /** The engine under a suite class that found {@code descriptor}. */
    private static Optional<String> suiteOf(TestDescriptor descriptor) {
        List<UniqueId.Segment> segments = descriptor.getUniqueId().getSegments();
        String found = null;
        for (UniqueId.Segment s : segments.subList(1, segments.size())) {
            if (s.getType().equals("engine")) found = s.getValue();
        }
        return Optional.ofNullable(found);
    }

    /** The engines that found tests in no class, by id. */
    List<String> engines() {
        return List.copyOf(dropped.keySet());
    }

    /**
     * The warning for the tests {@code engine} found that no test class selects, null when a suite
     * class ran some: what a suite leaves out it was told to.
     */
    @Nullable
    String unselected(String engine) {
        int n = dropped.getOrDefault(engine, Set.of()).size();
        if (n == 0 || underSuites.contains(engine)) return null;
        return "the " + engine + " engine found " + n + (n == 1 ? " test" : " tests")
                + " in no class, and no test class"
                + " selects " + (n == 1 ? "it" : "them") + ": not run, as under Maven and Gradle; a JUnit @Suite class"
                + " with @IncludeEngines(\"" + engine + "\") and @SelectClasspathResource runs "
                + (n == 1 ? "it" : "them")
                + (engine.equals("cucumber") ? ", or cucumber.features in junit-platform.properties" : "");
    }

    /** The turn of {@code engine}'s tests in no class in the queue of a split suite. */
    static String turn(String engine) {
        return TURN + engine;
    }

    /** The engine whose {@link #turn} {@code name} is; null for a class. */
    static @Nullable String engineOf(String name) {
        return name.startsWith(TURN) ? name.substring(TURN.length()) : null;
    }

    /** Whether {@code node} is a test, or registers tests as it runs, and neither lies in a class nor holds one. */
    private static boolean holds(TestDescriptor node) {
        if (node.isRoot() || !(node.isTest() || node.mayRegisterTests())) return false;
        // Vintage runs classes alone, and is asked for them one by one.
        if (MemberClasses.VINTAGE_ID.equals(node.getUniqueId().getEngineId().orElse(""))) return false;
        for (Optional<TestDescriptor> at = Optional.of(node);
                at.isPresent();
                at = at.get().getParent()) {
            // An engine may name its own class, as Cucumber does with cucumber.features.
            if (at.get().isRoot()) break;
            if (ofClass(at.get())) return false;
        }
        return node.getDescendants().stream().noneMatch(OutsideClasses::ofClass);
    }

    private static boolean ofClass(TestDescriptor node) {
        return node.getSource().orElse(null) instanceof ClassSource
                || node.getSource().orElse(null) instanceof MethodSource;
    }
}
