// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jsonl.MiniJson;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.io.PipedInputStream;
import java.io.PipedOutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.FileSystemException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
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

    /** A notification is served before the request sent after it; one whose handler fails is not the host's end. */
    @Test
    void aNotificationIsServedBeforeTheRequestAfterIt() throws Exception {
        ByteArrayOutputStream wire = new ByteArrayOutputStream();
        ByteArrayOutputStream sent = new ByteArrayOutputStream();
        send(sent, J.obj("jsonrpc", "2.0", "method", "workspace/hold", "params", J.obj("root", "bad")));
        send(sent, J.obj("jsonrpc", "2.0", "method", "workspace/hold", "params", J.obj("root", "/w")));
        send(sent, J.obj("jsonrpc", "2.0", "id", 1, "method", "member/read", "params", Map.of()));
        Rpc rpc = new Rpc(
                new ByteArrayInputStream(sent.toByteArray()),
                wire,
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        List<String> held = new ArrayList<>();
        rpc.onNotification("workspace/hold", p -> {
            if (J.str(p, "root", "").equals("bad")) throw new IllegalArgumentException("no such root");
            held.add(J.str(p, "root"));
        });
        rpc.on("member/read", (p, c) -> J.obj("held", new ArrayList<Object>(held)));
        rpc.serve();
        assertThat(wire.toString(StandardCharsets.UTF_8)).contains("\"held\":[\"/w\"]");
    }

    /** A file that could not be written is answered in its own words; a defect names its type and the call. */
    @Test
    void aFailedFileIsAnsweredInItsOwnWords() throws Exception {
        assertThat(answerTo(new FileSystemException("C:\\w\\app.jar", null, "in use by another process")))
                .contains("\"message\":\"C:\\\\w\\\\app.jar: in use by another process\"");
        assertThat(answerTo(new IllegalStateException("no spec")))
                .contains("\"message\":\"worker/execute: java.lang.IllegalStateException: no spec\"");
    }

    private static String answerTo(Exception failure) throws Exception {
        ByteArrayOutputStream wire = new ByteArrayOutputStream();
        ByteArrayOutputStream request = new ByteArrayOutputStream();
        send(request, J.obj("jsonrpc", "2.0", "id", 1, "method", "worker/execute", "params", Map.of()));
        Rpc rpc = new Rpc(
                new ByteArrayInputStream(request.toByteArray()),
                wire,
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        rpc.on("worker/execute", (p, c) -> {
            throw failure;
        });
        rpc.serve();
        return wire.toString(StandardCharsets.UTF_8);
    }

    /**
     * A cancel does not interrupt a compile's thread, however early it comes: javac's lasting
     * state in this JVM would break for every later compile.
     */
    @Test
    void aCancelInterruptsOnlyTheRequestsThatStopWhenCancelled() throws Exception {
        assertThat(interruptedByACancel(J.obj("spec", J.obj("op", "compile")))).isFalse();
        assertThat(interruptedByACancel(J.obj("spec", J.obj("op", "")))).isFalse();
        assertThat(interruptedByACancel(J.obj("spec", J.obj("op", "test")))).isTrue();
    }

    /** Whether a cancel already served when a worker's request with {@code params} looks interrupts it. */
    private static boolean interruptedByACancel(Map<String, Object> params) throws Exception {
        CountDownLatch running = new CountDownLatch(1);
        CountDownLatch cancelServed = new CountDownLatch(1);
        CompletableFuture<Boolean> interrupted = new CompletableFuture<>();
        try (PipedOutputStream peer = new PipedOutputStream();
                PipedInputStream in = new PipedInputStream(peer)) {
            Rpc rpc = new Rpc(
                    in,
                    new ByteArrayOutputStream(),
                    new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
            rpc.on(
                    "worker/execute",
                    (p, c) -> {
                        running.countDown();
                        boolean seen = false;
                        while (cancelServed.getCount() > 0) {
                            try {
                                cancelServed.await();
                            } catch (InterruptedException e) {
                                seen = true;
                            }
                        }
                        interrupted.complete(seen || Thread.interrupted());
                        return Map.of();
                    },
                    PackWorkerMain::interruptible);
            // Served on the reading thread, so after the cancel sent before it.
            rpc.on("worker/hello", (p, c) -> {
                cancelServed.countDown();
                return Map.of();
            });
            Thread serving = Thread.ofPlatform().start(() -> {
                try {
                    rpc.serve();
                } catch (IOException e) {
                    interrupted.completeExceptionally(e);
                }
            });
            send(peer, J.obj("jsonrpc", "2.0", "id", 1, "method", "worker/execute", "params", params));
            assertThat(running.await(10, TimeUnit.SECONDS)).isTrue();
            send(peer, J.obj("jsonrpc", "2.0", "method", "$/cancel", "params", J.obj("id", 1)));
            send(peer, J.obj("jsonrpc", "2.0", "id", 2, "method", "worker/hello", "params", J.obj()));
            boolean answer = interrupted.get(10, TimeUnit.SECONDS);
            peer.close();
            serving.join(TimeUnit.SECONDS.toMillis(10));
            return answer;
        }
    }

    private static void send(OutputStream peer, Map<String, Object> message) throws IOException {
        peer.write((MiniJson.write(message) + "\n").getBytes(StandardCharsets.UTF_8));
        peer.flush();
    }

    /** A cancel that comes before the request has its thread: only one that may be interrupted is. */
    @Test
    void aCancelBeforeTheRequestStartsHolds() {
        for (boolean interruptible : new boolean[] {true, false}) {
            Rpc.Call call = new Rpc.Call(1, interruptible);
            call.cancel();
            call.begin();
            assertThat(Thread.interrupted()).isEqualTo(interruptible);
            call.end();
        }
    }

    /** A request may run on the reading thread, which goes on: a cancel after its end interrupts nothing. */
    @Test
    void aCancelAfterTheRequestEndedInterruptsNothing() {
        Rpc.Call call = new Rpc.Call(1, true);
        call.begin();
        call.end();
        call.cancel();
        assertThat(Thread.interrupted()).isFalse();
        assertThat(call.cancelled).isTrue();
    }
}
