// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

/** The script host runs on a heap of its own size and dies when it is out of it. */
class KtsSessionHeapTest {

    @Test
    void the_heap_and_the_exit_on_out_of_memory_go_right_after_the_java_binary() {
        assertThat(KtsSession.withHeap(List.of("/usr/bin/java", "-cp", "host.jar", "Main")))
                .containsExactly("/usr/bin/java", "-Xmx512m", "-XX:+ExitOnOutOfMemoryError", "-cp", "host.jar", "Main");
    }
}
