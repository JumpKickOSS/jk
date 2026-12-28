// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.DebugInfo;
import java.util.List;
import org.junit.jupiter.api.Test;

class JavacDefaultsTest {

    private static final String LINT = "-Xlint:deprecation,unchecked";

    @Test
    void full_debug_info_then_lint_then_every_other_arg() {
        assertThat(JavacDefaults.effectiveArgs(true, DebugInfo.FULL, List.of("-parameters", "-Xlint:-exports")))
                .containsExactly("-g", LINT, "-parameters", "-Xlint:-exports");
    }

    @Test
    void omits_lint_when_disabled() {
        assertThat(JavacDefaults.effectiveArgs(false, DebugInfo.FULL, List.of("-parameters")))
                .containsExactly("-g", "-parameters");
    }

    @Test
    void lint_nobody_asked_for_is_left_out_where_a_warning_is_an_error() {
        assertThat(JavacDefaults.effectiveArgs(true, DebugInfo.FULL, List.of("-parameters", "-Werror")))
                .containsExactly("-g", "-parameters", "-Werror");
        assertThat(JavacDefaults.effectiveArgs(true, DebugInfo.FULL, List.of("-Werror:unchecked")))
                .containsExactly("-g", "-Werror:unchecked");
        assertThat(JavacDefaults.effectiveArgs(true, DebugInfo.FULL, List.of("-Xlint:deprecation", "-Werror")))
                .as("the project's own lint stays")
                .containsExactly("-g", "-Xlint:deprecation", "-Werror");
    }

    @Test
    void each_debug_level_is_one_javac_flag() {
        assertThat(JavacDefaults.effectiveArgs(false, DebugInfo.LINES, List.of()))
                .containsExactly("-g:source,lines");
        assertThat(JavacDefaults.effectiveArgs(false, DebugInfo.NONE, List.of()))
                .containsExactly("-g:none");
    }
}
