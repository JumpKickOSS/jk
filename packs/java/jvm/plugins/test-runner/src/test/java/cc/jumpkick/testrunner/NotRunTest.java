// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeSet;
import java.util.stream.Stream;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;

/**
 * Every way a test class or method under a test root can end up not run: each runs, or fails, or a
 * warning names it. Each row holds what Gradle 9.7.1 and Surefire 3.5.6 did with the same source on
 * 2026-12-29, on JUnit 5.8.2, 5.11.4, 5.12.2, 5.13.0, 5.13.4, 5.14.0, 5.14.5 and 6.0.0 to 6.1.3 (a static
 * {@code @Nested} class did not run on Gradle with 5.13.0 alone). The classes are compiled here: one
 * of this module's own would be left out of its suite.
 */
class NotRunTest {

    /** What became of a row's {@code t}: a case that ran, passed or failed, or none. */
    private enum Did {
        RAN,
        FAILED,
        NOT
    }

    /**
     * @param type the class {@code t} is a test of
     * @param gradle whether Gradle ran it, and {@code surefire} whether Surefire did
     * @param said what the warning that names it holds, null where it runs
     */
    private record Row(
            String name,
            String source,
            String type,
            Did gradle,
            Did surefire,
            Did jk,
            @Nullable String said) {
        @Override
        public String toString() {
            return name;
        }
    }

    private static Row runs(String name, String type, String source) {
        return new Row(name, source, type, Did.RAN, Did.RAN, Did.RAN, null);
    }

    private static Row fails(String name, String type, String source) {
        return new Row(name, source, type, Did.FAILED, Did.FAILED, Did.FAILED, null);
    }

    private static Row left(String name, String type, String source, String said) {
        return new Row(name, source, type, Did.NOT, Did.NOT, Did.NOT, said);
    }

    private static final String STATIC_NESTED = "nested-classes = true in [java.test] runs them all";
    private static final String EXTENDS = "no class of these tests extends";

