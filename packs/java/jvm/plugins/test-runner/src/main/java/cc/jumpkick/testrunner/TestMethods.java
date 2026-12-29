// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.lang.annotation.Annotation;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The test methods a loaded class declares, by the annotation each wears, and what in a method's own
 * declaration keeps its framework from running it. Read by names alone, so it holds for every
 * release of the frameworks and where one is not on the test class path at all.
 */
final class TestMethods {

    /** The framework a method is a test of. */
    enum Kind {
        JUPITER,
        JUNIT4,
        JUNIT3,
        TESTNG
    }

    /** One test method, and whether its annotation takes a value for its result ({@code @TestFactory}). */
    record Declared(Method method, Kind kind, boolean factory) {}

    private static final String JUPITER = "org.junit.jupiter.api.";
    static final String JUNIT4_TEST = "org.junit.Test";
    static final String TESTNG_TEST = "org.testng.annotations.Test";
    private static final String TEST_CASE = "junit.framework.TestCase";

    /** What Jupiter calls around a test: an issue about one is of a method that is no test. */
    private static final Set<String> LIFECYCLE =
            Set.of(JUPITER + "BeforeEach", JUPITER + "AfterEach", JUPITER + "BeforeAll", JUPITER + "AfterAll");

    private final Map<Class<?>, List<Declared>> declared = new HashMap<>();
    private final Map<Class<? extends Annotation>, String> roots = new HashMap<>();
    /** The classes with a test switched off where it is written. */
    private final Set<Class<?>> off = new HashSet<>();

    /** The test methods {@code type} itself declares, those of its supertypes aside. */
    List<Declared> of(Class<?> type) {
        List<Declared> known = declared.get(type);
        if (known != null) return known;
        List<Declared> out = new ArrayList<>();
        boolean testCase = isTestCase(type);
        for (Method m : type.getDeclaredMethods()) {
            if (m.isSynthetic()) continue;
            Declared test = test(m, testCase);
            if (test != null) out.add(test);
        }
        declared.put(type, out);
        return out;
    }

    private @Nullable Declared test(Method m, boolean testCase) {
        for (Annotation a : m.getDeclaredAnnotations()) {
            String root = root(a.annotationType(), new HashSet<>());
            if (root.equals(JUNIT4_TEST)) return new Declared(m, Kind.JUNIT4, false);
            if (root.equals(TESTNG_TEST)) {
                if (!disabled(a)) return new Declared(m, Kind.TESTNG, false);
                off.add(m.getDeclaringClass());
                return null;
            }
            if (!root.isEmpty()) return new Declared(m, Kind.JUPITER, root.equals(JUPITER + "TestFactory"));
        }
        boolean named =
                testCase && Modifier.isPublic(m.getModifiers()) && m.getName().startsWith("test");
        return named && m.getParameterCount() == 0 ? new Declared(m, Kind.JUNIT3, false) : null;
    }

    /** The framework's own annotation {@code type} is or is composed of; empty for one of none. */
    private String root(Class<? extends Annotation> type, Set<Class<?>> seen) {
        String known = roots.get(type);
        if (known != null) return known;
        String root = "";
        String name = type.getName();
        if (name.equals(JUNIT4_TEST)
                || name.equals(TESTNG_TEST)
                || name.equals(JUPITER + "Test")
                || name.equals(JUPITER + "TestFactory")
                || name.equals(JUPITER + "TestTemplate")) {
            root = name;
        } else if (seen.add(type) && !name.startsWith("java.") && !name.startsWith("kotlin.")) {
            for (Annotation a : type.getDeclaredAnnotations()) {
                if (root.isEmpty()) root = root(a.annotationType(), seen);
            }
        }
        roots.put(type, root);
        return root;
    }

    /** TestNG's {@code enabled = false}: the test was switched off where it is written. */
    private static boolean disabled(Annotation testng) {
        try {
            return Boolean.FALSE.equals(
                    testng.annotationType().getMethod("enabled").invoke(testng));
        } catch (ReflectiveOperationException none) {
            return false;
        }
    }

    /** Every test method {@code type} has, its own and its supertypes' but {@code java.lang.Object}'s. */
    List<Declared> visible(Class<?> type) {
        List<Declared> out = new ArrayList<>();
        for (Class<?> t : lineage(type)) out.addAll(of(t));
        return out;
    }

    /** Whether {@code type} has tests, each switched off where it is written. */
    boolean switchedOff(Class<?> type) {
        return visible(type).isEmpty() && lineage(type).stream().anyMatch(off::contains);
    }

    /** {@code type}, its superclasses and their interfaces, the nearest first, each once. */
    static List<Class<?>> lineage(Class<?> type) {
        List<Class<?>> out = new ArrayList<>();
        for (Class<?> c = type; c != null && c != Object.class; c = c.getSuperclass()) out.add(c);
        for (int i = 0; i < out.size(); i++) {
            for (Class<?> face : out.get(i).getInterfaces()) if (!out.contains(face)) out.add(face);
        }
        out.removeIf(c -> c.getName().startsWith("java."));
        return out;
    }

    static boolean isTestCase(Class<?> type) {
        for (Class<?> c = type; c != null; c = c.getSuperclass())
            if (c.getName().equals(TEST_CASE)) return true;
        return false;
    }

    /** Whether {@code type} wears the annotation of the binary name {@code name}. */
    static boolean wears(Class<?> type, String name) {
        for (Annotation a : type.getAnnotations())
            if (a.annotationType().getName().equals(name)) return true;
        return false;
    }

    static boolean lifecycle(Method m) {
        for (Annotation a : m.getDeclaredAnnotations()) {
            if (LIFECYCLE.contains(a.annotationType().getName())) return true;
        }
        return false;
    }

    /** What in {@code test}'s declaration keeps its framework from running it; null when nothing does. */
    static @Nullable String fault(Declared test) {
        Method m = test.method();
        int modifiers = m.getModifiers();
        boolean testng = test.kind() == Kind.TESTNG;
        if (Modifier.isPrivate(modifiers) && !testng) return "private";
        if (Modifier.isStatic(modifiers) && !testng) return "static";
        if (test.kind() == Kind.JUNIT4 && !m.getName().startsWith("test") && isTestCase(m.getDeclaringClass())) {
            return "in a JUnit 3 TestCase, whose tests' names start with test";
        }
        if (m.getReturnType() == void.class || test.factory()) return null;
        Class<?>[] parameters = m.getParameterTypes();
        boolean suspends = parameters.length > 0
                && parameters[parameters.length - 1].getName().equals("kotlin.coroutines.Continuation");
        return suspends ? "a suspend function" : "returns a value";
    }

    /** {@code pkg.Type.name(ParameterType, …)}. */
    static String named(Method m) {
        StringBuilder out = new StringBuilder(m.getDeclaringClass().getName())
                .append('.')
                .append(m.getName())
                .append('(');
        for (int i = 0; i < m.getParameterCount(); i++) {
            out.append(i == 0 ? "" : ", ").append(m.getParameterTypes()[i].getSimpleName());
        }
        return out.append(')').toString();
    }
}
