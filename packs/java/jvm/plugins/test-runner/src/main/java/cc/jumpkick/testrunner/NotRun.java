// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import cc.jumpkick.testrunner.RefusedTests.Place;
import cc.jumpkick.testrunner.TestMethods.Declared;
import cc.jumpkick.testrunner.TestMethods.Kind;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Every test class and test method of a run's root that the run did not run, each with what a person
 * is to know: a green run holds no test that nobody ran. The classes are read once the run knows
 * what its engines found ({@link Claims}), by the annotations their methods wear ({@link
 * TestMethods}), and each test that is not among what was found is named: by what its engine said of
 * it, in the engine's words ({@link RefusedTests}), or else by what its declaration shows. Nothing
 * here reads those words, so it holds for a release that words them otherwise or says nothing.
 *
 * <p>What the build leaves out by name ({@code exclude-classes}, a suite's classes, {@code -S}), a
 * tag drops or the source switches off ({@code @Disabled}, TestNG's {@code enabled = false}) is none
 * of these. A class that cannot be loaded has failed the run before ({@link DiscoveryFailures}).
 */
final class NotRun {

    /** The run's warnings, by what each is about: a code of its own for the emitter. */
    record Warnings(List<String> refused, List<String> junit4, List<String> unclaimed) {}

    private static final String NESTED = "org.junit.jupiter.api.Nested";
    private static final String RUN_WITH = "org.junit.runner.RunWith";

    private final Path root;
    private final ClassSelection selection;
    private final ClassByClass.Engines engines;
    private final Claims claims;
    private final Set<String> found;
    private final ClassLoader loader;
    private final TestMethods methods = new TestMethods();

    /** The loaded classes the run names, by binary name; one that cannot be loaded is none. */
    private final Map<String, Class<?>> classes = new LinkedHashMap<>();

    /** The classes under the root, named by the run or not, once one is asked for ({@link #extended}). */
    private final List<Class<?>> everyClass = new ArrayList<>();

    /** The issues that are said, or are about a test that ran. */
    private final Set<Place> settled = new HashSet<>();
    /** The classes named already, whose nested classes and own methods need no word more. */
    private final Set<Class<?>> named = new HashSet<>();

    private final Set<String> messages = new LinkedHashSet<>();
    private final Set<String> faulty = new LinkedHashSet<>();
    private final Set<String> noEngine = new LinkedHashSet<>();
    private final Set<String> fourth = new LinkedHashSet<>();
    private final Set<String> nested = new LinkedHashSet<>();
    private final Set<String> unextended = new LinkedHashSet<>();

    /** {@code found} are the classes the run lists. */
    NotRun(
            Path root,
            ClassSelection selection,
            ClassByClass.Engines engines,
            Claims claims,
            Set<String> found,
            ClassLoader loader) {
        this.root = root;
        this.selection = selection;
        this.engines = engines;
        this.claims = claims;
        this.found = found;
        this.loader = loader;
    }

    /** The warnings; {@code empty} is whether the run found no test at all, which it says by itself. */
    Warnings warnings(boolean empty) {
        // Later Platforms say it of a class in a method: loading the thousands of a large root is spared.
        boolean told = loader.getResource("org/junit/platform/engine/DiscoveryIssue.class") != null;
        for (String name : told ? selection.names(root) : selection.all(root)) {
            Class<?> type = load(name);
            if (type != null) classes.put(name, type);
        }
        for (Class<?> type : classes.values()) if (ran(type)) methodsOf(type);
        for (Class<?> type : classes.values()) if (!ran(type) || guessed(type)) unclaimed(type);
        claims.refused.said().keySet().forEach(this::issue);

        List<String> out = new ArrayList<>(messages);
        refused(out, faulty, "a test was", "tests were", "");
        refused(out, noEngine, "a test was", "tests were", "; no engine on the test class path runs them");
        refused(out, nested, "a nested test class was", "nested test classes were", NESTED_REMEDY);
        refused(
                out,
                unextended,
                "an abstract test class was",
                "abstract test classes were",
                "; no class of these tests extends " + (unextended.size() == 1 ? "it" : "them"));
        Claims.Unrun unrun =
                empty ? new Claims.Unrun(List.of(), List.of()) : claims.unrun(root, selection, engines, found, loader);
        fourth.addAll(unrun.junit4());
        List<String> others = unrun.others().stream()
                .filter(name -> classes.get(name) == null || !settledClass(classes.get(name)))
                .toList();
        return new Warnings(
                out,
                fourth.isEmpty() ? List.of() : List.of(Claims.junit4Message(List.copyOf(fourth))),
                others.isEmpty()
                        ? List.of()
                        : List.of(Claims.message(others, EngineAdvice.commands(root, others, loader))));
    }

    private static final String NESTED_REMEDY = "; jk leaves static nested classes out, as Maven does: an inner class"
            + " with @Nested runs, and nested-classes = true in [java.test] runs them all";

    private static void refused(List<String> out, Set<String> what, String one, String many, String why) {
        if (what.isEmpty()) return;
        out.add((what.size() == 1 ? one : what.size() + " " + many) + " not run: " + Claims.named(List.copyOf(what))
                + why);
    }

    private boolean ran(Class<?> type) {
        return claims.ran(type.getName()) || found.contains(type.getName());
    }

    /** Whether a list names {@code type} for Vintage, by its words alone ({@link VintageNames}). */
    private boolean guessed(Class<?> type) {
        return !claims.ran(type.getName()) && methods.visible(type).stream().allMatch(NotRun::old);
    }

    private static boolean old(Declared test) {
        return test.kind() == Kind.JUNIT4 || test.kind() == Kind.JUNIT3;
    }

    /** Whether {@code type}, which no engine claims, is named already, or all its tests are switched off. */
    private boolean settledClass(Class<?> type) {
        return named.contains(type) || methods.switchedOff(type);
    }

    private @Nullable Class<?> load(String name) {
        try {
            Class<?> type = Class.forName(name, false, loader);
            methods.visible(type);
            type.getEnclosingClass();
            return type;
        } catch (ClassNotFoundException | LinkageError | TypeNotPresentException unloadable) {
            return null;
        }
    }

    /** The test methods of {@code type}, a class that ran, that were not among what was found in it. */
    private void methodsOf(Class<?> type) {
        for (Declared test : methods.visible(type)) {
            Method m = test.method();
            Place here = place(type, m);
            Place declared = place(m.getDeclaringClass(), m);
            if (claims.found(here) || claims.found(declared)) {
                settled.add(declared);
                continue;
            }
            Method over = override(type, m);
            if (over != null) {
                if (methods.of(over.getDeclaringClass()).stream()
                        .noneMatch(t -> t.method().equals(over))) {
                    faulty.add(TestMethods.named(over) + " (without the @Test of the method it overrides)");
                }
                continue;
            }
            if (Modifier.isAbstract(m.getModifiers())) continue;
            String fault = TestMethods.fault(test);
            switch (test.kind()) {
                case JUNIT3, JUNIT4 -> {
                    if (!engines.vintage()) {
                        if (test.kind() == Kind.JUNIT4) fourth.add(TestMethods.named(m));
                    } else if (fault != null && TestMethods.isTestCase(type)) {
                        fault(test, fault);
                    } else if (test.kind() == Kind.JUNIT4
                            && !guessed(type)
                            && !Modifier.isPublic(type.getModifiers())) {
                        fault(test, NOT_PUBLIC);
                    }
                }
                case TESTNG -> of(test, "testng", fault);
                case JUPITER -> of(test, "junit-jupiter", fault);
            }
        }
    }

    private static final String NOT_PUBLIC = "JUnit 4 runs public classes alone";

    private void of(Declared test, String engine, @Nullable String fault) {
        if (engines.others().contains(engine)) fault(test, fault);
        else noEngine.add(TestMethods.named(test.method()));
    }

    /** Names a test method: in its engine's words, or by its {@code fault}. */
    private void fault(Declared test, @Nullable String fault) {
        Method m = test.method();
        Place place = place(m.getDeclaringClass(), m);
        if (say(place, "returns a value".equals(fault) ? VOID : "")) return;
        faulty.add(TestMethods.named(m) + (fault == null ? "" : " (" + fault + ")"));
    }

    private static final String VOID = " Declare it void (in Kotlin a body in braces, or `: Unit`).";

    /** Says the issues about {@code place}, if there are any, each with {@code hint} after it. */
    private boolean say(Place place, String hint) {
        Set<String> issues = claims.refused.said().get(place);
        if (issues == null) return false;
        settled.add(place);
        for (String issue : issues) messages.add(issue + hint);
        return true;
    }

    /** The method of {@code type}, or of a supertype before {@code m}'s, that overrides {@code m}. */
    private static @Nullable Method override(Class<?> type, Method m) {
        if (Modifier.isPrivate(m.getModifiers()) || Modifier.isStatic(m.getModifiers())) return null;
        for (Class<?> c : TestMethods.lineage(type)) {
            if (c == m.getDeclaringClass()) return null;
            for (Method o : c.getDeclaredMethods()) {
                if (!o.isSynthetic()
                        && !Modifier.isPrivate(o.getModifiers())
                        && o.getName().equals(m.getName())
                        && Arrays.equals(o.getParameterTypes(), m.getParameterTypes())) return o;
            }
        }
        return null;
    }

    private static Place place(Class<?> type, Method m) {
        return new Place(type.getName(), m.getName(), RefusedTests.parameters(m.getParameterTypes()));
    }

    /** Names {@code type}, no test of which was found, if it has any. */
    private void unclaimed(Class<?> type) {
        boolean within = type.isAnonymousClass() || type.isLocalClass();
        List<Declared> tests = within ? methods.of(type) : methods.visible(type);
        if (tests.isEmpty() || enclosed(type)) return;
        boolean old = tests.stream().allMatch(NotRun::old);
        boolean top = !within && type.getEnclosingClass() == null;
        if (old && !engines.vintage() && top) return; // JUnit 4's own warning
        if (type.isInterface() || Modifier.isAbstract(type.getModifiers())) {
            if (!extended(type) && !say(type)) unextended.add(type.getName());
            named.add(type);
        } else if (say(type)) {
            named.add(type);
        } else if (within) {
            name(type, "in a method");
        } else if (top && old) {
            if (!Modifier.isPublic(type.getModifiers())) name(type, NOT_PUBLIC);
        } else if (top || wears(type)) {
            if (tests.stream().allMatch(t -> TestMethods.fault(t) != null)) {
                named.add(type);
                for (Declared t : tests) fault(t, TestMethods.fault(t));
            } else if (!top) {
                name(type, null);
            }
        } else if (Modifier.isPrivate(type.getModifiers())) {
            name(type, "private");
        } else if (!Modifier.isStatic(type.getModifiers())) {
            name(type, "an inner class without @Nested");
        } else if (old && engines.vintage() && !Modifier.isPublic(type.getModifiers()) && MemberClasses.kept()) {
            name(type, NOT_PUBLIC);
        } else {
            named.add(type);
            nested.add(type.getName());
        }
    }

    private void name(Class<?> type, @Nullable String why) {
        named.add(type);
        faulty.add(type.getName() + (why == null ? "" : " (" + why + ")"));
    }

    private boolean say(Class<?> type) {
        return say(new Place(type.getName(), null, null), "");
    }

    private static boolean wears(Class<?> type) {
        return TestMethods.wears(type, NESTED);
    }

    /**
     * Whether a class around {@code type} says all there is to say: one that is named itself, or a
     * JUnit 4 or 3 one that builds the tests of its nested classes ({@code @RunWith}, {@code suite()}).
     */
    private boolean enclosed(Class<?> type) {
        for (Class<?> outer = type.getEnclosingClass(); outer != null; outer = outer.getEnclosingClass()) {
            if (!ran(outer)) unclaimed(outer);
            if (named.contains(outer) || TestMethods.wears(outer, RUN_WITH) || builds(outer)) return true;
        }
        return false;
    }

    private static boolean builds(Class<?> type) {
        return Arrays.stream(type.getDeclaredMethods())
                .anyMatch(m -> m.getName().equals("suite")
                        && m.getParameterCount() == 0
                        && m.getReturnType().getName().equals("junit.framework.Test"));
    }

    /** Whether a concrete class under the root, one the run does not name too, is a {@code type}. */
    private boolean extended(Class<?> type) {
        if (everyClass.isEmpty()) {
            for (String name : new ClassSelection(null).names(root)) {
                Class<?> any = classes.containsKey(name) ? classes.get(name) : load(name);
                if (any != null) everyClass.add(any);
            }
        }
        return everyClass.stream().anyMatch(c -> c != type && type.isAssignableFrom(c) && concrete(c));
    }

    private static boolean concrete(Class<?> type) {
        return !type.isInterface() && !Modifier.isAbstract(type.getModifiers());
    }

    /** Says an issue about {@code place} that no test above was the subject of, unless what it is about ran. */
    private void issue(Place place) {
        if (settled.contains(place) || claims.found(place)) return;
        Class<?> type = classes.get(place.type());
        if (type != null && (named.contains(type) || enclosed(type))) return;
        if (place.method() == null) {
            boolean ran = type != null && classes.values().stream().anyMatch(c -> ran(c) && type.isAssignableFrom(c));
            if (claims.ran(place.type()) || ran) return;
        } else if (type != null) {
            for (Method m : type.getDeclaredMethods()) {
                if (place(type, m).equals(place) && TestMethods.lifecycle(m)) return;
            }
        }
        say(place, "");
    }
}
