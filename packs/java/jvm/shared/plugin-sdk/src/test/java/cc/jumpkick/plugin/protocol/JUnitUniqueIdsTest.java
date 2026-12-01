// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.protocol;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTimeoutPreemptively;

import java.time.Duration;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;

/**
 * The shared unique-id string walk both sides of the test fork call — the runner's malformed-id
 * fallback and the engine's no-platform-on-classpath parse. One suite covers both consumers.
 */
class JUnitUniqueIdsTest {

    @Test
    void splits_engine_class_method() {
        String id = "[engine:junit-jupiter]/[class:cc.jumpkick.runtime.LockFreshenConservativeTest]"
                + "/[method:freshen_preserves_pins_while_explicit_lock_floats(java.nio.file.Path)]";
        assertEquals("junit-jupiter", JUnitUniqueIds.engineOf(id));
        assertEquals("cc.jumpkick.runtime.LockFreshenConservativeTest", JUnitUniqueIds.classOf(id));
        assertEquals(
                "freshen_preserves_pins_while_explicit_lock_floats(java.nio.file.Path)", JUnitUniqueIds.methodOf(id));
    }

    @Test
    void an_archunit_rule_field_is_the_test_name() {
        String id = "[engine:archunit]/[class:com.example.ArchitectureTest]/[field:no_field_injection]";
        assertEquals("com.example.ArchitectureTest", JUnitUniqueIds.classOf(id));
        assertEquals("no_field_injection", JUnitUniqueIds.methodOf(id));
    }

    @Test
    void vintage_names_the_class_in_the_runner_and_the_method_in_the_display_name() {
        String id = "[engine:junit-vintage]/[runner:com.example.AdderTest]/[test:adds(com.example.AdderTest)]";
        assertEquals("junit-vintage", JUnitUniqueIds.engineOf(id));
        assertEquals("com.example.AdderTest", JUnitUniqueIds.classOf(id));
        assertEquals("adds", JUnitUniqueIds.methodOf(id));

        String runnerOnly = "[engine:junit-vintage]/[runner:com.example.AdderTest]";
        assertEquals("com.example.AdderTest", JUnitUniqueIds.classOf(runnerOnly));
        assertEquals("", JUnitUniqueIds.methodOf(runnerOnly));
    }

    @Test
    void vintage_suite_members_and_parameter_groups_resolve_to_the_owning_class() {
        String member = "[engine:junit-vintage]/[runner:com.example.AllTests]/[test:com.example.FooTest]"
                + "/[test:testBar(com.example.FooTest)]";
        assertEquals("com.example.FooTest", JUnitUniqueIds.classOf(member));
        assertEquals("testBar", JUnitUniqueIds.methodOf(member));

        String parameterized = "[engine:junit-vintage]/[runner:com.example.ParamTest]/[test:%5B0%5D]"
                + "/[test:adds%5B0%5D(com.example.ParamTest)]";
        assertEquals("com.example.ParamTest", JUnitUniqueIds.classOf(parameterized));
        assertEquals("adds[0]", JUnitUniqueIds.methodOf(parameterized));

        String group = "[engine:junit-vintage]/[runner:com.example.ParamTest]/[test:%5B0%5D]";
        assertEquals("com.example.ParamTest", JUnitUniqueIds.classOf(group));
        assertEquals("", JUnitUniqueIds.methodOf(group));
    }

    @Test
    void nested_class_joins_with_dollar() {
        String id = "[engine:junit-jupiter]/[class:com.example.Outer]/[nested-class:Inner]/[method:m()]";
        assertEquals("com.example.Outer$Inner", JUnitUniqueIds.classOf(id));
        assertEquals("m()", JUnitUniqueIds.methodOf(id));
    }

    @Test
    void decodes_percent_encoded_array_params() {
        String id = "[engine:junit-jupiter]/[class:demo.FooTest]/[method:bar(java.lang.String%5B%5D)]";
        assertEquals("demo.FooTest", JUnitUniqueIds.classOf(id));
        assertEquals("bar(java.lang.String[])", JUnitUniqueIds.methodOf(id));
        assertEquals("bar(int[])", JUnitUniqueIds.methodOf("[engine:junit-jupiter]/[class:C]/[method:bar(int%5B%5D)]"));
    }

    @Test
    void decodes_slash_and_percent_in_segment() {
        assertEquals("foo/bar%1", JUnitUniqueIds.methodOf("[engine:junit-jupiter]/[class:C]/[method:foo%2Fbar%251]"));
        assertEquals("plain", JUnitUniqueIds.percentDecode("plain"));
    }

    @Test
    void malformed_escapes_pass_through_intact() {
        assertEquals("bar(int%5", JUnitUniqueIds.percentDecode("bar(int%5"));
        assertEquals("a%zzb", JUnitUniqueIds.percentDecode("a%zzb"));
    }

    @Test
    void malformed_id_yields_empty_fields_not_garbage() {
        assertEquals("", JUnitUniqueIds.classOf("not a unique id"));
        assertEquals("", JUnitUniqueIds.engineOf("not a unique id"));
        assertEquals("", JUnitUniqueIds.methodOf("not a unique id"));
        assertEquals("", JUnitUniqueIds.classOf("[class:Unterminated"));
        assertEquals("", JUnitUniqueIds.classOf(null));
        assertEquals("", JUnitUniqueIds.engineOf(null));
        assertEquals("", JUnitUniqueIds.methodOf(null));
        assertEquals("", JUnitUniqueIds.percentDecode(null));
    }

