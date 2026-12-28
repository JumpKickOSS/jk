// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.lang.reflect.Modifier;
import java.util.LinkedHashSet;
import java.util.Optional;
import java.util.Set;
import org.junit.platform.engine.DiscoveryIssue;
import org.junit.platform.engine.TestSource;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.MethodSource;
import org.junit.platform.launcher.LauncherDiscoveryListener;

/**
 * The tests an engine refuses to run for how they are declared: a {@code @Test} method that is
 * private or returns a value (Kotlin's {@code @Test fun a() = runBlocking { … }} does), a static
 * {@code @Nested} class. The Platform reports each as a discovery issue among those that are advice,
 * and the run is green without it, so it is said to the person, once. Platforms older than 1.13 have
 * no issues, and their Jupiter leaves such a method out without a word; nothing here is called then.
 */
final class RefusedTests implements LauncherDiscoveryListener {

    /** What every engine of the JUnit project says of a test it refuses, and of nothing else. */
    private static final String REFUSED = "will not be executed";

    private static final String NESTED = "org.junit.jupiter.api.Nested";

    private final Set<String> messages = new LinkedHashSet<>();

    @Override
    public void issueEncountered(UniqueId engineId, DiscoveryIssue issue) {
        String said = issue.message();
        if (!said.contains(REFUSED) || issue.source().map(RefusedTests::leftOut).orElse(false)) return;
        messages.add(said + (said.contains("must not return a value") ? VOID : ""));
    }

    private static final String VOID = " Declare it void (in Kotlin a body in braces, or `: Unit`).";

    /**
     * Whether {@code source} lies in a nested class the run leaves out whatever its methods are ({@link
     * MemberClasses}): a static one with no {@code @Nested}, a fixture its outer test launches.
     */
    private static boolean leftOut(TestSource source) {
        if (MemberClasses.kept()) return false;
        try {
            Optional<Class<?>> at = source instanceof MethodSource method
                    ? Optional.of(method.getJavaClass())
                    : source instanceof ClassSource type ? Optional.of(type.getJavaClass()) : Optional.empty();
            for (Class<?> c = at.orElse(null); c != null && c.getEnclosingClass() != null; c = c.getEnclosingClass()) {
                if (Modifier.isStatic(c.getModifiers()) && !nested(c)) return true;
            }
            return false;
        } catch (RuntimeException | LinkageError unloadable) {
            return false;
        }
    }

    private static boolean nested(Class<?> c) {
        for (var a : c.getAnnotations()) if (a.annotationType().getName().equals(NESTED)) return true;
        return false;
    }

    /** The warnings, one for each test refused. */
    Set<String> messages() {
        return messages;
    }
}
