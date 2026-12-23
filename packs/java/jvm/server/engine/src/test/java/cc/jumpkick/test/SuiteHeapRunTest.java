// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A test JVM that ran out of heap leaves a mark, which is the next JVM's no more once forgotten. */
class SuiteHeapRunTest {

    @Test
    void a_mark_says_the_heap_ran_out_until_it_is_forgotten(@TempDir Path dir) throws Exception {
        assertThat(SuiteHeapRun.ranOut(null)).isFalse();
        assertThat(SuiteHeapRun.ranOut(dir.resolve("absent"))).isFalse();
        Path other = Files.writeString(dir.resolve("results.xml"), "x");
        assertThat(SuiteHeapRun.ranOut(dir)).isFalse();

        Files.createFile(dir.resolve("oom-4711"));
        assertThat(SuiteHeapRun.ranOut(dir)).isTrue();

        SuiteHeapRun.forget(dir);
        assertThat(SuiteHeapRun.ranOut(dir)).isFalse();
        assertThat(other).exists();
    }
}
