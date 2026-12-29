// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import javax.tools.ToolProvider;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Nested;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.platform.engine.TestDescriptor;
import org.junit.platform.engine.TestSource;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.support.descriptor.AbstractTestDescriptor;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.EngineDescriptor;

/**
 * A nested class an engine reports as a class of its own is not run by default, as under Surefire:
 * a JUnit 3 suite's nested runner (a {@code TestCase} its outer {@code suite()} builds, with no
 * {@code TestCase(String)} constructor), a Jupiter example class a test launches itself.
 */
class MemberClassesTest {

    @Test
    void a_test_under_a_nested_class_vintage_reports_directly_is_excluded() {
        TestDescriptor test = testUnder("junit-vintage", "com.example.RegularFileTest$RegularFileTestRunner");
        assertThat(MemberClasses.apply(test).excluded()).isTrue();
    }

    @Test
    void a_test_under_a_top_level_class_runs() {
        TestDescriptor test = testUnder("junit-vintage", "com.example.RegularFileTest");
        assertThat(MemberClasses.apply(test).included()).isTrue();
    }

    @Test
    void a_nested_class_its_outer_runner_reports_runs() {
        // @RunWith(Enclosed.class): the members are children of the outer class's runner.
        TestDescriptor outer = testUnder("junit-vintage", "com.example.OuterTest");
        TestDescriptor inner = child(outer, "inner", ClassSource.from("com.example.OuterTest$Inner"), true);
        TestDescriptor test = child(inner, "m", null, false);
        assertThat(MemberClasses.apply(test).included()).isTrue();
    }

    @Test
    void a_static_nested_class_jupiter_reports_directly_is_excluded() {
        // mockito-junit-jupiter's StrictnessTest$StrictStubs: its outer test launches it and
        // expects it to fail; neither its Gradle includes nor Surefire's default take it.
        TestDescriptor test = testUnder("junit-jupiter", "com.example.StrictnessTest$StrictStubs");
        assertThat(MemberClasses.apply(test).excluded()).isTrue();
    }

    @Test
    void a_jupiter_nested_class_under_its_outer_class_runs() {
        TestDescriptor outer = testUnder("junit-jupiter", "com.example.OuterTest");
        TestDescriptor inner = child(outer, "nested-class", ClassSource.from("com.example.OuterTest$Inner"), true);
        TestDescriptor test = child(inner, "m", null, false);
        assertThat(MemberClasses.apply(test).included()).isTrue();
    }

    /** Kotlin's {@code @Nested class} without {@code inner}, which Jupiter runs as a class of its own. */
    @Test
    void a_static_class_that_says_nested_runs() {
        assertThat(MemberClasses.apply(testUnder("junit-jupiter", ClassSource.from(SaysNested.class)))
                        .included())
                .isTrue();
        assertThat(MemberClasses.apply(testUnder("junit-jupiter", ClassSource.from(SaysNothing.Within.class)))
                        .excluded())
                .isTrue();
    }

    @Nested
    @SuppressWarnings("ClassCanBeStatic")
    static class SaysNested {}

    static class SaysNothing {
        @Nested
        static class Within {}
    }

    /** TestNG runs a nested class with its outer one whatever it is given: without it its engine fails the run. */
    @Test
    void a_nested_class_of_testng_runs_once() {
        assertThat(MemberClasses.apply(testUnder("testng", "a.OuterTest$In")).included())
                .isTrue();
        assertThat(MemberClasses.apart("testng", List.of("a.OuterTest", "a.OuterTest$In", "a.Bare$In")))
                .containsExactly("a.OuterTest", "a.Bare$In");
        assertThat(MemberClasses.apart("junit-jupiter", List.of("a.OuterTest", "a.OuterTest$In")))
                .hasSize(2);
    }

