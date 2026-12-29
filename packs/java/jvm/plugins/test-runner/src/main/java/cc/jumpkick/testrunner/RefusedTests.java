// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.junit.platform.engine.DiscoveryIssue;
import org.junit.platform.engine.TestSource;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.MethodSource;
import org.junit.platform.launcher.LauncherDiscoveryListener;

/**
 * What the engines said of the classes and methods they were asked for, by the class or the method
 * it is about: every issue a person is to act on, whatever its words, which are each release's own.
 * Most are advice on a test that runs; which of them are about one that does not is for the run to
 * say, once it knows what it ran ({@link NotRun}). Platforms older than 1.13 have no issues, and
 * nothing here is called then.
 */
final class RefusedTests implements LauncherDiscoveryListener {

    /** The class or, with a name, the method an issue is about; {@code parameters} as {@link #parameters} spells them. */
    record Place(
            String type, @Nullable String method, @Nullable String parameters) {}

    private final Map<Place, Set<String>> said = new LinkedHashMap<>();

    @Override
    public void issueEncountered(UniqueId engineId, DiscoveryIssue issue) {
        // By name: a comparison has the JVM load the type as it verifies this class, on every Platform.
        if (issue.severity().name().equals("INFO")) return;
        Place place = issue.source().map(RefusedTests::place).orElse(null);
        if (place != null)
            said.computeIfAbsent(place, p -> new LinkedHashSet<>()).add(issue.message());
    }

    private static @Nullable Place place(TestSource source) {
        if (source instanceof ClassSource type) return new Place(type.getClassName(), null, null);
        return source instanceof MethodSource method ? place(method) : null;
    }

    static Place place(MethodSource method) {
        String parameters = method.getMethodParameterTypes();
        return new Place(
                method.getClassName(), method.getMethodName(), parameters == null ? "" : parameters.replace(" ", ""));
    }

    /** {@code types} as a method's source spells them, without its blanks. */
    static String parameters(Class<?>[] types) {
        StringBuilder out = new StringBuilder();
        for (Class<?> type : types) out.append(out.isEmpty() ? "" : ",").append(type.getName());
        return out.toString();
    }

    /** Every issue, by what it is about, in the order the engines said them. */
    Map<Place, Set<String>> said() {
        return said;
    }

    /** Whether an engine said something of {@code type} or of a method of it. */
    boolean speaksOf(String type) {
        return said.keySet().stream().anyMatch(place -> place.type().equals(type));
    }
}
