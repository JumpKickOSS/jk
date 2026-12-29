// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.lang.annotation.Annotation;
import java.util.List;
import org.junit.platform.engine.FilterResult;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.launcher.PostDiscoveryFilter;

/**
 * Drops a nested class an engine found as a class of its own, as Surefire's default {@code
 * **}{@code /*$*} exclude does. Such a class is a fixture: a JUnit 3/4 helper its outer class's {@code suite()}
 * builds (a {@code TestCase} with no {@code TestCase(String)} constructor fails on its own), a
 * member an enclosing runner already runs, a Jupiter example a test launches on a launcher of its
 * own (mockito-junit-jupiter's {@code StrictnessTest$StrictStubs} fails by design), or a disabled
 * one a Test Kit run reads (assertj's {@code *IntegrationTest$TestInstancePer*Example}). Jupiter
 * reports {@code @Nested} classes under their outer class, which is not nested, and they run, a
 * static one too ({@link #runs}). A build that runs nested classes ({@code [java.test] nested-classes}, the runner's {@code
 * --nested-classes}) keeps them: Gradle, whose detection reads every class file, or Surefire with
 * {@code <excludes>} of its own, which replace its default. Those JUnit 4's {@code Enclosed} runs
 * from their outer class run there alone, as under Gradle.
 */
final class MemberClasses {

    private MemberClasses() {}

    /** The Vintage engine's id, the first segment of every unique id it reports. */
    static final String VINTAGE_ID = "junit-vintage";

    /** Whether this JVM's run keeps nested classes ({@link #keep}); set once, before any discovery. */
    private static volatile boolean kept;

    /** Keep ({@code true}) or drop the nested classes engines report as classes of their own. */
    static void keep(boolean nested) {
        kept = nested;
    }

    /** Whether this JVM's run keeps nested classes ({@link #keep}). */
    static boolean kept() {
        return kept;
    }

    /**
     * Excludes every test under a class an engine reports directly whose class is nested. Judged
     * at the test, not the class: the Platform applies a post-discovery filter to leaves and prunes
     * the containers they empty.
     */
    static final PostDiscoveryFilter FILTER = MemberClasses::apply;

    static FilterResult apply(TestDescriptor descriptor) {
        TestDescriptor engineClass = descriptor;
        for (TestDescriptor parent = descriptor.getParent().orElse(null);
                parent != null && !parent.isRoot();
                parent = parent.getParent().orElse(null)) {
            engineClass = parent;
        }
        if (engineClass.getSource().orElse(null) instanceof ClassSource source
                && source.getClassName().indexOf('$') >= 0) {
            if (!kept && !runs(descriptor, source)) {
                return FilterResult.excluded(source.getClassName() + " is a nested class, which the build leaves out");
            }
            if (kept && enclosed(source)) {
                return FilterResult.excluded(source.getClassName() + " runs with its outer class");
            }
        }
        return FilterResult.included("under a top-level class");
    }

    static final String TESTNG_ID = "testng";

    /**
     * {@code classes}, those {@code engine} found, without the nested ones that run with their outer
     * class though the engine reports them beside it: TestNG's.
     */
    static List<String> apart(String engine, List<String> classes) {
        if (!TESTNG_ID.equals(engine)) return classes;
        return classes.stream()
                .filter(c -> c.indexOf('$') < 0 || !classes.contains(c.substring(0, c.indexOf('$'))))
                .toList();
    }

    /**
     * Whether a nested class runs in every build: TestNG's, which TestNG runs with its outer class
     * whatever it was given, under Maven as under Gradle; and one that says {@code @Nested}, which is
     * a test and no fixture. Jupiter runs that under its outer class when it is an inner one, and as a
     * class of its own when it is static, as Kotlin's is without {@code inner}.
     */
    private static boolean runs(TestDescriptor descriptor, ClassSource source) {
        if (TESTNG_ID.equals(descriptor.getUniqueId().getEngineId().orElse(""))) return true;
        try {
            for (Class<?> c = source.getJavaClass(); c.getEnclosingClass() != null; c = c.getEnclosingClass()) {
                if (!TestMethods.wears(c, "org.junit.jupiter.api.Nested")) return false;
            }
            return true;
        } catch (LinkageError | RuntimeException unloadable) {
            return false; // the engine found it: what it cannot load it says itself
        }
    }

    /** Whether the outermost class of {@code source}'s is run by JUnit 4's {@code Enclosed}, which runs its nested classes. */
    private static boolean enclosed(ClassSource source) {
        try {
            Class<?> outermost = source.getJavaClass();
            while (outermost.getEnclosingClass() != null) outermost = outermost.getEnclosingClass();
            for (Annotation a : outermost.getAnnotations()) {
                if (!a.annotationType().getName().equals("org.junit.runner.RunWith")) continue;
                Object runner = a.annotationType().getMethod("value").invoke(a);
                return runner instanceof Class<?> c && c.getName().equals("org.junit.experimental.runners.Enclosed");
            }
            return false;
        } catch (ReflectiveOperationException | LinkageError | RuntimeException unloadable) {
            return false; // the engine found it: what it cannot load it says itself
        }
    }
}
