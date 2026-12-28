// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

/** A KSP round reads the sources in the language the member's kotlinc arguments give their compile. */
class KspLanguageTest {

    @Test
    void the_compiler_s_own_unless_the_arguments_say_another() {
        assertThat(PlannerKsp.language("2.5.0", List.of("-opt-in=a.B", "-Werror")))
                .containsExactly("-language-version=2.5", "-api-version=2.5");
        assertThat(PlannerKsp.language("2.5.0", List.of("-language-version", "2.3")))
                .containsExactly("-language-version=2.3", "-api-version=2.3");
        assertThat(PlannerKsp.language("2.5.0", List.of("-api-version=2.4")))
                .containsExactly("-language-version=2.5", "-api-version=2.4");
    }

    @Test
    void an_interface_s_default_methods_in_ksp_s_words() {
        assertThat(PlannerKsp.language("2.5.0", List.of("-jvm-default=enable"))).contains("-jvm-default-mode=enable");
        assertThat(PlannerKsp.language("2.5.0", List.of("-Xjvm-default=all")))
                .contains("-jvm-default-mode=no-compatibility");
    }
}
