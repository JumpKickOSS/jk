// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.Test;

class TestJvmGateTest {

    /**
     * A split suite's JVM past its first waits while another suite runs a test JVM, starts as soon
     * as that suite's last one ends, and never waits for its own suite's JVMs; a run that ran out of
     * classes, or was cancelled, stops waiting.
     */
    @Test
    void aSuitesExtraJvmWaitsForTheOtherSuitesJvmsAndNotForItsOwn() throws Exception {
        Object testlib = new Object();
        Object tests = new Object();
        TestJvmGate.started(tests);
        assertThat(TestJvmGate.awaitAlone(tests, () -> false))
                .as("its own JVM only")
                .isFalse();
        TestJvmGate.started(testlib);
        TestJvmGate.started(testlib);
        CompletableFuture<Boolean> extra = CompletableFuture.supplyAsync(() -> {
            try {
                return TestJvmGate.awaitAlone(tests, () -> false);
            } catch (InterruptedException e) {
                throw new IllegalStateException(e);
            }
        });
        Thread.sleep(200);
        assertThat(extra).isNotDone();
        TestJvmGate.ended(testlib);
        Thread.sleep(200);
        assertThat(extra).as("one of the other suite's JVMs still runs").isNotDone();
        TestJvmGate.ended(testlib);
        assertThat(extra.get(5, TimeUnit.SECONDS)).as("it waited").isTrue();

        TestJvmGate.started(testlib);
        AtomicBoolean done = new AtomicBoolean(true);
        assertThat(TestJvmGate.awaitAlone(tests, done::get))
                .as("the queue ran out")
                .isFalse();
        TestJvmGate.ended(testlib);
        TestJvmGate.ended(tests);
    }
}
