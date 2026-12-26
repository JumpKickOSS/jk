// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.util;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.Processes;
import cc.jumpkick.testing.ChildJvm;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Queue;
import java.util.concurrent.ConcurrentLinkedQueue;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.locks.LockSupport;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

class FileLocksTest {

    @Test
    void a_hold_refuses_a_second_taker_until_it_closes(@TempDir Path dir) throws Exception {
        Path lock = dir.resolve("state/build.lock");
        FileLocks.Hold first = (FileLocks.Hold) FileLocks.tryHold(lock);
        assertThat(FileLocks.tryHold(lock)).as("held").isInstanceOf(FileLocks.Held.class);
        first.close();
        FileLocks.Probe second = FileLocks.tryHold(lock);
        assertThat(second).isInstanceOf(FileLocks.Hold.class);
        ((FileLocks.Hold) second).close();
        assertThat(lock).as("the lock file stays for the next taker").exists();
    }

    @Test
    void files_nobody_holds_are_forgotten_and_a_held_one_is_not(@TempDir Path dir) throws Exception {
        Path kept = dir.resolve("kept.lock");
        FileLocks.Hold hold = (FileLocks.Hold) FileLocks.tryHold(kept);
        int locked = FileLocks.ENTRIES_KEPT + 16; // one pass over the bound drops the idle entries
        for (int i = 0; i < locked; i++) {
            FileLocks.withLock(dir.resolve("ledger-" + i + ".lock"), () -> {});
        }

        assertThat(FileLocks.entries())
                .as("the entries stay bounded after " + locked + " files were locked")
                .isLessThanOrEqualTo(FileLocks.ENTRIES_KEPT + 2);
        assertThat(FileLocks.tryHold(kept))
                .as("the held file kept its entry: a second taker is refused")
                .isInstanceOf(FileLocks.Held.class);
        hold.close();
    }

    /**
     * Four threads take one file in turn while this thread drops idle entries as fast as it can, so
     * the file's entry is retired and made again between takes. No two bodies ever overlap. The
     * takers pause after each take: an entry someone waits for is not idle, and four that only take
     * leave none.
     */
    @Test
    void a_file_stays_exclusive_while_entries_are_dropped_around_it(@TempDir Path dir) throws Exception {
        Path hot = dir.resolve("hot.lock");
        AtomicInteger inside = new AtomicInteger();
        AtomicInteger most = new AtomicInteger();
        Queue<Throwable> failures = new ConcurrentLinkedQueue<>();
        List<Thread> takers = new ArrayList<>();
        AtomicInteger retired = new AtomicInteger();
        for (int t = 0; t < 4; t++) {
            takers.add(Thread.ofPlatform().start(() -> {
                try {
                    for (int i = 0; i < 300; i++) {
                        FileLocks.withLock(hot, () -> {
                            most.accumulateAndGet(inside.incrementAndGet(), Math::max);
                            Thread.yield();
                            inside.decrementAndGet();
                        });
                        LockSupport.parkNanos(Duration.ofMillis(1).toNanos());
                    }
                } catch (IOException | RuntimeException e) {
                    failures.add(e);
                }
            }));
        }
        while (takers.stream().anyMatch(Thread::isAlive)) {
            retired.addAndGet(FileLocks.dropIdle());
            Thread.yield();
        }
        assertThat(retired.get()).as("entries retired while the takers ran").isPositive();
        for (Thread t : takers) assertThat(t.join(Duration.ofSeconds(10))).isTrue();

        assertThat(failures).as("takers that failed").isEmpty();
        assertThat(most).as("never two bodies on one file at once").hasValue(1);
    }

    @Test
    void with_lock_runs_the_body_and_returns_its_value(@TempDir Path dir) throws Exception {
        Path lock = dir.resolve("ledger.toml.lock");
        int value = FileLocks.withLock(lock, () -> 42);
        assertThat(value).isEqualTo(42);
    }

