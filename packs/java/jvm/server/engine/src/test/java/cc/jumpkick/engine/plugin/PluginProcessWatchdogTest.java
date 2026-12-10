// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;

/**
 * The converse inactivity watchdog: a child that goes silent past the window is force-killed
 * (including descendants that would otherwise keep the stdout pipe open) and the conversation
 * returns its non-zero exit instead of blocking forever.
 */
class PluginProcessWatchdogTest {

    @Test
    void a_silent_child_is_killed_after_the_idle_window() throws Exception {
        Path sh = Path.of("/bin/sh");
        assumeTrue(Files.isExecutable(sh), "POSIX shell required");

        Instant start = Instant.now();
        // sleep is a child of sh and inherits stdout; killing only the shell would leave
        // readLine blocked until sleep exits — the watchdog must tear down the whole tree.
        int exit = PluginProcess.converse(
                        List.of(sh.toString(), "-c", "echo '##JKT:{\"event\":\"hello\"}'; sleep 30"),
                        WorkerEnv.strict(),
                        null,
                        "##JKT:",
                        (json, convo) -> {},
                        null,
                        400L)
                .code();

        assertThat(exit).isNotZero();
        // LIVENESS, not performance: the watchdog was given 400ms and the child would otherwise
        // hold the job open indefinitely. 15s is ~37x the watchdog on purpose; a tight budget here
        // would be a measurement of this machine.
        assertThat(Duration.between(start, Instant.now()))
                .as("the 400ms watchdog fired instead of the job wedging")
                .isLessThan(Duration.ofSeconds(15));
    }

    @Test
    void a_silent_one_shot_child_is_killed_after_the_idle_window() throws Exception {
        Path sh = Path.of("/bin/sh");
        assumeTrue(Files.isExecutable(sh), "POSIX shell required");

        // The single suite JVM is a one-shot run, not a conversation; it has the same watchdog.
        Instant start = Instant.now();
        int exit = PluginProcess.run(
                        List.of(sh.toString(), "-c", "echo '##JKT:{\"event\":\"hello\"}'; sleep 30"),
                        WorkerEnv.strict(),
                        null,
                        "##JKT:",
                        json -> {},
                        null,
                        400L,
                        LearnedHeaps.engine())
                .code();

        assertThat(exit).isNotZero();
        // LIVENESS: 15s is a hang detector for a 400ms watchdog, not a budget.
        assertThat(Duration.between(start, Instant.now()))
                .as("the 400ms watchdog fired instead of the run waiting out the sleep")
                .isLessThan(Duration.ofSeconds(15));
    }

    /**
     * The watchdog kills the silent child, then closes the parent's end of its stdout. The reader
     * may see that close before the kill is known to have ended the child: the kill is still
     * reported as the child's exit, not as a pipe that failed. Here the reader always sees the close
     * first, and the child stays alive to Java until someone waits for it.
     */
    @Test
    void a_watchdog_kill_whose_close_the_reader_sees_first_is_the_childs_exit() throws Exception {
        Path sh = Path.of("/bin/sh");
        assumeTrue(Files.isExecutable(sh), "POSIX shell required");

        AtomicReference<SettlesWhenWaitedFor> forked = new AtomicReference<>();
        PluginProcess.Starter production = PluginProcess.starter(LearnedHeaps.engine());
        int exit = PluginProcess.converse(
                        List.of(sh.toString(), "-c", "echo '##JKT:{\"event\":\"hello\"}'; sleep 30"),
                        WorkerEnv.strict(),
                        null,
                        "##JKT:",
                        (json, convo) -> {},
                        null,
                        400L,
                        (pb, heap) -> {
                            SettlesWhenWaitedFor p = new SettlesWhenWaitedFor(production.start(pb, heap));
                            forked.set(p);
                            return p;
                        })
                .code();

        assertThat(forked.get().stdout.readerSawTheClose)
                .as("the reader saw the watchdog's close while the child was still alive to Java")
                .isTrue();
        assertThat(exit).isNotZero();
    }

    @Test
    void an_orphan_holding_stdout_does_not_wedge_the_job() throws Exception {
        Path sh = Path.of("/bin/sh");
        assumeTrue(Files.isExecutable(sh), "POSIX shell required");

        // The shell exits at once, leaving a backgrounded sleep that inherited the stdout write
        // end. Reparented on Linux, it is invisible to descendants() and produces no EOF — the
        // root-exit drain grace must unwedge the conversation instead of blocking until the
        // orphan dies. No idle timeout: this is the non-watchdog path. The grace is shortened from
        // the production default; the path taken is the same.
        Instant start = Instant.now();
        int exit = PluginProcess.converse(
                        List.of(sh.toString(), "-c", "echo '##JKT:{\"event\":\"hello\"}'; sleep 30 & exit 0"),
                        WorkerEnv.strict(),
                        "##JKT:",
                        (json, convo) -> {},
                        0L,
                        200L)
                .code();

        assertThat(exit).isZero();
        // LIVENESS, not performance: with no watchdog (0L) the guard being tested is that an orphan
        // holding stdout cannot wedge the job. 20s is a hang detector, not a budget.
        assertThat(Duration.between(start, Instant.now()))
                .as("the job finished rather than wedging on the orphan's stdout handle")
                .isLessThan(Duration.ofSeconds(20));
    }

