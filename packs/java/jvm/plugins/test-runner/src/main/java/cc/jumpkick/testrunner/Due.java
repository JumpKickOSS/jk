// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.launcher.TestIdentifier;
import org.junit.platform.launcher.TestPlan;

/**
 * What one execution of a plan is to run: each class (or feature file, or script) an engine found,
 * until the engine says that it ended or skipped it. An engine that says it passed and never
 * mentions a class it found has not run it, and nothing else in its results shows that.
 */
final class Due {

    /** One class an engine was to run: the engine's name and the class's, or the title of what has no class. */
    record Left(String engine, String name) {}

    private final Map<String, Left> left = new ConcurrentHashMap<>();
    /** TestNG's methods, by unique id: one the engine never mentions was given no row by its data provider. */
    private final Map<String, String> methods = new ConcurrentHashMap<>();

    private final boolean nothing;

    Due(TestPlan plan) {
        for (TestIdentifier engine : plan.getRoots()) {
            for (TestIdentifier found : plan.getChildren(engine)) {
                left.put(found.getUniqueId(), new Left(engine.getDisplayName(), name(found)));
                if (!LauncherPath.engineOf(engine).equals(MemberClasses.TESTNG_ID)) continue;
                for (TestIdentifier method : plan.getChildren(found)) {
                    methods.put(method.getUniqueId(), name(found) + "." + method.getDisplayName());
                }
            }
        }
        nothing = left.isEmpty();
    }

    private static String name(TestIdentifier found) {
        return found.getSource().orElse(null) instanceof ClassSource type
                ? type.getClassName()
                : found.getDisplayName();
    }

    /** Whether no engine found anything to run. */
    boolean nothing() {
        return nothing;
    }

    /** The node {@code uniqueId} ended, or was skipped. */
    void ended(String uniqueId) {
        left.remove(uniqueId);
        methods.remove(uniqueId);
    }

    /** The methods no engine said the end of, where their classes ended: TestNG was given no row for them. */
    List<String> rowless() {
        return left.isEmpty() ? methods.values().stream().sorted().toList() : List.of();
    }

    static String rowlessMessage(List<String> methods) {
        return (methods.size() == 1 ? "a test was" : methods.size() + " tests were") + " not run: "
                + Claims.named(methods) + "; the data provider gave no row";
    }

    /** What no engine said the end of, by name. */
    List<Left> left() {
        return left.values().stream()
                .sorted((a, b) -> a.name().compareTo(b.name()))
                .toList();
    }
}
