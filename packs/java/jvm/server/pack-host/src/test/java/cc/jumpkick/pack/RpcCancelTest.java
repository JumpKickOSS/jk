// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/**
 * A request to jkd whose caller is interrupted (a fetch/get leg that lost to an earlier
 * repository's answer) is cancelled at jkd too, so jkd stops the work instead of finishing a
 * request nobody waits for.
 */
class RpcCancelTest {

    @Test
    void anInterruptedCallTellsThePeerToCancelIt() throws Exception {
        ByteArrayOutputStream wire = new ByteArrayOutputStream();
        Rpc rpc = new Rpc(
                new ByteArrayInputStream(new byte[0]),
                wire,
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        CompletableFuture<Throwable> ended = new CompletableFuture<>();
        Thread caller = Thread.ofPlatform().start(() -> {
            try {
                rpc.call("fetch/get", J.obj("url", "https://example.invalid/a.pom"));
                ended.complete(null);
            } catch (Throwable t) {
                ended.complete(t);
            }
        });
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
        while (!wire.toString(StandardCharsets.UTF_8).contains("fetch/get") && System.nanoTime() < deadline) {
            Thread.sleep(5);
        }
        caller.interrupt();

        assertThat(ended.get(5, TimeUnit.SECONDS)).isInstanceOf(InterruptedException.class);
        String[] lines = wire.toString(StandardCharsets.UTF_8).split("\n");
        assertThat(lines).hasSize(2);
        assertThat(lines[0]).contains("\"method\":\"fetch/get\"").contains("\"id\":1");
        assertThat(lines[1])
                .contains("\"method\":\"$/cancel\"")
                .contains("\"id\":1")
                .doesNotContain("\"result\"");
    }
}