    @Test
    void a_build_that_runs_nested_classes_keeps_them() {
        // guava: its Surefire <excludes> replace the default **/*$*, and Maven runs the nested
        // TestCase classes its includes match (--nested-classes, [java.test] nested-classes).
        TestDescriptor test = testUnder("junit-vintage", "com.google.common.base.FooTest$NestedTest");
        try {
            MemberClasses.keep(true);
            assertThat(MemberClasses.apply(test).included()).isTrue();
        } finally {
            MemberClasses.keep(false);
        }
        assertThat(MemberClasses.apply(test).excluded()).isTrue();
    }

    /**
     * Gradle hands the engines every class but these: the outer class's runner has run them. JUnit 4 is
     * not on this module's classpath, so the names the filter reads are compiled here.
     */
    @Test
    void a_nested_class_the_enclosed_runner_runs_is_not_run_again(@TempDir Path dir) throws Exception {
        Map<String, String> sources = Map.of(
                "org/junit/runner/RunWith.java",
                "package org.junit.runner; @java.lang.annotation.Retention(java.lang.annotation.RetentionPolicy.RUNTIME)"
                        + " public @interface RunWith { Class<?> value(); }",
                "org/junit/experimental/runners/Enclosed.java",
                "package org.junit.experimental.runners; public class Enclosed {}",
                "OuterTest.java",
                "@org.junit.runner.RunWith(org.junit.experimental.runners.Enclosed.class)"
                        + " class OuterTest { static class Inner {} }",
                "PlainTest.java",
                "class PlainTest { static class Inner {} }");
        List<String> args = new ArrayList<>(
                List.of("-proc:none", "-d", dir.resolve("classes").toString()));
        for (Map.Entry<String, String> e : sources.entrySet()) {
            Path file = dir.resolve("src").resolve(e.getKey());
            Files.createDirectories(file.getParent());
            args.add(Files.writeString(file, e.getValue()).toString());
        }
        assertThat(ToolProvider.getSystemJavaCompiler().run(null, null, null, args.toArray(String[]::new)))
                .isZero();
        try (URLClassLoader loader =
                new URLClassLoader(new URL[] {dir.resolve("classes").toUri().toURL()})) {
            MemberClasses.keep(true);
            ClassSource ran = ClassSource.from(loader.loadClass("OuterTest$Inner"));
            ClassSource own = ClassSource.from(loader.loadClass("PlainTest$Inner"));
            assertThat(MemberClasses.apply(testUnder("junit-vintage", ran)).excluded())
                    .isTrue();
            assertThat(MemberClasses.apply(testUnder("junit-vintage", own)).included())
                    .isTrue();
        } finally {
            MemberClasses.keep(false);
        }
    }

    @Test
    void the_runner_reads_nested_classes_from_its_arguments() {
        assertThat(TestRunner.Args.parse(new String[] {"--scan-classpath=x", "--results=r", "--nested-classes"})
                        .nestedClasses())
                .isTrue();
        assertThat(TestRunner.Args.parse(new String[] {"--scan-classpath=x", "--results=r"})
                        .nestedClasses())
                .isFalse();
    }

    /** A leaf test under a class the engine {@code engineId} reports directly. */
    private static TestDescriptor testUnder(String engineId, String className) {
        return testUnder(engineId, ClassSource.from(className));
    }

    private static TestDescriptor testUnder(String engineId, ClassSource source) {
        EngineDescriptor engine = new EngineDescriptor(UniqueId.forEngine(engineId), engineId);
        TestDescriptor cls = child(engine, "runner", source, true);
        return child(cls, "test", null, false);
    }

    private static TestDescriptor child(
            TestDescriptor parent, String segment, @Nullable TestSource source, boolean container) {
        TestDescriptor child = new Node(parent.getUniqueId().append(segment, segment), source, container);
        parent.addChild(child);
        return child;
    }

    private static final class Node extends AbstractTestDescriptor {
        private final boolean container;

        Node(UniqueId id, @Nullable TestSource source, boolean container) {
            super(id, id.getLastSegment().getValue(), source);
            this.container = container;
        }

        @Override
        public Type getType() {
            return container ? Type.CONTAINER : Type.TEST;
        }
    }
}
