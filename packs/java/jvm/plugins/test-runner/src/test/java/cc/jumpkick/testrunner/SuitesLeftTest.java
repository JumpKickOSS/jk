// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.platform.engine.discovery.DiscoverySelectors;
import org.junit.platform.launcher.TagFilter;
import org.junit.platform.launcher.core.LauncherDiscoveryRequestBuilder;
import org.junit.platform.launcher.core.LauncherFactory;

/** What a run says of the tests it left to a suite it did not run: counted in its own discovery. */
class SuitesLeftTest {

    @Test
    void the_tests_a_suite_claims_by_tag_are_counted_where_the_run_drops_them() {
        assertThat(left("integration|integration||.*")).containsExactly(Map.entry("integration", "2 tests, 0 classes"));
    }

    @Test
    void a_suite_that_holds_nothing_here_is_not_said() {
        assertThat(left("integration|integration||.*", "live|live||.*")).containsOnlyKeys("integration");
    }

    @Test
    void a_suite_whose_sources_are_not_compiled_is_said_without_a_count() {
        assertThat(left("e2e")).containsExactly(Map.entry("e2e", "0 tests, 0 classes"));
    }

    @Test
    void a_run_that_leaves_none_counts_none() {
        assertThat(new SuitesLeft(new TagFilters(List.of(), List.of(), List.of())).counting())
                .isNull();
    }

    private static Map<String, String> left(String... raw) {
        TagFilters tags = new TagFilters(
                List.of(),
                List.of("integration"),
                List.of(),
                List.of(raw).stream().map(SuitesLeft.Left::parse).toList());
        SuitesLeft left = new SuitesLeft(tags);
        var request = LauncherDiscoveryRequestBuilder.request().selectors(DiscoverySelectors.selectClass(Tagged.class));
        if (left.counting() != null) request.filters(Objects.requireNonNull(left.counting()));
        LauncherFactory.create()
                .discover(request.filters(TagFilter.excludeTags("integration")).build());
        return left.of(Path.of("no-such-root"), SuitesLeftTest.class.getClassLoader()).entrySet().stream()
                .collect(Collectors.toMap(
                        Map.Entry::getKey, e -> e.getValue().tests + " tests, " + e.getValue().classes + " classes"));
    }

    static class Tagged {
        @Test
        void plain() {}

        @Test
        @Tag("integration")
        void one() {}

        @Test
        @Tag("integration")
        void two() {}
    }
}