    @Test
    void a_chatty_child_is_left_alone() throws Exception {
        Path sh = Path.of("/bin/sh");
        assumeTrue(Files.isExecutable(sh), "POSIX shell required");

        int exit = PluginProcess.converse(
                        List.of(
                                sh.toString(),
                                "-c",
                                "for i in 1 2 3 4; do echo '##JKT:{\"event\":\"tick\"}'; sleep 0.2; done"),
                        WorkerEnv.strict(),
                        null,
                        "##JKT:",
                        (json, convo) -> {},
                        null,
                        600L)
                .code();

        assertThat(exit).isZero();
    }

    /**
     * The watchdog's kill is owed on time however busy the virtual-thread scheduler is: on a
     * virtual thread it would wait for a carrier while a plan spinning on every one of them holds
     * them, so it runs on a daemon platform thread and still kills the silent child.
     */
    @Test
    void the_watchdog_runs_on_a_platform_thread_and_kills_the_silent_child() throws Exception {
        String java = System.getProperty("java.home") + "/bin/java";
        Process child = new ProcessBuilder(
                        java, "-cp", System.getProperty("java.class.path"), SleepForever.class.getName())
                .redirectErrorStream(true)
                .start();
        try {
            Thread watchdog = PluginProcess.startWatchdog(new PluginProcess.Stopper(child), new AtomicLong(0L), 200L);
            assertThat(watchdog.isVirtual())
                    .as("the watchdog holds no virtual-thread carrier")
                    .isFalse();
            assertThat(watchdog.isDaemon())
                    .as("the watchdog never keeps the engine alive")
                    .isTrue();
            assertThat(child.waitFor(15, TimeUnit.SECONDS))
                    .as("the 200ms watchdog killed the child")
                    .isTrue();
            watchdog.join(TimeUnit.SECONDS.toMillis(15));
            assertThat(watchdog.isAlive()).isFalse();
        } finally {
            child.destroyForcibly();
        }
    }

    /**
     * {@code root}, alive to its parent until someone waits for it once its stdout was closed, as a
     * killed child is until the JDK has reaped it; its stdout ends only by that close.
     */
    private static final class SettlesWhenWaitedFor extends Process {
        private final Process root;
        final ClosedBeforeEnd stdout;
        private final AtomicBoolean waited = new AtomicBoolean();

        SettlesWhenWaitedFor(Process root) {
            this.root = root;
            this.stdout = new ClosedBeforeEnd(root.getInputStream());
        }

        @Override
        public boolean isAlive() {
            return root.isAlive() || (stdout.closed.getCount() == 0 && !waited.get());
        }

        @Override
        public int waitFor() throws InterruptedException {
            int code = root.waitFor();
            waited.set(true);
            return code;
        }

        @Override
        public boolean waitFor(long timeout, TimeUnit unit) throws InterruptedException {
            boolean ended = root.waitFor(timeout, unit);
            if (ended) waited.set(true);
            return ended;
        }

        @Override
        public CompletableFuture<Process> onExit() {
            return root.onExit().thenApply(p -> this);
        }

        @Override
        public InputStream getInputStream() {
            return stdout;
        }

        @Override
        public OutputStream getOutputStream() {
            return root.getOutputStream();
        }

        @Override
        public InputStream getErrorStream() {
            return root.getErrorStream();
        }

        @Override
        public int exitValue() {
            return root.exitValue();
        }

        @Override
        public long pid() {
            return root.pid();
        }

        @Override
        public ProcessHandle toHandle() {
            return root.toHandle();
        }

        @Override
        public void destroy() {
            root.destroy();
        }

        @Override
        public Process destroyForcibly() {
            root.destroyForcibly();
            return this;
        }
    }

    /** A child's stdout whose reader, at its end, waits for the parent's close and fails on it. */
    private static final class ClosedBeforeEnd extends InputStream {
        private final InputStream in;
        final CountDownLatch closed = new CountDownLatch(1);
        volatile boolean readerSawTheClose;

        ClosedBeforeEnd(InputStream in) {
            this.in = in;
        }

        @Override
        public int read() throws IOException {
            byte[] one = new byte[1];
            return read(one, 0, 1) < 0 ? -1 : one[0] & 0xff;
        }

        @Override
        public int read(byte[] b, int off, int len) throws IOException {
            int n = closed.getCount() == 0 ? -1 : in.read(b, off, len);
            if (n >= 0) return n;
            try {
                closed.await();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            readerSawTheClose = true;
            throw new IOException("Stream closed");
        }

        @Override
        public void close() throws IOException {
            closed.countDown();
            in.close();
        }
    }
}
