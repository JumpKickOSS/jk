// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.JkThreads;
import java.io.ByteArrayOutputStream;
import java.io.PipedInputStream;
import java.io.PipedOutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/** A planning request that goes quiet has the host's threads in the log, so its stall can be read there. */
class SilentCallTest {

    private final ByteArrayOutputStream log = new ByteArrayOutputStream();
    private final CountDownLatch release = new CountDownLatch(1);

    @Test
    void aSilentResolveLogsWhatEveryThreadDoes() throws Exception {
        String said = serve("deps/resolve", "virtual threads:", rpc -> {
            CountDownLatch parked = new CountDownLatch(1);
            Thread.ofVirtual().start(() -> stuckOnAVirtualThread(parked));
            parked.await();
            stuck();
        });
        assertThat(said)
                .contains("pack-host: deps/resolve has sent jkd nothing for ")
                .contains("SilentCallTest.stuck(")
                .contains("SilentCallTest.stuckOnAVirtualThread(");
    }

    @Test
    void oneWaitingForJkdSaysSoWithoutThem() throws Exception {
        String said = serve("deps/resolve", "unanswered", rpc -> {
            JkThreads.platform()
                    .submit(() -> rpc.call("fetch/get", J.obj("token", "r1", "url", "https://example.invalid/a")));
            stuck();
        });
        assertThat(said).contains("its requests to jkd still unanswered: 1").doesNotContain("SilentCallTest.stuck(");
    }

    @Test
    void aCompileIsNotWatched() {
        assertThat(SilentCall.watches("worker/execute")).isFalse();
        assertThat(SilentCall.watches("plan/actions")).isTrue();
    }

    private interface Body {
        void run(Rpc rpc) throws Exception;
    }

    /** What the log holds once it says {@code until}, {@code method} serving a request that runs {@code body}. */
    private String serve(String method, String until, Body body) throws Exception {
        String request = "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"" + method + "\",\"params\":{\"token\":\"r1\"}}\n";
        // Open until the test ends: at end of input jkd is gone, and nothing it was asked is waited for.
        PipedOutputStream jkd = new PipedOutputStream();
        Rpc rpc = new Rpc(
                new PipedInputStream(jkd),
                new ByteArrayOutputStream(),
                new PrintStream(log, true, StandardCharsets.UTF_8),
                Duration.ofMillis(300));
        rpc.on(method, (p, c) -> {
            body.run(rpc);
            return J.obj();
        });
        Thread server = Thread.ofPlatform().start(() -> {
            try {
                rpc.serve();
            } catch (Exception e) {
                throw new IllegalStateException(e);
            }
        });
        jkd.write(request.getBytes(StandardCharsets.UTF_8));
        jkd.flush();
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(30);
        while (!text().contains(until) && System.nanoTime() < deadline) Thread.sleep(20);
        // The dump is written after its heading, in the same line of the log.
        Thread.sleep(50);
        release.countDown();
        jkd.close();
        server.join();
        return text();
    }

    private String text() {
        return log.toString(StandardCharsets.UTF_8);
    }

    private void stuck() throws InterruptedException {
        release.await();
    }

    private void stuckOnAVirtualThread(CountDownLatch parked) {
        parked.countDown();
        try {
            release.await();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }
}
