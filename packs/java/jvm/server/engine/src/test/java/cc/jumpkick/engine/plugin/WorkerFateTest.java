// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

/** An exhausted heap is told from every other memory error by what the JVM prints. */
class WorkerFateTest {

    @Test
    void only_the_heap_banners_name_an_exhausted_heap() {
        assertThat(WorkerFate.mentionsHeap("Terminating due to java.lang.OutOfMemoryError: Java heap space"))
                .isTrue();
        assertThat(WorkerFate.mentionsHeap("java.lang.OutOfMemoryError: GC overhead limit exceeded"))
                .isTrue();
        assertThat(WorkerFate.mentionsHeap("java.lang.OutOfMemoryError: Metaspace"))
                .isFalse();
        assertThat(WorkerFate.mentionsHeap("java.lang.OutOfMemoryError: Direct buffer memory"))
                .isFalse();
        assertThat(WorkerFate.mentionsHeap(null)).isFalse();
    }
}
