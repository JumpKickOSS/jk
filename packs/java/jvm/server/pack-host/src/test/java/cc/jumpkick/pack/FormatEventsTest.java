// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

class FormatEventsTest {

    private static final String STREAM = """
            {"t":"file","path":"A.java","status":"slow","msg":"still formatting after 577 ms"}
            {"t":"file","path":"A.java","status":"clean"}
            {"t":"file","path":"B.java","status":"changed"}
            {"t":"file","path":"C.java","status":"error","msg":"parse error"}
            not json
            {"t":"summary"}
            """;

    /** A slow file is a warning, its clean verdict counts; a changed one is a finding only under --check. */
    @Test
    void aSlowFileIsAWarningAndItsVerdictCounts() {
        FormatEvents.Tally check = FormatEvents.read(STREAM, true);
        assertThat(check.clean()).isEqualTo(1);
        assertThat(check.changed()).isEqualTo(1);
        assertThat(check.errors()).isEqualTo(2);
        assertThat(check.diagnostics())
                .extracting(d -> d.get("severity") + " " + d.get("message"))
                .containsExactly(
                        "warning still formatting after 577 ms",
                        "error not formatted (jk format rewrites it)",
                        "error not formatted: parse error");
        FormatEvents.Tally apply = FormatEvents.read(STREAM, false);
        assertThat(apply.errors()).isEqualTo(1);
    }

    /** A file the formatter leaves alone (generated source) is no finding, under --check or not. */
    @Test
    void aSkippedFileCountsAsClean() {
        String stream = """
                {"t":"file","path":"Generated.java","status":"skipped"}
                """;
        for (boolean check : new boolean[] {true, false}) {
            FormatEvents.Tally t = FormatEvents.read(stream, check);
            assertThat(t.clean()).isEqualTo(1);
            assertThat(t.errors()).isZero();
            assertThat(t.diagnostics()).isEmpty();
        }
    }
}
