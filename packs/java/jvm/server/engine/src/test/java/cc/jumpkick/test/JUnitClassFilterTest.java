// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import java.util.List;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;

/** {@code --class} patterns as the runner's class-name regex and method arguments. */
class JUnitClassFilterTest {

    @Test
    void a_method_suffix_selects_the_class_by_its_class_half() {
        Pattern re = Pattern.compile(JUnitClassFilter.patternRegex(List.of("FooTest#adds")));
        assertThat(re.matcher("com.acme.FooTest").matches()).isTrue();
        assertThat(re.matcher("com.acme.FooTest#adds").matches()).isFalse();
    }

    @Test
    void a_method_suffix_becomes_a_runner_method_argument_and_whole_classes_ride_beside_it() {
        assertThat(JUnitClassFilter.methodArgs(List.of("com.acme.FooTest#adds", "BarTest")))
                .containsExactly(
                        "--method=^(\\Qcom.acme.FooTest\\E(?:\\.[^.$]+)?)$#adds",
                        "--method=^((.*\\.)?\\QBarTest\\E)$#*");
        assertThat(JUnitClassFilter.methodArgs(List.of("FooTest", "*IT")))
                .as("no pattern names a method: the class filter alone selects")
                .isEmpty();
    }

    @Test
    void a_case_as_a_run_reports_it_selects_its_method() {
        assertThat(JUnitClassFilter.methodArgs(List.of("mix.AdderTest#adds()", "mix.AdderTest#passes(int)[2]")))
                .as("the verdict's rerun names a failed case as the run reported it")
                .containsExactly(
                        "--method=^(\\Qmix.AdderTest\\E(?:\\.[^.$]+)?)$#adds",
                        "--method=^(\\Qmix.AdderTest\\E(?:\\.[^.$]+)?)$#passes");
    }

    @Test
    void the_launcher_hands_every_test_running_jvm_the_method_arguments() {
        JUnitLauncher launcher = new JUnitLauncher().withFork(classes(List.of("com.acme.FooTest#adds"), List.of()));
        assertThat(launcher.pullWorkerArgs(1, Path.of("classes")))
                .contains(
                        "--filter=^(\\Qcom.acme.FooTest\\E(?:\\.[^.$]+)?)$",
                        "--method=^(\\Qcom.acme.FooTest\\E(?:\\.[^.$]+)?)$#adds");
        assertThat(new JUnitLauncher()
                        .withFork(classes(List.of("FooTest"), List.of()))
                        .pullWorkerArgs(1, Path.of("classes")))
                .noneMatch(a -> a.startsWith("--method="));
    }

    @Test
    void a_simple_name_matches_that_class_in_any_package() {
        Pattern re = Pattern.compile(JUnitClassFilter.patternRegex(List.of("FooTest")));
        assertThat(re.matcher("com.acme.FooTest").matches()).isTrue();
        assertThat(re.matcher("FooTest").matches()).isTrue();
        assertThat(re.matcher("com.acme.BarFooTest").matches()).isFalse();
        assertThat(re.matcher("com.acme.FooTestCase").matches()).isFalse();
    }

    @Test
    void a_qualified_name_is_exact() {
        Pattern re = Pattern.compile(JUnitClassFilter.patternRegex(List.of("com.acme.FooTest")));
        assertThat(re.matcher("com.acme.FooTest").matches()).isTrue();
        assertThat(re.matcher("org.other.FooTest").matches()).isFalse();
        assertThat(re.matcher("com.acmeXFooTest").matches())
                .as("the dot is literal")
                .isFalse();
    }

    @Test
    void a_package_selects_its_own_top_level_classes() {
        Pattern re = Pattern.compile(JUnitClassFilter.patternRegex(List.of("com.google.common.base")));
        assertThat(re.matcher("com.google.common.base.JoinerTest").matches()).isTrue();
        assertThat(re.matcher("com.google.common.base.internal.FinalizerTest").matches())
                .as("a subpackage's class is not the package's (com.google.common.base.* takes it)")
                .isFalse();
        assertThat(re.matcher("com.google.common.base.JoinerTest$Nested").matches())
                .as("a nested class runs under its outer one")
                .isFalse();
        assertThat(re.matcher("com.google.common.basement.FooTest").matches()).isFalse();
        assertThat(re.matcher("com.google.common.collect.ListsTest").matches()).isFalse();
        assertThat(JUnitClassFilter.methodArgs(List.of("com.google.common.base#testNulls")))
                .containsExactly("--method=^(\\Qcom.google.common.base\\E(?:\\.[^.$]+)?)$#testNulls");
    }

    @Test
    void excluded_classes_and_their_nested_classes_drop_out_of_every_selection() {
        String body = JUnitClassFilter.excludeBody(List.of("*PerformanceTest"));
        Pattern all = Pattern.compile(JUnitClassFilter.filter(null, body, null));
        assertThat(all.matcher("com.acme.CodecTest").matches()).isTrue();
        assertThat(all.matcher("com.acme.PhoneticPerformanceTest").matches()).isFalse();
        assertThat(all.matcher("com.acme.PhoneticPerformanceTest$Inner").matches())
                .isFalse();
        assertThat(all.matcher("com.acme.PerformanceTestSupport").matches()).isTrue();

        Pattern narrowed = Pattern.compile(
                JUnitClassFilter.filter(JUnitClassFilter.patternRegex(List.of("com.acme.*")), body, null));
        assertThat(narrowed.matcher("com.acme.CodecTest").matches()).isTrue();
        assertThat(narrowed.matcher("com.acme.PhoneticPerformanceTest").matches())
                .isFalse();
        assertThat(narrowed.matcher("org.other.CodecTest").matches()).isFalse();

        assertThat(JUnitClassFilter.filter(null, JUnitClassFilter.excludeBody(List.of()), null))
                .isNull();
    }

