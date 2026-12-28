// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import cc.jumpkick.testrunner.SuiteMembers.Clause;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.junit.platform.engine.FilterResult;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.launcher.PostDiscoveryFilter;

/**
 * The tests a run leaves to the suites it does not run, so it can say so: counted as the run
 * discovers its own, never by a discovery made for the count.
 *
 * <p>The engine names each such suite in {@code --left} values: {@code <suite>|<any tags>|<no
 * tags>|<class regex>}, a clause as {@code --member} spells one ({@link SuiteMembers}), or the
 * suite's name alone when its sources are not compiled here and what it holds is not known. A suite
 * that claims by tag shares its classes with the run: its tests are counted where discovery drops
 * them ({@link #counting}). One that claims whole classes is counted in test classes by their
 * bytes ({@link TestClassShape}): the run's class filter keeps them out of its discovery.
 */
final class SuitesLeft {

    /** One suite's clause; {@code clause} is null for a suite whose tests are not known. */
    record Left(String suite, @Nullable Clause clause) {

        /** One {@code --left} value. */
        static Left parse(String raw) {
            int bar = raw.indexOf('|');
            if (bar < 0) return new Left(raw, null);
            return new Left(raw.substring(0, bar), SuiteMembers.parse(raw.substring(bar + 1)));
        }

        private boolean byTag() {
            return clause != null && !clause.any().isEmpty();
        }
    }

    /** What a suite holds: its tests, and the classes whose tests were not counted. */
    static final class Held {
        /** The tests by the engine that found them, so that one asked again is counted once. */
        private final Map<String, Integer> byEngine = new HashMap<>();

        int classes;

        int tests() {
            return byEngine.values().stream().mapToInt(Integer::intValue).sum();
        }
    }

    private final TagFilters tags;
    private final Map<String, Held> held = new LinkedHashMap<>();

    SuitesLeft(TagFilters tags) {
        this.tags = tags;
        for (Left left : tags.left()) held.computeIfAbsent(left.suite(), s -> new Held());
    }

    /**
     * The filter that drops nothing and counts what the filters after it drop: a test that no suite
     * of the run holds and a left suite's tags claim. Null when there is none to count. The Platform asks its
     * filters in order, up to the first that refuses, and only of the leaves: a test that runs
     * several cases is one.
     */
    @Nullable
    PostDiscoveryFilter counting() {
        if (tags.left().stream().noneMatch(Left::byTag)) return null;
        PostDiscoveryFilter members = SuiteMembers.filter(tags.members());
        List<Counted> counted = new ArrayList<>();
        for (Left left : tags.left()) {
            Clause clause = left.clause();
            if (clause == null || clause.any().isEmpty()) continue;
            PostDiscoveryFilter holds = SuiteMembers.filter(List.of(clause));
            Held into = held.get(left.suite());
            if (holds != null && into != null) counted.add(new Counted(holds, into));
        }
        return descriptor -> {
            if (isTest(descriptor)
                    && (members == null || members.apply(descriptor).excluded())) {
                for (Counted c : counted) {
                    if (c.holds().apply(descriptor).included())
                        c.into().byEngine.merge(engineOf(descriptor), 1, Integer::sum);
                }
            }
            return FilterResult.included("counted");
        };
    }

    /** Forgets what {@code engines} were counted: they are asked again, by a request that counts anew. */
    void askedAgain(Set<String> engines) {
        for (Held h : held.values()) h.byEngine.keySet().removeAll(engines);
    }

    private static String engineOf(TestDescriptor descriptor) {
        return descriptor.getUniqueId().getEngineId().orElse("");
    }

    private record Counted(PostDiscoveryFilter holds, Held into) {}

    private static boolean isTest(TestDescriptor descriptor) {
        return descriptor.isTest() || descriptor.mayRegisterTests();
    }

    /** Counts the test classes under {@code root} the suites that claim whole classes hold. */
    private void countClasses(Path root, ClassLoader loader) {
        List<Left> whole = tags.left().stream()
                .filter(left -> left.clause() != null && !left.byTag())
                .toList();
        if (whole.isEmpty()) return;
        TestClassShape shape = new TestClassShape(root, loader);
        for (String name : DiscoveryFailures.topLevelClassNames(root)) {
            for (Left left : whole) {
                Clause clause = left.clause();
                Held into = held.get(left.suite());
                if (clause == null || into == null) continue;
                if (clause.classes().matcher(name).matches() && shape.isTestClass(name)) into.classes++;
            }
        }
    }

    /**
     * What each suite holds, by its name, once the run's discoveries are done over {@code root}. One
     * that holds nothing here is left out, one that is not known kept with nothing counted.
     */
    Map<String, Held> of(Path root, ClassLoader loader) {
        countClasses(root, loader);
        Map<String, Held> out = new LinkedHashMap<>(held);
        for (Left left : tags.left()) {
            Held h = out.get(left.suite());
            if (h != null && left.clause() != null && h.tests() == 0 && h.classes == 0) out.remove(left.suite());
        }
        return out;
    }
}
