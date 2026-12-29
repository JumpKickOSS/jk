// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.RunNotices;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;

/** What a resolve notes of its own answer goes to who asked for it, every time it is met. */
class SolveNoticesTest {

    @Test
    void aNoticeOfTheAnswerIsTheCallersOnceEachResolve() throws Exception {
        for (int resolve = 0; resolve < 2; resolve++) {
            List<String> told = new ArrayList<>();
            String answer = SolveNotices.to(told::add, () -> {
                RunNotices.warnOnce("repo-unreachable:corp", () -> "jk: warning: corp does not answer");
                RunNotices.warnOnce("repo-unreachable:corp", () -> "jk: warning: corp does not answer");
                RunNotices.warnOnce("repo-url-userinfo:corp", () -> "jk: warning: corp has a login in its URL");
                RunNotices.warnOnce("something-else", () -> "jk: warning: of this host's");
                return "lock";
            });
            assertThat(answer).isEqualTo("lock");
            assertThat(told).containsExactly("corp does not answer", "corp has a login in its URL");
        }
    }
}
