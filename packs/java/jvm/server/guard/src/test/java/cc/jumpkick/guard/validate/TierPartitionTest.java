// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.validate;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The tiers and the tag vocabulary a root manifest's suites declare. */
class TierPartitionTest {

    private static final String HEADER = """
            name = "ws"
            version = "0.0.1"

            [java]
            group = "t"
            jdk = { version = "25" }
            """;

    @TempDir
    Path root;

    private TierPartition.Table table(String body) throws IOException {
        Files.writeString(root.resolve("jk.toml"), HEADER + body);
        return TierPartition.table(root);
    }

    @Test
    void suites_that_claim_tags_are_tiers_after_the_default_suite() throws Exception {
        TierPartition.Table t = table("""
                [test.suites.integration]
                exclude-tags = ["slow", "network"]

                [test.suites.slow]
                tags = ["slow"]
                exclude-tags = ["network"]

                [test.suites.network]
                tags = ["network"]
                """);

        assertThat(t.tiers())
                .extracting(TierPartition.Tier::name)
                .containsExactly("jk test", "jk test -s integration", "jk test -s slow", "jk test -s network");
        assertThat(t.tiers().getFirst().exclude())
                .as("the default suite keeps what no suite claims")
                .containsExactlyInAnyOrder("integration", "slow", "network");
        assertThat(t.vocabulary()).containsExactly("integration", "network", "slow");
    }

    @Test
    void the_built_in_integration_suite_is_a_tier_once_any_table_routes_a_tag() throws Exception {
        TierPartition.Table t = table("""
                [test.suites.slow]
                tags = ["slow"]
                """);

        assertThat(t.tiers())
                .extracting(TierPartition.Tier::name)
                .containsExactly("jk test", "jk test -s slow", "jk test -s integration");
        assertThat(t.vocabulary()).containsExactly("integration", "slow");
    }

    @Test
    void a_tag_only_an_exclusion_names_is_in_the_vocabulary() throws Exception {
        TierPartition.Table t = table("""
                [test.suites.slow]
                tags = ["slow"]
                exclude-tags = ["bench"]
                """);

        assertThat(t.vocabulary()).containsExactly("bench", "integration", "slow");
    }

    @Test
    void a_project_that_routes_no_tag_has_no_tiers() throws Exception {
        assertThat(TierPartition.table(root)).as("no manifest").isEqualTo(TierPartition.Table.EMPTY);
        assertThat(table("[test]\nworkers = 2\n\n[java.test.suites.contract]\nclasses = [\"*Contract\"]\n"))
                .isEqualTo(TierPartition.Table.EMPTY);
    }

    @Test
    void a_manifest_that_does_not_parse_has_no_tiers() throws Exception {
        assertThat(table("[test.suites.slow\n")).isEqualTo(TierPartition.Table.EMPTY);
    }

    /** A {@code [test] serial-tags} entry says how a class is scheduled, not which tier runs it. */
    @Test
    void a_scheduling_tag_is_kept_apart_from_the_vocabulary() throws Exception {
        TierPartition.Table t = table("""
                [test]
                serial-tags = ["serial"]

                [test.suites.slow]
                tags = ["slow"]
                """);

        assertThat(t.scheduling()).containsExactly("serial");
        assertThat(t.vocabulary()).containsExactly("integration", "slow");
    }
}
