// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.RunNotices;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** A warning jk's code says while it answers a request reaches the user with the answer. */
class NoticesTest {

    private static final Map<String, Object> SAID =
            J.obj("severity", "warning", "code", "java:stem", "message", "x.kts will not run");

    private static void say() {
        RunNotices.warnOnce("stem:/w/.jk/scripts/x.kts", () -> "jk: warning: x.kts will not run");
    }

    @Test
    void aPlansAnswerCarriesEachNoticeOncePerRequest() throws Exception {
        Map<String, Object> kept = J.obj("actions", J.list("a"), "diagnostics", J.list("own"));
        for (int request = 0; request < 2; request++) {
            Object answer = Notices.answering("plan/actions", () -> {
                say();
                say();
                return kept;
            });
            assertThat(answer).isEqualTo(J.obj("actions", J.list("a"), "diagnostics", J.list("own", SAID)));
        }
        assertThat(kept)
                .as("the host's own copy")
                .isEqualTo(J.obj("actions", J.list("a"), "diagnostics", J.list("own")));
        assertThat(Notices.answering("plan/actions", () -> kept)).isSameAs(kept);
    }

    /** jkd asks for a login while the resolve that fetches is still being answered. */
    @Test
    void whatALoginLookupSaidIsInTheNextAnswer() throws Exception {
        assertThat(Notices.answering("creds/lookup", () -> {
                    say();
                    return J.obj();
                }))
                .isEqualTo(J.obj());
        assertThat(Notices.answering("deps/resolve", J::obj)).isEqualTo(J.obj("diagnostics", J.list(SAID)));
        assertThat(Notices.answering("deps/resolve", J::obj)).isEqualTo(J.obj());
    }

    @Test
    void anExecutionHandsThemOverAsTheyAreSaid() throws Exception {
        List<Map<String, Object>> said = new ArrayList<>();
        assertThat(Notices.<String>to(said::add, () -> {
                    say();
                    return "done";
                }))
                .isEqualTo("done");
        assertThat(said).containsExactly(SAID);
    }
}