    @Test
    void dynamic_test_keeps_invocation() {
        assertEquals(
                "dynamicTests()[#1]",
                JUnitUniqueIds.methodOf(
                        "[engine:junit-jupiter]/[class:C]/[test-factory:dynamicTests()]/[dynamic-test:#1]"));
    }

    @Test
    void nested_dynamic_containers_compose_their_indices() {
        // Sibling containers' leaves both end in [dynamic-test:#2]; dropping the
        // container index made them label identically.
        assertEquals(
                "m()[#1/#2]",
                JUnitUniqueIds.methodOf(
                        "[engine:junit-jupiter]/[class:C]/[test-factory:m()]/[dynamic-container:#1]/[dynamic-test:#2]"));
        assertEquals(
                "m()[#3/#2]",
                JUnitUniqueIds.methodOf(
                        "[engine:junit-jupiter]/[class:C]/[test-factory:m()]/[dynamic-container:#3]/[dynamic-test:#2]"));
    }

    @Test
    void parameterized_template_with_array_param() {
        assertEquals(
                "bar(int[])[#1]",
                JUnitUniqueIds.methodOf(
                        "[engine:junit-jupiter]/[class:C]/[test-template:bar(int%5B%5D)]/[test-template-invocation:#1]"));
    }

    /** The JUnit 4 display-name pattern the Vintage walk read every segment with before it walked from the end. */
    private static final Pattern JUNIT4_DISPLAY =
            Pattern.compile("(.+)\\(([A-Za-z_$][\\w$]*(?:\\.[A-Za-z_$][\\w$]*)*)\\)");

    private static final Pattern CLASS_NAME = Pattern.compile("[A-Za-z_$][\\w$]*(?:\\.[A-Za-z_$][\\w$]*)*");

    /** What the forward walk with the regexes said a Vintage id's class and method are. */
    private static String[] byRegex(String id) {
        String cls = JUnitUniqueIds.segment(id, "runner");
        String method = "";
        int from = 0;
        while (true) {
            int open = id.indexOf('[', from);
            if (open < 0) break;
            int colon = id.indexOf(':', open);
            int close = id.indexOf(']', open);
            if (colon < 0 || close < 0 || colon > close) break;
            String type = id.substring(open + 1, colon).trim();
            String value =
                    JUnitUniqueIds.percentDecode(id.substring(colon + 1, close).trim());
            if (type.equals("test") || type.equals("dynamic")) {
                Matcher m = JUNIT4_DISPLAY.matcher(value);
                if (m.matches()) {
                    cls = m.group(2);
                    method = m.group(1);
                } else if (CLASS_NAME.matcher(value).matches()) cls = value;
            }
            from = close + 1;
        }
        return new String[] {cls, method};
    }

    @Test
    void the_vintage_walk_from_the_end_reads_what_the_regex_walk_read() {
        for (String id : List.of(
                "[engine:junit-vintage]/[runner:a.B]/[test:m(a.B)]",
                "[engine:junit-vintage]/[runner:a.B]/[test:a.C]/[test:m%5B0%5D(a.C)]",
                "[engine:junit-vintage]/[runner:a.B]/[test:%5B0%5D]",
                "[engine:junit-vintage]/[runner:a.B]/[test:m(not a class)]",
                "[engine:junit-vintage]/[runner:a.B]/[test:(a.C)]",
                "[engine:junit-vintage]/[runner:a.B]/[test:m(1a.C)]",
                "[engine:junit-vintage]/[runner:a.B]/[test:m(a.C)x]",
                "[engine:junit-vintage]/[runner:a.B]/[test:x(y)(a.C)]",
                "[engine:junit-vintage]/[runner:a.B]/[test:line%0Abreak(a.C)]",
                "[engine:junit-vintage]/[runner:a.B]/[test:a.C]/[test:Suite name]/[test:a.D]",
                "[engine:junit-vintage]/[runner:a.B]/[dynamic:m$1(a.B$Inner)]",
                "[engine:junit-vintage]/[runner:a.B]/[test:m(a.B.)]",
                "[engine:junit-vintage]/[runner:a.B]")) {
            String[] want = byRegex(id);
            assertEquals(want[0], JUnitUniqueIds.classOf(id), id);
            assertEquals(want[1], JUnitUniqueIds.methodOf(id), id);
        }
    }

    /**
     * guava-testlib's testers run in suites nested a dozen deep, each [test:…] a long display name:
     * the class and method come from the innermost segment, so such an id costs one segment.
     */
    @Test
    void a_deeply_nested_vintage_id_is_read_from_its_innermost_segment() {
        StringBuilder id = new StringBuilder("[engine:junit-vintage]/[runner:com.google.common.collect.SetsTest]");
        for (int i = 0; i < 12; i++)
            id.append("/[test:Sets.newHashSet ")
                    .append("x".repeat(400))
                    .append(" [collection size: ")
                    .append(i)
                    .append("]]");
        id.append("/[test:testAdd_supportedPresent(com.google.common.collect.testing.testers.CollectionAddTester)]");
        String s = id.toString();
        assertEquals("com.google.common.collect.testing.testers.CollectionAddTester", JUnitUniqueIds.classOf(s));
        assertEquals("testAdd_supportedPresent", JUnitUniqueIds.methodOf(s));
        String[] want = byRegex(s);
        assertEquals(want[0], JUnitUniqueIds.classOf(s));
        assertEquals(want[1], JUnitUniqueIds.methodOf(s));
        assertTimeoutPreemptively(Duration.ofSeconds(20), () -> {
            for (int i = 0; i < 200_000; i++) JUnitUniqueIds.methodOf(s);
        });
    }
}
