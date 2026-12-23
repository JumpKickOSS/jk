// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.workspace;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.TaskForecast;
import org.junit.jupiter.api.Test;

/** The estimate re-prices when a module it guessed at can be read off a sibling's outputs. */
class ProvisionalWatchTest {

    @Test
    void a_guessed_verdict_is_provisional_and_a_lookup_is_not() {
        assertThat(new TaskForecast.Task(
                                "compile-java",
                                TaskForecast.Status.RUN,
                                "likely recompile · API changed in core: Core.java (hint)",
                                null)
                        .provisional())
                .isTrue();
        assertThat(new TaskForecast.Task(
                                "compile-java", TaskForecast.Status.RUN, "recompile · dependency changed", null)
                        .provisional())
                .isTrue();
        assertThat(new TaskForecast.Task(
                                "compile-java", TaskForecast.Status.PARTIAL, "compile · 1 source changed", null)
                        .provisional())
                .isFalse();
    }
}