    /**
     * A probe from inside this JVM — a second taker, a re-entered body — must not open and close a
     * channel of its own: on POSIX that would release the lock the first taker holds. The forked
     * process is the judge; it is refused while the hold is open and again inside the re-entered
     * body.
     */
    @Test
    void a_same_process_probe_keeps_the_os_lock(@TempDir Path dir) throws Exception {
        Path lock = dir.resolve("build.lock");
        FileLocks.Hold hold = (FileLocks.Hold) FileLocks.tryHold(lock);
        try {
            assertThat(FileLocks.tryHold(lock)).isInstanceOf(FileLocks.Held.class);
            assertThat(FileLocks.tryHold(lock)).isInstanceOf(FileLocks.Held.class);
            assertThat(probeFromAnotherProcess(lock)).isEqualTo("held");
        } finally {
            hold.close();
        }
        assertThat(probeFromAnotherProcess(lock)).isEqualTo("free");

        String seen = FileLocks.withLock(lock, () -> FileLocks.withLock(lock, () -> probeFromAnotherProcess(lock)));
        assertThat(seen).as("re-entry keeps the OS lock").isEqualTo("held");
        assertThat(probeFromAnotherProcess(lock)).isEqualTo("free");
    }

    /**
     * An interrupted thread taking and closing a hold must not close the
     * channel: on every platform that releases the lock while the holder still believes it holds it.
     * The forked process is the judge, and the caller's interrupt survives each call.
     */
    @Test
    void an_interrupted_holder_keeps_the_os_lock(@TempDir Path dir) throws Exception {
        Path lock = dir.resolve("build.lock");
        FileLocks.Hold hold;
        Thread.currentThread().interrupt();
        try {
            hold = (FileLocks.Hold) FileLocks.tryHold(lock);
            assertThat(Thread.currentThread().isInterrupted())
                    .as("the interrupt is kept")
                    .isTrue();
        } finally {
            Thread.interrupted();
        }
        try {
            assertThat(probeFromAnotherProcess(lock)).isEqualTo("held");
        } catch (Throwable failed) {
            hold.close();
            throw failed;
        }
        Thread.currentThread().interrupt();
        try {
            hold.close();
        } finally {
            Thread.interrupted();
        }
        assertThat(probeFromAnotherProcess(lock)).isEqualTo("free");
    }

    /** A hold and a fold on one file from one JVM share the channel: the fold runs under the hold. */
    @Test
    void with_lock_runs_under_this_jvms_own_hold(@TempDir Path dir) throws Exception {
        Path lock = dir.resolve("build.lock");
        FileLocks.Hold hold = (FileLocks.Hold) FileLocks.tryHold(lock);
        try {
            assertThat(FileLocks.withLock(lock, () -> probeFromAnotherProcess(lock)))
                    .isEqualTo("held");
        } finally {
            hold.close();
        }
        assertThat(probeFromAnotherProcess(lock)).isEqualTo("free");
    }

    /**
     * Two processes folding one counter under the lock never lose an increment: the sum of what
     * each wrote is what the file holds at the end.
     */
    @Test
    void with_lock_serialises_read_fold_write_across_processes(@TempDir Path dir) throws Exception {
        Path counter = Files.writeString(dir.resolve("counter"), "0");
        int processes = 3;
        int perProcess = 40;
        Map<ProcessBuilder, Process> running = new LinkedHashMap<>();
        for (int i = 0; i < processes; i++) {
            ProcessBuilder pb = forked(FoldMain.class, counter.toString(), Integer.toString(perProcess));
            running.put(pb, fork(pb));
        }
        for (Map.Entry<ProcessBuilder, Process> p : running.entrySet()) {
            Processes.Captured run = Processes.capture(p.getKey(), p.getValue(), Duration.ofMinutes(2));
            assertThat(run.exit())
                    .as("subprocess exit; output: " + run.output() + run.error())
                    .isZero();
        }
        assertThat(Files.readString(counter).trim()).isEqualTo(Integer.toString(processes * perProcess));
    }

    /** A probe refused by another process's hold leaves no descriptor of its own open on the file. */
    @Test
    @EnabledOnOs(OS.LINUX)
    void a_probe_refused_by_another_process_closes_its_channel(@TempDir Path dir) throws Exception {
        Path lock = dir.resolve("build.lock");
        Process holder = fork(forked(HoldMain.class, lock.toString()));
        try (BufferedReader out =
                new BufferedReader(new InputStreamReader(holder.getInputStream(), StandardCharsets.UTF_8))) {
            assertThat(out.readLine()).isEqualTo("holding");
            assertThat(FileLocks.tryHold(lock)).isInstanceOf(FileLocks.Held.class);
            assertThat(descriptorsOn(lock))
                    .as("descriptors this JVM has open on the lock file")
                    .isZero();
        } finally {
            holder.destroy();
            holder.waitFor();
        }
    }