    static Stream<Row> rows() {
        return Stream.of(
                runs("a class", "Plain", "class Plain { @Test void t() {} }"),
                runs("a record", "Rec", "record Rec() { @Test void t() {} }"),
                fails("a record with a component", "RecArg", "record RecArg(int a) { @Test void t() {} }"),
                fails("an enum", "En", "enum En { A; @Test void t() {} }"),
                fails(
                        "a class that fails as it starts",
                        "Init",
                        "class Init { static int x = 1 / Integer.parseInt(\"0\"); @Test void t() {} }"),
                fails("two constructors", "Two", "class Two { Two() {} Two(int a) {} @Test void t() {} }"),
                runs("a second class of a file", "Second", "class First {} class Second { @Test void t() {} }"),
                runs("@Nested", "Inner$In", "class Inner { @Nested class In { @Test void t() {} } }"),
                // Surefire leaves every nested class out that JUnit does not run with its outer one.
                new Row(
                        "a static @Nested class",
                        "class StaticNested { @Test void top() {} @Nested static class In { @Test void t() {} } }",
                        "StaticNested$In",
                        Did.RAN,
                        Did.NOT,
                        Did.RAN,
                        null),
                new Row(
                        "a static @Nested class alone",
                        "class OnlyStatic { @Nested static class In { @Test void t() {} } }",
                        "OnlyStatic$In",
                        Did.RAN,
                        Did.NOT,
                        Did.RAN,
                        null),
                new Row(
                        "a @Nested class of an interface, which is static",
                        "interface Face { @Nested class In { @Test void t() {} } } class FaceImpl implements Face {}",
                        "Face$In",
                        Did.RAN,
                        Did.NOT,
                        Did.RAN,
                        null),
                new Row(
                        "a static nested class",
                        "class Plain2 { @Test void top() {} static class In { @Test void t() {} } }",
                        "Plain2$In",
                        Did.RAN,
                        Did.NOT,
                        Did.NOT,
                        STATIC_NESTED),
                new Row(
                        "a static nested class that inherits its tests",
                        "class Heir { static class In extends Plain {} }",
                        "Heir$In",
                        Did.RAN,
                        Did.NOT,
                        Did.NOT,
                        STATIC_NESTED),
                left(
                        "a private static nested class",
                        "Priv$In",
                        "class Priv { @Test void top() {} private static class In { @Test void t() {} } }",
                        "Priv$In"),
                left(
                        "a private @Nested class",
                        "PrivNested$In",
                        "class PrivNested { @Test void top() {} @Nested private class In { @Test void t() {} } }",
                        "PrivNested$In"),
                left(
                        "an abstract @Nested class",
                        "AbsNested$In",
                        "class AbsNested { @Test void top() {} @Nested abstract class In { @Test void t() {} } }",
                        EXTENDS),
                left(
                        "a @Nested class of nothing that runs",
                        "Hollow$In",
                        "class Hollow { @Test void top() {} @Nested class In { @Test int t() { return 1; } } }",
                        "Hollow$In.t()"),
                left(
                        "an inner class without @Nested",
                        "Bare$In",
                        "class Bare { @Test void top() {} class In { @Test void t() {} } }",
                        "Bare$In"),
                left(
                        "an inner class without @Nested, alone",
                        "BareOnly$In",
                        "class BareOnly { class In { @Test void t() {} } }",
                        "BareOnly$In"),
                left(
                        "a class in a method",
                        "Loc$1L",
                        "class Loc { @Test void top() { class L { @Test void t() {} } } }",
                        "Loc$1L"),
                left(
                        "an anonymous class",
                        "Anon$1",
                        "class Anon { @Test void top() { new Object() { @Test void t() {} }; } }",
                        "Anon$1"),
                left("an abstract class", "Abs", "abstract class Abs { @Test void t() {} }", EXTENDS),
                runs("an inherited test", "Sub", "abstract class Base { @Test void t() {} } class Sub extends Base {}"),
                left("an interface", "Alone", "interface Alone { @Test default void t() {} }", EXTENDS),
                runs(
                        "an interface's default method",
                        "Impl",
                        "interface Contract { @Test default void t() {} } class Impl implements Contract {}"),
                left(
                        "an abstract test method, implemented without its annotation",
                        "Filled",
                        "abstract class Blank { @Test abstract void t(); }"
                                + " class Filled extends Blank { @Override void t() {} @Test void ok() {} }",
                        "Filled.t() (without the @Test of the method it overrides)"),
                left(
                        "a test overridden without its annotation",
                        "Over",
                        "abstract class Under { @Test void t() {} }"
                                + " class Over extends Under { @Override void t() {} @Test void ok() {} }",
                        "Over.t() (without the @Test of the method it overrides)"),
                left(
                        "a private method",
                        "PrivMethod",
                        "class PrivMethod { @Test void ok() {} @Test private void t() {} }",
                        "PrivMethod.t()"),
                left(
                        "a private method of a superclass",
                        "SubOfPriv",
                        "abstract class PrivBase { @Test private void t() {} }"
                                + " class SubOfPriv extends PrivBase { @Test void ok() {} }",
                        "PrivBase.t()"),
                left(
                        "a static method",
                        "StaticMethod",
                        "class StaticMethod { @Test void ok() {} @Test static void t() {} }",
                        "StaticMethod.t()"),
                left(
                        "a method that returns a value",
                        "Returns",
                        "class Returns { @Test void ok() {} @Test int t() { return 1; } }",
                        "Declare it void"),
                left(
                        "no method that JUnit runs",
                        "OnlyRefused",
                        "class OnlyRefused { @Test private void t() {} }",
                        "OnlyRefused.t()"),
                left(
                        "a factory of nothing",
                        "Factory",
                        "class Factory { @Test void ok() {} @TestFactory void t() {} }",
                        "Factory.t()"),
                left(
                        "a composed annotation",
                        "Composed",
                        "@Retention(RetentionPolicy.RUNTIME) @Test @interface Quick {}"
                                + " class Composed { @Quick void ok() {} @Quick private void t() {} }",
                        "Composed.t()"),
                fails(
                        "a parameterized test with no source",
                        "NoSource",
                        "class NoSource { @ParameterizedTest void t(int a) {} }"),
                fails("a template with no provider", "Template", "class Template { @TestTemplate void t() {} }"),
                left(
                        "a JUnit 4 test in a Jupiter class",
                        "Mixed",
                        "class Mixed { @Test void ok() {} @org.junit.Test public void t() {} }",
                        "no engine on the test class path runs JUnit 4"),
                left(
                        "a TestNG test in a Jupiter class",
                        "MixedNg",
                        "class MixedNg { @Test void ok() {} @org.testng.annotations.Test public void t() {} }",
                        "no engine on the test class path runs them"));
    }

