// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.orchestrator;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.TestSelection;
import java.util.List;
import org.junit.jupiter.api.Test;

/** A {@code --class} that matched nothing: skipped per module, failed per run. */
class TestClassMatchTest {

    private static final TestSelection ORDERS = TestSelection.DEFAULT.withClasses(List.of("OrdersTest"));

    @Test
    void when_the_tag_filter_dropped_the_named_class_the_failure_is_the_runners_warning() {
        TestSelection excluded = TestSelection.of(List.of(), true, List.of(), List.of("bench"))
                .withClasses(List.of("FormatThreadsBenchTest"));
        assertThat(TestClassMatch.noMatchMessage(excluded, TAG_EXCLUDED, null)).isEqualTo(TAG_EXCLUDED);
        assertThat(TestClassMatch.noMatchMessage(excluded, null, null))
                .as("the runner dropped nothing: the patterns matched no class, and that is all it says")
                .isEqualTo("no test classes matched --class FormatThreadsBenchTest");
    }

    @Test
    void only_patterns_without_a_wildcard_name_their_classes() {
        assertThat(TestClassMatch.namesClasses(ORDERS)).isTrue();
        assertThat(TestClassMatch.namesClasses(TestSelection.DEFAULT.withClasses(List.of("a.OrdersIT#refund*"))))
                .as("a wildcard in the method half still names the class")
                .isTrue();
        assertThat(TestClassMatch.namesClasses(TestSelection.DEFAULT.withClasses(List.of("OrdersTest", "*IT"))))
                .isFalse();
        assertThat(TestClassMatch.namesClasses(TestSelection.DEFAULT)).isFalse();
    }

    private static final String TAG_EXCLUDED = "--class named 1 class the tag filter excluded:"
            + " a.FormatThreadsBenchTest [bench]; drop --exclude-tags bench"
            + " to run it";

    /** The failure opens with the patterns, then the suite that owns the class, then the tags that dropped it. */
    @Test
    void a_no_match_names_the_patterns_the_owning_suite_and_the_tags() {
        TestSelection typed = TestSelection.DEFAULT.withClasses(List.of("FooIT"));
        String head = TestClassMatch.noMatchMessage(List.of("FooIT"));

        assertThat(TestClassMatch.noMatchMessage(typed, null, " ")).isEqualTo(head);
        assertThat(TestClassMatch.noMatchMessage(typed, "FooIT is tagged slow", null))
                .isEqualTo("FooIT is tagged slow");
        assertThat(TestClassMatch.noMatchMessage(typed, "FooIT is tagged slow", "FooIT is in the integration suite"))
                .isEqualTo(head + ": FooIT is in the integration suite; FooIT is tagged slow");
    }
}
