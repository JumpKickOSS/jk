// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.Test;

/** A test JVM's output is read until its runner's return, and given up soon after it. */
class OutputDrainTest {

    @Test
    void outputStillInThePipePastTheShortBoundIsReadWhileTheReturnIsNot() throws Exception {
        CompletableFuture<Void> pump = new CompletableFuture<>();
        AtomicBoolean returned = new AtomicBoolean();
        CompletableFuture.runAsync(
                () -> {
                    returned.set(true);
                    pump.complete(null);
                },
                CompletableFuture.delayedExecutor(400, TimeUnit.MILLISECONDS));
        assertThat(OutputDrain.toTheEnd(pump, returned::get, 20, 60_000)).isTrue();
    }

    @Test
    void aPipeHeldOpenAfterTheReturnIsGivenUp() throws Exception {
        CompletableFuture<Void> pump = new CompletableFuture<>();
        assertThat(OutputDrain.toTheEnd(pump, () -> true, 100, 60_000)).isFalse();
        assertThat(pump).isCancelled();
    }

    @Test
    void aJvmThatNeverReturnedIsGivenUpToo() throws Exception {
        CompletableFuture<Void> pump = new CompletableFuture<>();
        assertThat(OutputDrain.toTheEnd(pump, () -> false, 20, 200)).isFalse();
        assertThat(pump).isCancelled();
    }
}