    private static final String HEAD = "import java.lang.annotation.*; import org.junit.jupiter.api.*;"
            + " import org.junit.jupiter.api.Test; import org.junit.jupiter.params.*;\n";

    /** The annotations of frameworks that are not on this module's class path. */
    private static final Map<String, String> STUBS = Map.of(
            "org/junit/Test.java",
            "package org.junit; import java.lang.annotation.*;"
                    + " @Retention(RetentionPolicy.RUNTIME) public @interface Test {}",
            "org/testng/annotations/Test.java",
            "package org.testng.annotations; import java.lang.annotation.*;"
                    + " @Retention(RetentionPolicy.RUNTIME) public @interface Test { boolean enabled() default true; }");

    private static final List<String> ran = new ArrayList<>();
    private static final List<String> said = new ArrayList<>();
    private static final List<String> listed = new ArrayList<>();

    /** One run of every row, as a suite of them all. */
    @BeforeAll
    static void run(@TempDir Path tmp) throws Exception {
        Path root = compiled(tmp, rows().map(Row::source).toList(), STUBS);
        assertThat(launched(root, ran, said)).isEqualTo(1);
        List<String> none = new ArrayList<>();
        in(root, () -> LauncherPath.runListOnly(root, null, List.of(), TagFilters.NONE, 0, events(none, listed)));
    }

    @AfterAll
    static void forget() {
        for (List<String> l : List.of(ran, said, listed)) l.clear();
    }

    @ParameterizedTest
    @MethodSource("rows")
    void itRunsOrFailsOrIsNamed(Row row) {
        String failed = "FAILED " + row.type();
        Did did = ran.contains("SUCCESSFUL " + row.type() + "#t")
                ? Did.RAN
                : ran.contains(failed + "#t") || ran.contains(failed + "#") ? Did.FAILED : Did.NOT;
        assertThat(did).as("cases %s", ran).isEqualTo(row.jk());
        if (row.said() == null) {
            assertThat(said).as("what runs is not said").noneMatch(w -> w.contains(row.type() + ".t()"));
        } else {
            String named = row.said().contains(".") || row.said().contains("$") ? row.said() : row.type();
            assertThat(said).anyMatch(w -> w.contains(row.said()) && w.contains(named.replace(EXTENDS, row.type())));
        }
        // jk runs no less than Surefire does, and no less than Gradle does without a word.
        if (row.surefire() != Did.NOT) assertThat(did).isEqualTo(row.surefire());
        if (row.gradle() != Did.NOT && did == Did.NOT) assertThat(row.said()).isEqualTo(STATIC_NESTED);
    }

    /** A split suite's list says what one JVM says. */
    @Test
    void theListSaysTheSame() {
        assertThat(new TreeSet<>(listed)).isEqualTo(new TreeSet<>(said));
    }

    /** What a selection or an exclusion leaves out is not said. */
    @Test
    void aRunOfNamedClassesSaysOnlyTheirs(@TempDir Path tmp) throws Exception {
        Path root = compiled(tmp, rows().map(Row::source).toList(), STUBS);
        List<String> warnings = new ArrayList<>();
        in(
                root,
                () -> LauncherPath.runOneShot(
                        root,
                        "^(Under|Abs|Plain2(\\$.*)?)$",
                        List.of(),
                        TagFilters.NONE,
                        0,
                        events(new ArrayList<>(), warnings)));
        assertThat(warnings).hasSize(2).anyMatch(w -> w.contains("Plain2$In")).anyMatch(w -> w.contains(" Abs;"));
    }

