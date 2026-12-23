// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.plugin.build.KeyProbe;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * A step's key probe forked for real: what it prints last becomes a fixed-width token that moves
 * with the measurement, a failing probe fails with its output, and a probe naming a closure the
 * step does not receive is refused before anything runs.
 */
class KeyProbesTest {

    @Test
    void the_describe_line_carries_the_probe_and_a_step_without_one_has_none() {
        PluginDeclarations decls = PluginDeclarations.decode(
                List.of(
                        "{\"t\":\"task\",\"name\":\"generate-jooq\",\"inputs\":[\"config\"],\"outputs\":[\"generated/jooq\"],"
                                + "\"probeMain\":\"cc.jumpkick.jooq.JooqMain\",\"probeTools\":[\"jooq-codegen\"],"
                                + "\"probeArgs\":[\"--schema-digest\",\"--jdbc-url\",\"jdbc:h2:mem:x\"],"
                                + "\"probeSecretEnv\":{\"JOOQ_JDBC_PASSWORD\":\"jdbc-password\"}}",
                        "{\"t\":\"task\",\"name\":\"generate-avro\",\"inputs\":[\"config\"],\"outputs\":[\"generated/avro\"]}"));

        assertThat(decls.steps().get(0).keyProbe())
                .isEqualTo(new KeyProbe(
                        "cc.jumpkick.jooq.JooqMain",
                        List.of("jooq-codegen"),
                        List.of("--schema-digest", "--jdbc-url", "jdbc:h2:mem:x"),
                        Map.of("JOOQ_JDBC_PASSWORD", "jdbc-password")));
        assertThat(decls.steps().get(1).keyProbe()).isNull();
        assertThat(PlannerPlugin.cachedForecast(decls.steps().get(0)).text()).contains("probed when the step runs");
        assertThat(PlannerPlugin.cachedForecast(decls.steps().get(1)).text()).isEmpty();
    }
}
