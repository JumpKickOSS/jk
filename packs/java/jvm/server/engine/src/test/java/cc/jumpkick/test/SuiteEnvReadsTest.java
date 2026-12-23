// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Set;
import org.junit.jupiter.api.Test;

/**
 * What a suite read of the caller's environment keys its result: each variable read by its value
 * (or its absence), a listing by the names present less the volatile ones, a program started by
 * every value less the volatile ones; a strict module by none of it.
 */
class SuiteEnvReadsTest {

    @Test
    void the_machine_names_and_the_declared_ones_are_held_not_read() {
        SuiteEnvReads.Policy policy = new SuiteEnvReads.Policy(false, List.of(), Set.of("DECLARED"));
        assertThat(policy.held("PATH")).isTrue();
        assertThat(policy.held("DECLARED")).isTrue();
        assertThat(policy.held("JAVA_HOME")).isTrue();
        assertThat(policy.held("MUST_BE_TRUE")).isFalse();
        assertThat(SuiteEnvReads.volatileName("TERM_SESSION_ID")).isTrue();
        assertThat(SuiteEnvReads.volatileName("=C:")).isTrue();
        assertThat(SuiteEnvReads.volatileName("DATABASE_URL")).isFalse();
        assertThat(SuiteEnvReads.volatileName("PSModulePath"))
                .as("PowerShell's module path, which a cmd window does not share")
                .isTrue();
        assertThat(SuiteEnvReads.volatileName("PSExecutionPolicyPreference")).isTrue();
    }
}
