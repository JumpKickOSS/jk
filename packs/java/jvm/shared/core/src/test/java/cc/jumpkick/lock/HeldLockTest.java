// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.JkThreads;
import java.util.Arrays;
import java.util.List;
import org.junit.jupiter.api.Test;

/** The lock a run holds is what every thread of it reads, and nothing reads it outside. */
class HeldLockTest {

    @Test
    void a_held_lock_is_read_on_every_thread_of_the_run_and_nowhere_else() throws Exception {
        assertThat(HeldLock.get()).isNull();
        Lockfile lock = new Lockfile(List.of());
        List<Lockfile> read = HeldLock.holding(
                lock,
                () -> Arrays.asList(
                        HeldLock.get(),
                        JkThreads.platform().submit(() -> HeldLock.get()).get()));
        assertThat(read).hasSize(2).allSatisfy(r -> assertThat(r).isSameAs(lock));
        assertThat(HeldLock.get()).isNull();
    }
}
