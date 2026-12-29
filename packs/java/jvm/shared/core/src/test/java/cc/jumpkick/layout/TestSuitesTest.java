// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.TestSelection;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.SuiteSettings;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TestSuitesTest {

    @Test
    void discover_default_and_integration_simple(@TempDir Path tmp) throws Exception {
        Files.createDirectories(tmp.resolve("test/src"));
        Files.writeString(tmp.resolve("test/src/FooTest.java"), "class FooTest {}");
        Files.createDirectories(tmp.resolve("integration/src"));
        Files.writeString(tmp.resolve("integration/src/SlowIT.java"), "class SlowIT {}");
        assertThat(TestSuites.discover(tmp, true)).containsExactly("test", "integration");
    }

    /** A directory the root's {@code [workspace] members} lists is a member, never a suite of the root. */
    @Test
    void a_workspace_member_with_sources_is_not_a_suite_of_the_root(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), "[workspace]\nmembers = [\"engine\"]\n");
        Files.createDirectories(tmp.resolve("test/src"));
        Files.writeString(tmp.resolve("test/src/FooTest.java"), "class FooTest {}");
        Files.createDirectories(tmp.resolve("engine/src"));
        Files.writeString(tmp.resolve("engine/jk.toml"), "name = \"engine\"\n");
        Files.writeString(tmp.resolve("engine/src/E.java"), "class E {}");
        Files.createDirectories(tmp.resolve("integration/src"));
        Files.writeString(tmp.resolve("integration/src/SlowIT.java"), "class SlowIT {}");

        assertThat(TestSuites.discover(tmp, true)).containsExactly("test", "integration");
    }

    @Test
    void selection_default_is_test_suite() {
        var r = TestSelection.DEFAULT.resolve(List.of("test", "integration"));
        assertThat(r.suites()).containsExactly("test");
        assertThat(r.ok()).isTrue();
    }

    @Test
    void selection_all_returns_discovered() {
        var r = TestSelection.of(List.of(), true, List.of(), List.of()).resolve(List.of("test", "integration"));
        assertThat(r.suites()).containsExactly("test", "integration");
    }

    @Test
    void selection_unknown_suite_reports_missing() {
        var r = TestSelection.of(List.of("nope"), false, List.of(), List.of()).resolve(List.of("test"));
        assertThat(r.ok()).isFalse();
        assertThat(r.missing()).containsExactly("nope");
    }

    @Test
    void gate_includes_integration_when_discovered() {
        var r = TestSelection.of(TestSuites.GUARD_SUITES, false, List.of(), List.of(), true, false, false)
                .resolve(List.of("test", "integration"));
        assertThat(r.ok()).isTrue();
        assertThat(r.suites()).containsExactly("test", "integration");
    }

    @Test
    void gate_skips_missing_integration() {
        var r = TestSelection.of(TestSuites.GUARD_SUITES, false, List.of(), List.of(), true, false, false)
                .resolve(List.of("test"));
        assertThat(r.ok()).isTrue();
        assertThat(r.suites()).containsExactly("test");
    }

    @Test
    void gate_without_integration_dir_is_the_default_suite() {
        var r = TestSelection.of(TestSuites.GUARD_SUITES, false, List.of(), List.of(), true, false, false)
                .resolve(List.of());
        assertThat(r.ok()).isTrue();
        assertThat(r.suites()).containsExactly("test");
    }

    @Test
    void explicit_integration_suite_still_errors_when_absent() {
        var r = TestSelection.of(List.of("integration"), false, List.of(), List.of())
                .resolve(List.of("test"));
        assertThat(r.ok()).isFalse();
        assertThat(r.missing()).containsExactly("integration");
    }

    @Test
    void traditional_layout_discover(@TempDir Path tmp) throws Exception {
        Path testJava = tmp.resolve("src/test/java");
        Files.createDirectories(testJava);
        Files.writeString(testJava.resolve("UTest.java"), "class UTest {}");
        Path intJava = tmp.resolve("src/integration/java");
        Files.createDirectories(intJava);
        Files.writeString(intJava.resolve("ITest.java"), "class ITest {}");
        assertThat(TestSuites.discover(tmp, false)).containsExactly("test", "integration");
    }

    @Test
    void a_class_suite_is_available_and_compiles_the_default_suites_roots(@TempDir Path tmp) throws Exception {
        Files.createDirectories(tmp.resolve("src/test/java"));
        Files.writeString(tmp.resolve("src/test/java/FooTest.java"), "class FooTest {}");
        Map<String, DeclaredSuite> patterns = Map.of("integration", DeclaredSuite.ofClasses(List.of("*IT")));

        assertThat(TestSuites.available(tmp, false, patterns)).containsExactly("test", "integration");
        assertThat(TestSuites.available(tmp, false, Map.of())).containsExactly("test");
        assertThat(TestSuites.compiled(tmp, false, List.of("integration"), patterns))
                .as("no directory of its own: the default suite's roots alone, the key a plain run compiles")
                .containsExactly("test");
        assertThat(TestSuites.compiled(tmp, false, List.of("test", "integration"), patterns))
                .containsExactly("test");
        assertThat(TestSuites.compiled(tmp, false, List.of("integration"), Map.of()))
                .as("a directory suite compiles with the guard's suites: one tree for every verb")
                .containsExactly("test", "integration");

        Files.createDirectories(tmp.resolve("src/integration/java"));
        Files.writeString(tmp.resolve("src/integration/java/StackIT.java"), "class StackIT {}");
        assertThat(TestSuites.available(tmp, false, patterns)).containsExactly("test", "integration");
        assertThat(TestSuites.compiled(tmp, false, List.of("integration"), patterns))
                .containsExactly("test", "integration");
    }

    @Test
    void a_tag_suite_compiles_every_suite_directory_since_its_tests_may_sit_in_any(@TempDir Path tmp) throws Exception {
        Files.createDirectories(tmp.resolve("src/test/java"));
        Files.writeString(tmp.resolve("src/test/java/FooTest.java"), "class FooTest {}");
        Files.createDirectories(tmp.resolve("src/e2e/java"));
        Files.writeString(tmp.resolve("src/e2e/java/CheckoutE2e.java"), "class CheckoutE2e {}");
        Map<String, DeclaredSuite> tiers = Map.of("slow", DeclaredSuite.ofTags(List.of("slow")));

        assertThat(TestSuites.available(tmp, false, tiers)).containsExactly("test", "e2e", "slow");
        assertThat(TestSuites.compiled(tmp, false, List.of("slow"), tiers)).containsExactly("test", "e2e");
        assertThat(TestSuites.compiled(tmp, false, List.of("test"), tiers))
                .as("the default suite alone still compiles alone")
                .containsExactly("test");
    }

    @Test
    void all_leaves_an_explicit_suite_out_and_naming_it_runs_it(@TempDir Path tmp) throws Exception {
        Files.createDirectories(tmp.resolve("src/test/java"));
        Files.writeString(tmp.resolve("src/test/java/FooTest.java"), "class FooTest {}");
        Map<String, DeclaredSuite> suites = new LinkedHashMap<>();
        suites.put("integration", DeclaredSuite.ofTags(List.of("integration")));
        suites.put(
                "live", new DeclaredSuite(List.of(), List.of("live"), List.of(), List.of(), SuiteSettings.NONE, true));

        assertThat(TestSuites.resolve(TestSelection.of(List.of(), true, List.of(), List.of()), tmp, false, suites)
                        .suites())
                .containsExactly("test", "integration");
        assertThat(TestSuites.resolve(
                                TestSelection.of(List.of("live"), false, List.of(), List.of()), tmp, false, suites)
                        .suites())
                .containsExactly("live");
    }

    /** The guard's suites run where a module has them: a module without {@code src/e2e} runs the rest. */
    @Test
    void a_guard_suite_a_module_lacks_is_left_out_not_an_error() {
        TestSelection guard = TestSelection.of(
                List.of("test", "integration", "e2e"), false, List.of(), List.of(), true, false, false);
        TestSelection.Resolved resolved = guard.resolve(List.of("test", "integration"));
        assertThat(resolved.ok()).isTrue();
        assertThat(resolved.suites()).containsExactly("test", "integration");

        TestSelection named = TestSelection.of(List.of("e2e"), false, List.of(), List.of());
        assertThat(named.resolve(List.of("test", "integration")).ok())
                .as("a suite named outright is still an unknown-suite error")
                .isFalse();
    }

    /** The stamp identity names the suites the selection runs, so a guard run never replays a plain one. */
    @Test
    void a_guard_selection_with_no_named_suites_has_the_guard_suites_identity() {
        TestSelection guard = TestSelection.of(List.of(), false, List.of(), List.of(), true, false, false);
        TestSelection explicit =
                TestSelection.of(List.of("test", "integration"), false, List.of(), List.of(), true, false, false);

        assertThat(guard.identityToken()).isEqualTo(explicit.identityToken()).startsWith("suites=test,integration;");
        assertThat(guard.identityToken()).isNotEqualTo(TestSelection.DEFAULT.identityToken());
        assertThat(TestSelection.DEFAULT.identityToken()).startsWith("suites=test;");
    }

    @Test
    void a_suite_is_named_as_its_folder_is_written(@TempDir Path tmp) throws Exception {
        for (String name : List.of(
                "integrationTest",
                "Smoke",
                "intTest",
                "Test",
                "Guard",
                "not a suite",
                // Gradle's fixtures, and what an Android build runs on a device.
                "testFixtures",
                "androidTest",
                "androidTestDebug",
                "androidTests")) {
            Path file = tmp.resolve("src").resolve(name).resolve("java/ATest.java");
            Files.createDirectories(file.getParent());
            Files.writeString(file, "class ATest {}");
        }
        // Test and Guard are test and guard where a file system ignores case.
        assertThat(TestSuites.discover(tmp, false))
                .filteredOn(n -> !n.equals("test"))
                .containsExactly("Smoke", "androidTests", "intTest", "integrationTest");
        assertThat(TestSuites.resolve(
                                TestSelection.of(List.of("integrationTest"), false, List.of(), List.of()),
                                tmp,
                                false,
                                Map.of())
                        .suites())
                .containsExactly("integrationTest");
        assertThatThrownBy(() -> TestSuites.available(
                        tmp,
                        false,
                        Map.of("inttest", new DeclaredSuite(List.of("*IT"), List.of(), List.of(), List.of()))))
                .hasMessageContaining("intTest and inttest")
                .hasMessageContaining("differ in case alone");
    }

    @Test
    void in_the_simple_layout_a_leading_capital_is_no_suite(@TempDir Path tmp) throws Exception {
        for (String name : List.of("integrationTest", "Demo")) {
            Path file = tmp.resolve(name).resolve("src/ATest.java");
            Files.createDirectories(file.getParent());
            Files.writeString(file, "class ATest {}");
        }
        assertThat(TestSuites.discover(tmp, true)).containsExactly("integrationTest");
    }
}