    /** How many of this process's descriptors are open on {@code file}, read from /proc. */
    private static long descriptorsOn(Path file) throws IOException {
        Path real = file.toRealPath();
        long[] n = {0};
        PathUtil.forEachChild(Path.of("/proc/self/fd"), (fd, attrs) -> {
            try {
                if (Files.readSymbolicLink(fd).equals(real)) n[0]++;
            } catch (IOException closedMeanwhile) {
                // the listing's own descriptor, gone by now
            }
            return true;
        });
        return n[0];
    }

    /** The one-shot probe {@link ProbeMain} answers: {@code held} or {@code free}. */
    private static String probeFromAnotherProcess(Path lock) throws IOException {
        ProcessBuilder probe = forked(ProbeMain.class, lock.toString());
        Processes.Captured run = Processes.capture(probe, fork(probe), Duration.ofMinutes(1));
        String out = run.output().trim();
        assertThat(run.exit()).as(out + run.error()).isZero();
        return out;
    }

    /** A JVM running {@code main}, its stderr merged into its stdout. */
    private static ProcessBuilder forked(Class<?> main, String... args) {
        return ChildJvm.plain(new ProcessBuilder(javaCommand(main, args)).redirectErrorStream(true));
    }

    private static Process fork(ProcessBuilder pb) throws IOException {
        Process p = pb.start();
        try (OutputStream in = p.getOutputStream()) {
            // no stdin
        }
        return p;
    }

    private static Process start(List<String> cmd) throws IOException {
        return ChildJvm.plain(new ProcessBuilder(cmd).redirectErrorStream(true)).start();
    }

    private static List<String> javaCommand(Class<?> main, String... args) {
        List<String> cmd = new ArrayList<>();
        cmd.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
        cmd.add("-cp");
        cmd.add(System.getProperty("java.class.path"));
        cmd.add(main.getName());
        cmd.addAll(List.of(args));
        return cmd;
    }

    /** Subprocess body for {@link #with_lock_serialises_read_fold_write_across_processes}. */
    public static final class FoldMain {
        public static void main(String[] args) throws Exception {
            Path counter = Path.of(args[0]);
            int n = Integer.parseInt(args[1]);
            for (int i = 0; i < n; i++) {
                FileLocks.withLock(counter.resolveSibling("counter.lock"), () -> {
                    int current = Integer.parseInt(Files.readString(counter).trim());
                    AtomicWrites.replace(counter, Integer.toString(current + 1));
                });
            }
        }
    }

    /** Subprocess body: take the lock, say so, and keep it until killed. */
    public static final class HoldMain {
        public static void main(String[] args) throws Exception {
            FileLocks.Probe probe = FileLocks.tryHold(Path.of(args[0]));
            System.out.println(probe instanceof FileLocks.Hold ? "holding" : "not holding: " + probe);
            System.out.flush();
            Thread.sleep(Long.MAX_VALUE);
        }
    }

    /** Subprocess body: probe the lock once and say what was found. */
    public static final class ProbeMain {
        public static void main(String[] args) throws Exception {
            switch (FileLocks.tryHold(Path.of(args[0]))) {
                case FileLocks.Hold hold -> {
                    hold.close();
                    System.out.println("free");
                }
                case FileLocks.Held held -> System.out.println("held");
                case FileLocks.Unavailable unavailable -> System.out.println("unavailable: " + unavailable.reason());
            }
        }
    }

    /** Subprocess body: probe the lock once per line on stdin and answer each as {@link ProbeMain} does. */
    public static final class ProbeLoopMain {
        public static void main(String[] args) throws Exception {
            Path lock = Path.of(args[0]);
            BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8));
            while (in.readLine() != null) {
                switch (FileLocks.tryHold(lock)) {
                    case FileLocks.Hold hold -> {
                        hold.close();
                        System.out.println("free");
                    }
                    case FileLocks.Held held -> System.out.println("held");
                    case FileLocks.Unavailable unavailable ->
                        System.out.println("unavailable: " + unavailable.reason());
                }
                System.out.flush();
            }
        }
    }
}
