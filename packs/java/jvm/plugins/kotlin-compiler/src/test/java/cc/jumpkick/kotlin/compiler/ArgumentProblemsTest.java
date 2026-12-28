// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.kotlin.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.kotlin.compiler.ArgumentProblems.Found;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.protocol.CompilerProtocol;
import java.io.ByteArrayOutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.util.List;
import org.junit.jupiter.api.Test;

/** What of a compile's arguments is said, how loudly, and when nothing is compiled. */
class ArgumentProblemsTest {

    private final ByteArrayOutputStream out = new ByteArrayOutputStream();
    private final CompilerProtocol proto =
            new CompilerProtocol(new ProtocolWriter(new PrintStream(out, true, StandardCharsets.UTF_8), ""));

    private String said() {
        return out.toString(StandardCharsets.UTF_8);
    }

    @Test
    void an_unknown_flag_is_a_warning_and_an_error_where_warnings_are() {
        Found found = new Found(List.of(), List.of("-Xfoo"));
        assertThat(ArgumentProblems.report(found, false, false, proto)).isTrue();
        assertThat(said()).contains("WARNING").contains("not supported by this version of the compiler: -Xfoo");
        out.reset();
        assertThat(ArgumentProblems.report(found, true, false, proto)).isFalse();
        assertThat(said()).contains("ERROR").doesNotContain("WARNING");
        out.reset();
        assertThat(ArgumentProblems.report(found, true, true, proto))
                .as("the API's to say")
                .isTrue();
        assertThat(said()).isEmpty();
    }

    @Test
    void a_stray_word_compiles_nothing() {
        assertThat(ArgumentProblems.report(new Found(List.of("B.kt"), List.of()), false, true, proto))
                .isFalse();
        assertThat(said()).contains("ERROR").contains("`B.kt` is no kotlinc argument");
    }

    @Test
    void a_compiler_whose_parser_moved_is_said_not_failed() {
        assertThat(ArgumentProblems.report(List.of("-Xfoo"), "9.9.0", ClassLoader.getPlatformClassLoader(), proto))
                .isTrue();
        assertThat(said()).contains("INFO").contains("Kotlin 9.9.0");
    }
}