    @Test
    void the_launcher_hands_discovery_and_pull_workers_the_exclusion() {
        JUnitLauncher launcher = new JUnitLauncher().withFork(classes(List.of(), List.of("*PerformanceTest")));
        assertThat(launcher.pullWorkerArgs(1, Path.of("classes")))
                .anyMatch(a -> a.startsWith("--filter=^(?!(?:(.*\\.)?.*\\QPerformanceTest\\E(\\$.*)?)$).*$"));
    }

    @Test
    void wildcards_and_several_patterns_union() {
        Pattern re = Pattern.compile(JUnitClassFilter.patternRegex(List.of("*IT", "com.acme.db.*")));
        assertThat(re.matcher("com.acme.OrdersIT").matches()).isTrue();
        assertThat(re.matcher("com.acme.db.PoolTest").matches()).isTrue();
        assertThat(re.matcher("com.acme.OrdersTest").matches()).isFalse();
    }

    @Test
    void a_settled_default_package_class_is_excluded_by_its_exact_name_alone() {
        String body = JUnitClassFilter.excludeBody(List.of(), List.of("SmokeTest"));
        Pattern excluded = Pattern.compile("^(?:" + body + ")$");
        assertThat(excluded.matcher("SmokeTest").matches()).isTrue();
        assertThat(excluded.matcher("SmokeTest$Inner").matches()).isTrue();
        assertThat(excluded.matcher("com.acme.SmokeTest").matches())
                .as("a failed class of the same simple name in a package still runs")
                .isFalse();
    }

    @Test
    void a_regex_pattern_matches_the_whole_binary_name() {
        // guava's Surefire excludes, as the import writes them.
        String body = JUnitClassFilter.excludeBody(
                List.of("regex:.*PackageSanityTests.*", "regex:.*Tester", "regex:.*[$]\\d+"));
        Pattern all = Pattern.compile(JUnitClassFilter.filter(null, body, null));
        assertThat(all.matcher("com.google.common.base.PackageSanityTests").matches())
                .isFalse();
        assertThat(all.matcher("com.google.common.io.ByteSourceTester").matches())
                .isFalse();
        assertThat(all.matcher("com.google.common.util.concurrent.GeneratedMonitorTest$1")
                        .matches())
                .isFalse();
        assertThat(all.matcher("com.google.common.util.concurrent.GeneratedMonitorTest")
                        .matches())
                .isTrue();
        assertThat(all.matcher("com.google.common.testing.NullPointerTesterTest")
                        .matches())
                .as("Surefire's .*Tester.class leaves NullPointerTesterTest in")
                .isTrue();
        assertThat(all.matcher("com.google.common.base.FooTest$NestedTest").matches())
                .isTrue();
    }

    @Test
    void include_classes_leave_out_every_class_they_do_not_name() {
        List<String> unrun = JUnitClassFilter.unrunClasses(List.of("*SlowTest"), List.of("*Test", "*IT"));
        Pattern kept = Pattern.compile(JUnitClassFilter.filter(null, JUnitClassFilter.excludeBody(unrun), null));
        assertThat(kept.matcher("com.acme.CodecTest").matches()).isTrue();
        assertThat(kept.matcher("com.acme.OrdersIT").matches()).isTrue();
        assertThat(kept.matcher("com.acme.CodecSlowTest").matches()).isFalse();
        assertThat(kept.matcher("com.acme.CodecHelper").matches()).isFalse();
        assertThat(kept.matcher("com.acme.Outer$InnerTest").matches())
                .as("a nested class is judged by its own name, as Surefire judges its class file")
                .isTrue();
        assertThat(kept.matcher("com.acme.CodecTest$Helper").matches()).isFalse();
        assertThat(JUnitClassFilter.unrunClasses(List.of("*SlowTest"), List.of()))
                .containsExactly("*SlowTest");
    }

    @Test
    void a_regex_pattern_is_never_split_at_a_hash() {
        assertThat(JUnitClassFilter.methodArgs(List.of("regex:.*[#]Test"))).isEmpty();
        Pattern re = Pattern.compile(JUnitClassFilter.patternRegex(List.of("regex:com\\.acme\\..*Test")));
        assertThat(re.matcher("com.acme.FooTest").matches()).isTrue();
        assertThat(re.matcher("org.acme.FooTest").matches()).isFalse();
    }

    @Test
    void nested_classes_reach_the_runner_and_the_stamp() {
        ForkSpec kept =
                new ForkSpec(true, false, 0, false, List.of(), List.of(), List.of(), List.of(), List.of(), false, true);
        ForkSpec dropped = classes(List.of(), List.of());
        assertThat(kept.runnerArgs(SuiteFilter.NONE, List.of())).contains(ForkSpec.NESTED_CLASSES_ARG);
        assertThat(dropped.runnerArgs(SuiteFilter.NONE, List.of())).doesNotContain(ForkSpec.NESTED_CLASSES_ARG);
        assertThat(kept.token()).isNotEqualTo(dropped.token());
        assertThat(new JUnitLauncher().withFork(kept).pullWorkerArgs(1, Path.of("classes")))
                .contains(ForkSpec.NESTED_CLASSES_ARG);
    }

    /** A launch of the classes {@code patterns} name, less those {@code excluded} names. */
    private static ForkSpec classes(List<String> patterns, List<String> excluded) {
        return new ForkSpec(true, false, 0, false, List.of(), List.of(), List.of(), patterns, excluded, false);
    }
}