    /**
     * A class whose discovery throws, beside one that runs: the scan drops it in silence, its other
     * tests with it. Jupiter throws like this for a Kotlin {@code suspend} test without kotlin-reflect.
     */
    @Test
    void aClassAnEngineCannotDiscoverFailsTheRunWithItsCause(@TempDir Path tmp) throws Exception {
        String annotation = "@Retention(RetentionPolicy.RUNTIME) @interface ";
        Path root = compiled(
                tmp,
                List.of(
                        "class Fine { @Test void t() {} }",
                        annotation + "Mark {} " + annotation + "Work {}",
                        "class Throws { @Test void ordinary() { throw new AssertionError(); } @Mark @Work @Test void t() {} }"),
                Map.of());
        // The method then says @Mark twice, and the JVM throws at whoever reads its annotations.
        Path file = root.resolve("Throws.class");
        String bytes = Files.readString(file, StandardCharsets.ISO_8859_1);
        Files.writeString(file, bytes.replace("LWork;", "LMark;"), StandardCharsets.ISO_8859_1);
        ByteArrayOutputStream err = new ByteArrayOutputStream();
        PrintStream before = System.err;
        List<String> cases = new ArrayList<>();
        try {
            System.setErr(new PrintStream(err, true, StandardCharsets.UTF_8));
            assertThat(launched(root, cases, new ArrayList<>())).isEqualTo(70);
        } finally {
            System.setErr(before);
        }
        assertThat(cases).isEmpty();
        assertThat(err.toString(StandardCharsets.UTF_8))
                .contains("test discovery failed: 1 class could not be loaded during discovery: Throws")
                .contains("caused by: ")
                .contains("AnnotationFormatError");
    }

    private static int launched(Path root, List<String> cases, List<String> warnings) throws Exception {
        int[] exit = new int[1];
        in(
                root,
                () -> exit[0] = LauncherPath.runOneShot(
                        root, null, List.of(), TagFilters.NONE, 0, events(cases, warnings), false));
        return exit[0];
    }

    private static void in(Path root, Runnable run) throws IOException {
        ClassLoader before = Thread.currentThread().getContextClassLoader();
        try (URLClassLoader loader = new URLClassLoader(new URL[] {root.toUri().toURL()}, before)) {
            Thread.currentThread().setContextClassLoader(loader);
            run.run();
        } finally {
            Thread.currentThread().setContextClassLoader(before);
        }
    }

    private static Path compiled(Path tmp, List<String> sources, Map<String, String> stubs) throws IOException {
        Path root = Files.createDirectories(tmp.resolve("classes"));
        List<String> args = new ArrayList<>(
                List.of("-proc:none", "-nowarn", "-d", root.toString(), "-cp", System.getProperty("java.class.path")));
        for (int i = 0; i < sources.size(); i++) {
            args.add(Files.writeString(tmp.resolve("Row" + i + ".java"), HEAD + sources.get(i))
                    .toString());
        }
        for (Map.Entry<String, String> stub : stubs.entrySet()) {
            Path file = tmp.resolve("stubs").resolve(stub.getKey());
            Files.createDirectories(file.getParent());
            args.add(Files.writeString(file, stub.getValue()).toString());
        }
        int exit = Objects.requireNonNull(ToolProvider.getSystemJavaCompiler())
                .run(null, null, null, args.toArray(String[]::new));
        assertThat(exit).isZero();
        return root;
    }

    /** Each ended case as {@code STATUS Class#method}, and each warning's message. */
    private static EventWriter events(List<String> cases, List<String> warnings) {
        return new EventWriter() {
            @Override
            public void write(EventType type, Map<String, Object> payload) {
                if (type == EventType.WARNING) warnings.add(String.valueOf(payload.get("message")));
                if (type != EventType.FINISHED) return;
                String method = String.valueOf(payload.getOrDefault("testMethod", ""));
                int open = method.indexOf('(');
                cases.add(payload.get("status") + " " + payload.get("testClass") + "#"
                        + (open < 0 ? method : method.substring(0, open)));
            }

            @Override
            public void close() {}
        };
    }
}
