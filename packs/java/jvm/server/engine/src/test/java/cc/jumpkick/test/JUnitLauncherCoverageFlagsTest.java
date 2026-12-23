// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import org.junit.jupiter.api.Test;

/**
 * The JaCoCo agent belongs to every JVM that runs tests — the single suite runner and each
 * pull-mode shard — and to no JVM that only lists them. Every shard appends to the module's one
 * execution file, which is how a sharded module still yields one report.
 */
class JUnitLauncherCoverageFlagsTest {

    private static final CoverageAgent AGENT =
            new CoverageAgent(Path.of("/store/jacocoagent.jar"), Path.of("/w/target/reports/jacoco.exec"));

    @Test
    void the_agent_appends_to_the_module_s_one_execution_file() {
        assertThat(AGENT.agentArg())
                .startsWith("-javaagent:" + Path.of("/store/jacocoagent.jar") + "=")
                .contains("destfile=" + Path.of("/w/target/reports/jacoco.exec"))
                .contains("append=true");
    }
}
