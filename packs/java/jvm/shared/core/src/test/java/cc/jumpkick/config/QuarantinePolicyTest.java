// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThatThrownBy;

import org.junit.jupiter.api.Test;

/** {@code .jk/test/quarantine.toml} and the root's {@code [test] quarantine}. */
class QuarantinePolicyTest {

    private static void parse(String test) {
        JkBuildParser.parse("name = \"m\"\nversion = \"1.0\"\n\n[java]\ngroup = \"g\"\n[test]\n" + test);
    }

    @Test
    void the_manifest_takes_false_or_flakes_and_runs() {
        parse("quarantine = false\n");
        parse("quarantine = { flakes = 2, runs = 20 }\n");
        parse("quarantine = { runs = 50 }\n");
        assertThatThrownBy(() -> parse("quarantine = true\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].quarantine must be false or { flakes = 2, runs = 20 }");
        assertThatThrownBy(() -> parse("quarantine = { flakes = 5, runs = 3 }\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].quarantine needs 1 <= flakes <= runs");
        assertThatThrownBy(() -> parse("quarantine = { after = 2 }\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("unknown key `after`");
    }
}
