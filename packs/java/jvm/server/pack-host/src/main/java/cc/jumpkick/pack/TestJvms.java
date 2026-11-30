// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.engine.plugin.HeapFlags;
import cc.jumpkick.engine.plugin.HeapLadder;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.test.TestWorkers;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * How many test JVMs one suite runs in, how large each is, and what the test action declares to
 * jkd for them, as jk's launcher decides it: a suite is split by top-level class over {@code jvms}
 * JVMs that pull the next class from one queue ({@code TestRunner --pull}); their number follows
 * the suite's recorded class walls ({@link TestWorkers#autoCount}); each JVM is leased its heap
 * plus jk's overhead ({@code WorkerLeases}: the larger of 160 MiB and an eighth of the heap).
 * Nothing is reused across suites: a suite's JVMs are its own, as under jk's engine. The {@code
 * junit} worker that drives them is warm and drives many suites at once, one thread each; the
 * test action declares its JVMs as the processes it starts ({@code cost.childBytes}), which jkd
 * leases for that execution apart from the driver.
 */
final class TestJvms {

    /** The heap of a test JVM whose suite sets none: what the pack has given every suite so far. */
    static final long DEFAULT_HEAP = 384L << 20;

    /** What the driving {@code junit} worker holds for its first suite (heap, metaspace, the JFR read). */
    static final long WORKER_BYTES = 192L << 20;

    /**
     * What each further suite driven at once adds to the driver: a thread, its output pumps, the
     * report it writes. The JFR reads, the large part, are bounded on their own ({@link
     * TestReads#READS}).
     */
    static final long WORKER_SLOT_BYTES = 8L << 20;

    /** The share of the driver's memory its heap may grow to. */
    static final int WORKER_HEAP_PERCENT = 60;

    /**
     * A suite whose recorded walls add up to less than this runs in one JVM: a second JVM's start
     * and memory cost more than it saves.
     */
    static final long SPLIT_FROM_MS = 30_000;

    /** With no recorded walls, one JVM per this many test classes (by their sources), at least one. */
    static final int COLD_CLASSES_PER_JVM = 40;

    /**
     * With no recorded walls, at most this many JVMs: jk's launcher's cold split ({@code
     * TestWorkers.uncapped}, two until a run has recorded walls). Each JVM holds the suite's whole
     * heap; a cold suite that set a large one (commons-lang's {@code -Xmx1G}) forked six beside the
     * driver and peaked 1 GiB over the Java-only jk's two, at the same wall: its slowest class
     * bounds it. Once walls are recorded, the split follows them.
     */
    static final int COLD_MAX_JVMS = 2;

    /**
     * The run slots one test JVM takes. A test JVM keeps more than its test thread busy (JIT, GC,
     * the pool a suite of engines starts), and on a host shared with other work the memory a
     * dozen of them hold at once is plenty: with one slot each, jk's tree ran 33 test JVMs and 21
     * drivers at once and peaked at 10.4 GiB, for a wall the engine's own suite sets anyway.
     */
    static final int SLOTS_PER_JVM = 2;

    /**
     * The test JVMs of one suite: how many, the heap of each ({@code -1} when the suite sets its
     * own), and what they hold together (the execution's {@code cost.childBytes}).
     */
    record Plan(int jvms, long heapBytes, long childBytes) {
        /** The run slots the suite's action takes. */
        int slots() {
            return jvms * SLOTS_PER_JVM;
        }
    }

    private TestJvms() {}

    /**
     * The JVMs of a suite whose JVM arguments are {@code jvmArgs}, with {@code walls} its classes'
     * last walls and {@code sourceClasses} its test sources counted, on a machine of {@code cores}.
     */
    static Plan plan(List<String> jvmArgs, Map<String, Long> walls, int sourceClasses, int cores) {
        return planSplit(jvmArgs, walls.isEmpty() ? 0 : splitOf(walls, cores), sourceClasses, cores);
    }

    /**
     * {@link #plan} from a split recorded as a count ({@link #splitFile}; 0 when none was), so a
     * plan reads one number that moves only when the split does, not walls that move every run.
     */
    static Plan planSplit(List<String> jvmArgs, int split, int sourceClasses, int cores) {
        long own = HeapFlags.parseXmx(jvmArgs);
        long heap = own > 0 ? own : DEFAULT_HEAP;
        int share = Math.max(1, cores / 4);
        int jvms = split > 0
                ? split
                : Math.max(1, Math.min(Math.min(share, COLD_MAX_JVMS), sourceClasses / COLD_CLASSES_PER_JVM));
        jvms = Math.max(1, jvms);
        long perJvm = perJvm(heap);
        return new Plan(jvms, own > 0 ? -1 : heap, jvms * perJvm);
    }

    /**
     * {@code p} for a suite that runs a fresh JVM per class ({@code [test] classes-per-jvm}): such
     * JVMs are short and hold only the suite's heap, and the run is their starts end to end, so as
     * many run at once as half the cores (never more than the {@code classes}), however few the
     * plain split would fork.
     */
    static Plan perClass(Plan p, List<String> jvmArgs, int classes, int cores) {
        long own = HeapFlags.parseXmx(jvmArgs);
        long heap = own > 0 ? own : DEFAULT_HEAP;
        int jvms = Math.max(p.jvms(), Math.min(Math.max(1, cores / 2), Math.max(1, classes)));
        return new Plan(jvms, p.heapBytes(), jvms * perJvm(heap));
    }

