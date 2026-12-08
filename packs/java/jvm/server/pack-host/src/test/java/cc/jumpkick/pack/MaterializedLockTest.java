// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ConcurrentLinkedQueue;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.TimeUnit;
import java.util.stream.Stream;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@link Plugins#materializedLock(String)}: the file a plan's tool fetch reads its {@code [[tool]]}
 * rows from, named by the lock text's digest under the jk home's cache. Two members with the same
 * lock (two workspaces whose apps resolve alike) are planned at once by two pack hosts, one
 * process each, and materialize the same file; within one host, two requests may too. A caller
 * must read the whole lock, never a file another writer has removed or not finished.
 */
class MaterializedLockTest {

    @TempDir
    Path tmp;

    @BeforeEach
    void home() throws Exception {
        Path home = Files.createDirectories(tmp.resolve("jkhome"));
        System.setProperty("jk.env.JK_HOME", home.toString());
        System.setProperty("jk.env.JK_STORE_DIR", home.resolve("store").toString());
    }

    @AfterEach
    void reset() {
        System.clearProperty("jk.env.JK_HOME");
        System.clearProperty("jk.env.JK_STORE_DIR");
    }

    /** A lock of {@code rows} {@code [[tool]]} rows, distinct per {@code round}. */
    static String lock(int round, int rows) {
        StringBuilder sb = new StringBuilder("version = 1\ngenerated-by = \"jk test\"\n");
        for (int i = 0; i < rows; i++) {
            sb.append("\n[[tool]]\ncoordinate = \"org.example:tool-")
                    .append(round)
                    .append('-')
                    .append(i)
                    .append("\"\nversion    = \"1.0.0\"\nchecksum   = \"sha256:")
                    .append("0".repeat(64))
                    .append("\"\n");
        }
        return sb.toString();
    }

    /** What a plan's read of the materialized lock sees wrong, or null when it reads it whole. */
    static String misread(Path f, String text) {
        try {
            if (!Files.isRegularFile(f)) return "no file";
            String read = Files.readString(f, StandardCharsets.UTF_8);
            return read.equals(text) ? null : "read " + read.length() + " of " + text.length() + " chars";
        } catch (Exception e) {
            return String.valueOf(e);
        }
    }

    @Test
    void threadsMaterializingOneLockAtOnceEachReadTheWholeLock() throws Exception {
        int threads = 8;
        List<String> faults = new ArrayList<>();
        for (int round = 0; round < 40; round++) {
            String text = lock(round, 2_000);
            CyclicBarrier start = new CyclicBarrier(threads);
            ConcurrentLinkedQueue<String> seen = new ConcurrentLinkedQueue<>();
            List<Thread> running = new ArrayList<>();
            for (int t = 0; t < threads; t++) {
                running.add(Thread.ofPlatform().start(() -> {
                    try {
                        start.await();
                        for (int again = 0; again < 4; again++) {
                            String wrong = misread(Plugins.materializedLock(text), text);
                            if (wrong != null) seen.add(wrong);
                        }
                    } catch (Exception | Error e) {
                        seen.add(String.valueOf(e));
                    }
                }));
            }
            for (Thread t : running) t.join();
            faults.addAll(seen);
        }
        assertThat(faults).isEmpty();
        assertNoStagingLeft();
    }

    /**
     * Pack hosts are processes: each of {@code PROCESSES} JVMs materializes the same lock texts in
     * the same time slots and reads its file again and again right after, as a plan reads it while
     * the other host's plan is still landing the same file.
     */
    @Test
    void processesMaterializingOneLockAtOnceEachReadTheWholeLock() throws Exception {
        int processes = 4;
        long t0 = System.currentTimeMillis() + 3_000; // after every child JVM is up
        String java = Path.of(System.getProperty("java.home"), "bin", "java").toString();
        List<Process> children = new ArrayList<>();
        for (int i = 0; i < processes; i++) {
            children.add(new ProcessBuilder(
                            java,
                            "-cp",
                            System.getProperty("java.class.path"),
                            "-Djk.env.JK_HOME=" + System.getProperty("jk.env.JK_HOME"),
                            "-Djk.env.JK_STORE_DIR=" + System.getProperty("jk.env.JK_STORE_DIR"),
                            Child.class.getName(),
                            Long.toString(t0))
                    .redirectErrorStream(true)
                    .redirectOutput(tmp.resolve("child-" + i + ".txt").toFile())
                    .start());
        }
        List<String> faults = new ArrayList<>();
        for (int i = 0; i < processes; i++) {
            Process p = children.get(i);
            if (!p.waitFor(2, TimeUnit.MINUTES)) {
                p.destroyForcibly();
                faults.add("child " + i + " did not finish");
                continue;
            }
            String out = Files.readString(tmp.resolve("child-" + i + ".txt"));
            if (p.exitValue() != 0 || !out.contains("faults=0")) faults.add("child " + i + ": " + out.strip());
        }
        assertThat(faults).isEmpty();
        assertNoStagingLeft();
    }

    /** A pack host's part in the test above: its slots, its reads, its faults on stdout. */
    public static final class Child {
        static final int SLOTS = 60;
        static final long SLOT_MILLIS = 40;

        public static void main(String[] args) throws Exception {
            long t0 = Long.parseLong(args[0]);
            int faults = 0;
            String first = null;
            for (int slot = 0; slot < SLOTS; slot++) {
                String text = lock(slot, 2_000);
                long at = t0 + slot * SLOT_MILLIS;
                long wait = at - System.currentTimeMillis();
                if (wait > 0) Thread.sleep(wait);
                try {
                    Path f = Plugins.materializedLock(text);
                    long until = at + SLOT_MILLIS / 2;
                    do {
                        String wrong = misread(f, text);
                        if (wrong != null) {
                            faults++;
                            if (first == null) first = "slot " + slot + ": " + wrong;
                        }
                    } while (System.currentTimeMillis() < until);
                } catch (Exception | Error e) {
                    faults++;
                    if (first == null) first = "slot " + slot + ": " + e;
                }
            }
            System.out.println("faults=" + faults + (first == null ? "" : " first: " + first));
            System.exit(0);
        }
    }

    private void assertNoStagingLeft() throws Exception {
        try (Stream<Path> files = Files.walk(tmp.resolve("jkhome"))) {
            assertThat(files.filter(Files::isRegularFile)
                            .map(p -> p.getFileName().toString())
                            .filter(n -> !n.equals("jk-lock.toml")))
                    .isEmpty();
        }
    }
}
