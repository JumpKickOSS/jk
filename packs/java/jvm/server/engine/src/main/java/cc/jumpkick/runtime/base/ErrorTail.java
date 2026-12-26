// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.host.PickedUpOptions;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.util.ArrayDeque;
import java.util.Deque;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * The last lines a resident child wrote to stderr, read by a thread its owner starts on this for as
 * long as the child lives, so the pipe never fills. What a failure quotes: a JVM that dies says why there and
 * nowhere else.
 */
final class ErrorTail implements Runnable {

    private static final int LINES = 40;

    /** Longest wait for the last lines of a child that just ended. */
    private static final long SETTLE_MILLIS = 1000;

    private final Process child;
    private final Deque<String> lines = new ArrayDeque<>();
    private final CountDownLatch ended = new CountDownLatch(1);

    ErrorTail(Process child) {
        this.child = child;
    }

    @Override
    public void run() {
        try (BufferedReader in =
                new BufferedReader(new InputStreamReader(child.getErrorStream(), StandardCharsets.UTF_8))) {
            for (String line; (line = in.readLine()) != null; ) {
                synchronized (lines) {
                    if (lines.size() == LINES) lines.removeFirst();
                    lines.addLast(line);
                }
            }
        } catch (IOException ended) {
            // The pipe went with the child; what was read is the tail.
        } finally {
            ended.countDown();
        }
    }

    /** What the child said last, "" when nothing; waits a moment for the end of one that is gone. */
    String text() throws InterruptedException {
        if (!child.isAlive()) ended.await(SETTLE_MILLIS, TimeUnit.MILLISECONDS);
        synchronized (lines) {
            return PickedUpOptions.drop(String.join("\n", lines)).strip();
        }
    }
}