    /** The JVMs a suite whose classes last took {@code walls} splits over, on a machine of {@code cores}. */
    static int splitOf(Map<String, Long> walls, int cores) {
        int share = Math.max(1, cores / 4);
        long total = 0;
        for (long w : walls.values()) total += Math.max(0, w);
        return Math.max(1, total < SPLIT_FROM_MS ? 1 : TestWorkers.autoCount(share, walls, null, 0));
    }

    /**
     * The split to record after a run over {@code ran} JVMs that took {@code elapsedMs} and measured
     * {@code walls}: {@link #splitOf} the walls, but no more than {@code ran} when the run took no
     * longer than its slowest class and a quarter: it was bound by that class, and another JVM
     * would not have finished it sooner. Class walls can add up to more than the JVMs' time (on
     * commons-lang 209 s of walls ran in 2 JVMs within 90 s), so their sum alone would fork a third
     * JVM of a 1 GiB heap for nothing.
     */
    static int splitAfter(Map<String, Long> walls, int cores, int ran, long elapsedMs) {
        int split = splitOf(walls, cores);
        long slowest = 0;
        for (long w : walls.values()) slowest = Math.max(slowest, w);
        if (ran >= 1 && slowest > 0 && elapsedMs > 0 && elapsedMs <= slowest + slowest / 4) return Math.min(split, ran);
        return split;
    }

    /** Where a suite's split is kept as a count, beside its walls: what a plan reads of them. */
    static Path splitFile(Path readsFile) {
        return readsFile.resolveSibling(readsFile.getFileName() + ".split");
    }

    /** The split recorded at {@code file}; 0 when none is. */
    static int readSplit(Path file) {
        try {
            return Math.max(
                    0,
                    Integer.parseInt(
                            Files.readString(file, StandardCharsets.UTF_8).strip()));
        } catch (IOException | NumberFormatException none) {
            return 0;
        }
    }

    /** Record {@code jvms} at {@code file}, leaving the file untouched when it already says so. */
    static void writeSplit(Path file, int jvms) throws IOException {
        Files.createDirectories(file.getParent());
        AtomicWrites.replaceIfChanged(file, (jvms + "\n").getBytes(StandardCharsets.UTF_8));
    }

    /** Where a suite's class walls are kept: beside the record of what it read ({@code readsFile}). */
    static Path wallsFile(Path readsFile) {
        return readsFile.resolveSibling(readsFile.getFileName() + ".class-walls");
    }

    /**
     * The heap {@code jvms} test JVMs planned at {@code planned} start at when jkd leased {@code
     * granted} for them: the highest rung of the heap ladder (doublings of the planned heap, at most
     * {@link HeapLadder#MAX_RETRIES}, never past {@code ceiling} when it is known) that {@code
     * granted} pays for; 0 when that is the planned heap.
     */
    static long startHeap(long planned, int jvms, long granted, long ceiling) {
        long heap = planned;
        for (int i = 0; i < HeapLadder.MAX_RETRIES; i++) {
            long next = heap * 2;
            if (Math.max(1, jvms) * perJvm(next) > granted || (ceiling > 0 && next > ceiling)) break;
            heap = next;
        }
        return heap > planned ? heap : 0;
    }

    /** What one test JVM of {@code heap} is leased: the heap and jk's overhead beside it. */
    static long perJvm(long heap) {
        return heap + Math.max(160L << 20, heap / 8);
    }

    /** The class walls last recorded at {@code file}: class name to milliseconds; empty when none. */
    static Map<String, Long> readWalls(Path file) {
        Map<String, Long> out = new LinkedHashMap<>();
        try {
            for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                int tab = line.indexOf('\t');
                if (tab <= 0) continue;
                try {
                    out.put(line.substring(tab + 1), Long.parseLong(line.substring(0, tab)));
                } catch (NumberFormatException skip) {
                    // a torn line: the next run writes it again
                }
            }
        } catch (IOException none) {
            // never recorded
        }
        return out;
    }

    /** Record {@code walls} at {@code file}, slowest first. */
    static void writeWalls(Path file, Map<String, Long> walls) throws IOException {
        List<Map.Entry<String, Long>> rows = new ArrayList<>(walls.entrySet());
        rows.sort(Map.Entry.<String, Long>comparingByValue(Comparator.reverseOrder())
                .thenComparing(Map.Entry.comparingByKey()));
        StringBuilder sb = new StringBuilder();
        for (Map.Entry<String, Long> e : rows)
            sb.append(e.getValue()).append('\t').append(e.getKey()).append('\n');
        Files.createDirectories(file.getParent());
        AtomicWrites.replaceIfChanged(file, sb.toString().getBytes(StandardCharsets.UTF_8));
    }

    /**
     * The order a split suite's classes are handed out in: the slowest recorded first, so the long
     * ones do not start last; classes with no record after them, in discovery order.
     */
    static List<String> order(List<String> discovered, Map<String, Long> walls) {
        List<String> known = new ArrayList<>();
        List<String> unknown = new ArrayList<>();
        for (String c : discovered) (walls.containsKey(c) ? known : unknown).add(c);
        known.sort(Comparator.comparingLong((String c) -> walls.get(c)).reversed());
        known.addAll(unknown);
        return known;
    }
}
