// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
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

    /** A listing keys on the names the module may see, less the session's own and the allow-listed. */
    @Test
    void a_listing_keys_on_the_names_less_the_volatile_and_the_machine_ones() {
        Set<String> names = Set.of("MY_APP_FOO", "SPRING_X", "TERM_SESSION_ID", "SSH_TTY", "PATH");
        assertThat(SuiteEnvReads.keyedNames(names, SuiteEnvReads.Policy.NONE))
                .containsExactly("MY_APP_FOO", "SPRING_X");

        SuiteEnvReads.Policy scoped = new SuiteEnvReads.Policy(false, List.of("SPRING_*"), Set.of());
        assertThat(SuiteEnvReads.keyedNames(names, scoped))
                .as("names outside the scope are not seen")
                .containsExactly("SPRING_X");
        assertThat(scoped.visible("SPRING_X")).isTrue();
        assertThat(scoped.visible("AWS_SECRET")).isFalse();
    }

    /** Every place a manifest declares a test JVM's variable makes it a declared name. */
    @Test
    void a_manifests_policy_holds_what_it_declares() {
        SuiteEnvReads.Policy policy = SuiteEnvReads.Policy.of(JkBuildParser.parse("""
                name = "a"
                version = "1.0.0"

                [env]
                require = ["MY_TOKEN_VALUE"]
                vars = [{ URL = "https://api.example/v1" }]

                [java]
                group = "ex"

                [test.suites.slow]
                tags = ["slow"]
                env = { SLOW_MODE = "1" }
                """));
        assertThat(policy.strict()).isFalse();
        assertThat(policy.declared()).contains("MY_TOKEN_VALUE", "URL", "SLOW_MODE");
        assertThat(policy.held("MY_TOKEN_VALUE")).isTrue();
        assertThat(policy.held("OTHER")).isFalse();
    }
}
