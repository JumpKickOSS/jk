// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.engine.plugin.HeapFlags;
import cc.jumpkick.engine.plugin.HeapLadder;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.test.TestWorkers;
import cc.jumpkick.util.KeychainSandbox;
import com.sun.management.OperatingSystemMXBean;
import java.io.IOException;
import java.lang.management.ManagementFactory;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Consumer;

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

    /**
     * The most a first heap asks for, however large the budget: jk's engine's ({@code
     * LearnedHeaps.FIRST_CAP_BYTES}).
     */
    static final long FIRST_CAP = 2L << 30;

    /** The least heap the pack plans a test JVM: jk's engine's ({@code LearnedHeaps.FLOOR_BYTES}). */
    static final long HEAP_FLOOR = 256L << 20;

    /** Planned heaps are whole multiples of this ({@code LearnedHeaps.STEP_BYTES}). */
    static final long HEAP_STEP = 64L << 20;

    /**
     * The initial heap of a test JVM whose heap the pack plans, as jk's engine starts one ({@code
     * HeapPlan.XMS_FLOOR}): it grows toward its {@code -Xmx} only as the suite needs, so a generous
     * ceiling costs nothing resident.
     */
    static final long INITIAL_HEAP = 64L << 20;

    /**
     * What one test JVM is expected to hold before any run of its suite was measured: what jkd sets
     * aside for it ({@code cost.childReserveBytes}), apart from its ceiling; jk's engine's prior for
     * a JVM it had not seen ({@code LearnedHeaps.PRIOR_BYTES}). Once a run's peak is remembered,
     * jkd reserves that instead, and it charges what is resident when that is more.
     */
    static final long EXPECTED_PER_JVM = 512L << 20;

    /**
     * The heap a collector that reads it tries to stay under while it can ({@code
     * -XX:SoftMaxHeapSize}), as jk's engine started a test JVM: {@code -Xms64m -Xmx2048m
     * -XX:SoftMaxHeapSize=512m} on this project's 30 GiB box.
     */
    static final long SOFT_HEAP = 512L << 20;

    /**
     * The flags of a test JVM whose heap the pack planned at {@code heap}. Every JDK a test JVM runs
     * on takes them: the tests' JDK is never below the runner's ({@link TestJdk#RUNNER_FLOOR}, 17),
     * and {@code -XX:SoftMaxHeapSize} needs 13.
     */
    static List<String> heapFlags(long heap) {
        return List.of(
                "-Xms" + (Math.min(heap, INITIAL_HEAP) >> 20) + "m",
                "-Xmx" + (heap >> 20) + "m",
                "-XX:SoftMaxHeapSize=" + (Math.min(heap, SOFT_HEAP) >> 20) + "m");
    }

    /**
     * How a test JVM's collector sizes its heap, under whatever ceiling it has: grow only when
     * collecting takes more than a fifth of the time ({@code GCTimeRatio=4}, where G1's own 12
     * grows at a thirteenth), and give back what a collection leaves over 30 % free (G1 keeps up to
     * 70 %). A suite that allocates a gigabyte in one test no longer keeps it committed to its end:
     * measured on commons-collections and jackson-core, two runs each on the quiet box, their peaks
     * 1.8–2.1 GiB to 1.5 GiB and 2.1 GiB to 1.6 GiB at the same walls (e2e/BENCH.md, "Branch
     * testmem"). Only where the pack plans the heap: a suite that sets its own {@code -Xmx} runs
     * as its build runs it (guava-testlib's JVM, at its own 1.5 GiB, took 503 s of CPU against 367
     * with these flags, at the same 1.8 GiB peak: one run each on a loaded machine). Left out when the suite sets either free ratio itself (a
     * minimum above our maximum would stop the JVM); a suite's own {@code GCTimeRatio} comes later
     * and wins.
     */
    static List<String> footprintFlags(List<String> jvmArgs) {
        for (String a : jvmArgs) {
            if (a.startsWith("-XX:MinHeapFreeRatio") || a.startsWith("-XX:MaxHeapFreeRatio"))
                return List.of("-XX:GCTimeRatio=4");
        }
        return FOOTPRINT;
    }

    private static final List<String> FOOTPRINT =
            List.of("-XX:GCTimeRatio=4", "-XX:MinHeapFreeRatio=10", "-XX:MaxHeapFreeRatio=30");

    /** The memory budget jkd told the host ({@code pack/describe}); 0 until it did. */
    private static final AtomicLong BUDGET = new AtomicLong();

    /** Record the memory budget jkd leases from ({@code pack/describe}'s {@code memoryBudgetBytes}). */
    static void budget(long bytes) {
        BUDGET.set(Math.max(0, bytes));
    }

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
     * and memory cost more than it saves. Above it the split is jk's launcher's ({@code
     * TestWorkers.autoCount}: the walls over the slowest, which had no such floor): commons-text's
     * 20 s of walls, its slowest 5–10 s, ran in one JVM for 23 s at 30 s here, where jk's launcher
     * ran it in 9–15 s.
     */
    static final long SPLIT_FROM_MS = 5_000;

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
     * own), the most they hold together (the execution's {@code cost.childBytes}, their ceiling)
     * and what they are expected to hold before a run was measured ({@code
     * cost.childReserveBytes}).
     */
    record Plan(int jvms, long heapBytes, long childBytes, long reserveBytes) {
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
        return planSplit(jvmArgs, walls.isEmpty() ? 0 : splitOf(walls, cores), sourceClasses, cores, 1, firstHeap());
    }

    /**
     * The test JVMs one suite may take of a plan that runs the tests of {@code width} members on a
     * machine of {@code cores}: jk's launcher's share ({@code TestWorkers.autoShare}: the cores over
     * the modules running at once, so one module alone splits as wide as the machine and a wide
     * build lands near a JVM per module), never below a quarter of the cores. With only the
     * quarter, a 7-core machine ran every suite in one JVM: commons-text's 99 classes took 19.1 s
     * where jk's launcher's two took 14.0 s.
     */
    static int share(int cores, int width) {
        return Math.max(Math.max(1, cores / 4), Math.max(1, cores) / Math.max(1, width));
    }

    /**
     * The heap of a test JVM whose suite sets none, on this host: {@link #firstHeap(long, long)} of
     * the budget jkd told the host (else this host's RAM less jkd's reserve) and its RAM.
     */
    static long firstHeap() {
        long ram = ramBytes();
        long budget = BUDGET.get();
        if (budget <= 0 && ram > 0) budget = ram - Math.max(2L << 30, ram / 10);
        return firstHeap(budget, ram);
    }

    /**
     * The heap of a test JVM whose suite sets none, as jk's engine sizes a test JVM it has not seen
     * ({@code LearnedHeaps.firstHeap}, under its {@code testCeiling}): a quarter of {@code budget},
     * at most {@link #FIRST_CAP}, a whole multiple of {@link #HEAP_STEP}, at least {@link
     * #HEAP_FLOOR}, and no more than a quarter of the host's {@code ram} (the most a test JVM climbs
     * to). A heap is a ceiling, not what the JVM holds: it starts at {@link #INITIAL_HEAP} and
     * grows as the suite needs, so a suite that fits in less holds less, and one that needs a
     * gigabyte runs once instead of climbing the ladder from a few hundred megabytes. Unknown
     * figures ({@code 0}) leave {@link #FIRST_CAP}.
     */
    static long firstHeap(long budget, long ram) {
        long heap = budget > 0 ? Math.min(budget / 4, FIRST_CAP) : FIRST_CAP;
        if (ram > 0) heap = Math.min(heap, ram / 4);
        heap = heap / HEAP_STEP * HEAP_STEP;
        return Math.max(HEAP_FLOOR, heap);
    }

    /** This host's RAM; 0 when not known. */
    static long ramBytes() {
        if (ManagementFactory.getOperatingSystemMXBean() instanceof OperatingSystemMXBean os) {
            return Math.max(0, os.getTotalMemorySize());
        }
        return 0;
    }

    /**
     * {@link #plan} from a split recorded as a count ({@link #splitFile}; 0 when none was), so a
     * plan reads one number that moves only when the split does, not walls that move every run;
     * within the {@link #share} of a plan of {@code width} suites.
     */
    static Plan planSplit(List<String> jvmArgs, int split, int sourceClasses, int cores, int width, long firstHeap) {
        long own = HeapFlags.parseXmx(jvmArgs);
        long heap = own > 0 ? own : firstHeap;
        int share = share(cores, width);
        int jvms = split > 0
                ? Math.min(split, share)
                : Math.max(1, Math.min(Math.min(share, COLD_MAX_JVMS), sourceClasses / COLD_CLASSES_PER_JVM));
        jvms = Math.max(1, jvms);
        return plan(jvms, heap, own > 0);
    }

    /** One JVM for a suite that must run in one (a plugin's test application held for its life). */
    static Plan one(List<String> jvmArgs, long firstHeap) {
        return pinned(1, jvmArgs, firstHeap);
    }

    /** {@code jvms} JVMs, whatever the walls say ({@code [test] workers}). */
    static Plan pinned(int jvms, List<String> jvmArgs, long firstHeap) {
        long own = HeapFlags.parseXmx(jvmArgs);
        return plan(Math.max(1, jvms), own > 0 ? own : firstHeap, own > 0);
    }

    /** {@code jvms} JVMs of {@code heap} each, the suite's own heap when {@code own}. */
    private static Plan plan(int jvms, long heap, boolean own) {
        long perJvm = perJvm(heap);
        return new Plan(jvms, own ? -1 : heap, jvms * perJvm, jvms * Math.min(perJvm, EXPECTED_PER_JVM));
    }

    /**
     * {@code p} for a suite that runs a fresh JVM per class ({@code [test] classes-per-jvm}): as
     * many at once as its split says ({@code p}: the count {@link #perClassWidth} recorded after its
     * last run, the cold split's two before any), never more than its {@code classes}. Not half the
     * cores, as it was: commons-io's 248 classes ran five at once on 7 cores in 173 s against three
     * in 169 s, for 1,019 MiB against 683 and 1,102 s of CPU against 801 (e2e/BENCH.md, "Branch
     * heapnotes"); twelve on a 24-core box held 2.2 GiB where Maven's one fork at a time held 0.6.
     */
    static Plan perClass(Plan p, List<String> jvmArgs, int classes, int cores, long firstHeap) {
        long own = HeapFlags.parseXmx(jvmArgs);
        long heap = own > 0 ? own : firstHeap;
        int jvms = Math.max(1, Math.min(p.jvms(), Math.max(1, classes)));
        return plan(jvms, heap, own > 0);
    }

    /**
     * What starting and ending one test JVM costs a suite that runs a fresh one per class, beside
     * the class's own wall: commons-io's 248 classes took 315 s one JVM at a time with 152 s of class
     * walls on the second quiet box.
     */
    static final long JVM_START_MS = 700;

    /**
     * The wall one more test JVM must save for each MiB it holds, in milliseconds: a fresh JVM per
     * class is worth starting beside the others only while it shortens the run by half a second
     * per MiB it holds (a JVM of the suite's 25 MiB heap, about 185 MiB resident, must save 92 s).
     */
    static final long MS_PER_MIB = 500;

    /**
     * How many fresh-JVM-per-class test JVMs ({@code [test] classes-per-jvm}) a suite whose classes
     * last took {@code walls} runs at once, each expected to hold {@code perJvmBytes}, at most {@code
     * cap} (the cores): the work in seconds (each class's wall and {@link #JVM_START_MS}) split over
     * one JVM more only while that saves {@link #MS_PER_MIB} per MiB the JVM holds, and never past
     * the point where the slowest class bounds the run. One JVM per class is memory paid by the
     * width, and wall gained only while the work is long enough to share.
     */
    static int perClassWidth(Map<String, Long> walls, int cap, long perJvmBytes) {
        if (walls.isEmpty()) return Math.min(COLD_MAX_JVMS, Math.max(1, cap));
        long work = 0;
        long slowest = 0;
        for (long w : walls.values()) {
            long life = Math.max(0, w) + JVM_START_MS;
            work += life;
            slowest = Math.max(slowest, life);
        }
        long cost = MS_PER_MIB * Math.max(1, perJvmBytes >> 20);
        int jvms = 1;
        while (jvms < Math.min(cap, walls.size())) {
            long now = Math.max(slowest, work / jvms);
            long next = Math.max(slowest, work / (jvms + 1));
            if (now - next < cost) break;
            jvms++;
        }
        return jvms;
    }

    /**
     * What one fresh-JVM-per-class test JVM is expected to hold: its heap (the suite's own) and
     * jk's overhead beside it, at most {@link #EXPECTED_PER_JVM}; {@link #HEAP_FLOOR} for a heap
     * the pack plans (a JVM that runs one class holds little of a generous ceiling).
     */
    static long perClassBytes(Map<String, Object> spec) {
        long planned = J.num(spec, "heapBytes", 0);
        if (planned > 0) return HEAP_FLOOR;
        long own = HeapFlags.parseXmx(J.strs(spec, "jvmArgs"));
        return own > 0 ? Math.min(perJvm(own), EXPECTED_PER_JVM) : EXPECTED_PER_JVM;
    }

    /**
     * The JVMs a suite whose classes last took {@code walls} splits over, on a machine of {@code
     * cores} it has to itself (a plan of several suites caps it: {@link #share}).
     */
    static int splitOf(Map<String, Long> walls, int cores) {
        int share = Math.max(1, cores);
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
    static int splitAfter(Map<String, Long> walls, int cores, int ran, long elapsedMs, Map<String, Object> spec) {
        if (CaseRun.classesPerJvm(spec) > 0) return perClassWidth(walls, Math.max(1, cores), perClassBytes(spec));
        return splitAfter(walls, cores, ran, elapsedMs);
    }

    /** {@link #splitAfter(Map, int, int, long, Map)} of a suite whose JVMs run many classes each. */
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

    /**
     * Record the split a run found ({@code jvms}) at {@code file} for the next plan, which ran over
     * {@code planned} JVMs: nothing when no split is recorded yet and the run's is the one planned,
     * so a suite whose split the cold count got right leaves its plan standing (the plan reads the
     * file: jkd's plan cache would plan again for a file that appeared with the same split in it);
     * otherwise as {@link #writeSplit}.
     */
    static void recordSplit(Path file, int jvms, int planned) throws IOException {
        if (jvms == planned && !Files.exists(file)) return;
        writeSplit(file, jvms);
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

    /**
     * How many of {@code jvms} test JVMs start at once when jkd reserved their memory for {@code
     * leased} of them ({@code ExecuteParams.scale}: the budget left them less than they were
     * expected to hold; 0 when it did not say): the run goes narrower, never below one JVM, and
     * {@code note} hears what to say when it does.
     */
    static int leased(int jvms, long leased, Consumer<String> note) {
        int n = leased > 0 ? (int) Math.max(1, Math.min(jvms, leased)) : jvms;
        if (n < jvms)
            note.accept("runs " + n + " test JVMs at once, not " + jvms + ": the memory budget leaves them less than "
                    + jvms + " are expected to hold");
        return n;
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

    /**
     * Test JVM {@code worker}'s environment in a split suite, as jk's launcher gives each pooled JVM
     * ({@code TestWorkerEnv.forWorker}): its own temp root; a state directory of its own under the
     * run's; with {@code ownHome} a jk home of its own under the run's, the git configuration and
     * keychain that live in it re-rooted there. The store, cache, JDKs and Maven repository stay shared.
     */
    static Map<String, String> workerEnv(Map<String, String> base, int worker, Path tmp, boolean ownHome) {
        Map<String, String> out = new LinkedHashMap<>(base);
        out.put("TMPDIR", tmp.toString());
        out.put("TMP", tmp.toString());
        out.put("TEMP", tmp.toString());
        String state = base.get("JK_STATE_DIR");
        if (state != null)
            out.put("JK_STATE_DIR", Path.of(state).resolve("w" + worker).toString());
        String home = base.get("JK_HOME");
        if (ownHome && home != null) {
            Path runHome = Path.of(home);
            Path workerHome = runHome.resolve("w" + worker);
            out.put("JK_HOME", workerHome.toString());
            for (String name : List.of("GIT_CONFIG_GLOBAL", KeychainSandbox.ENV)) {
                String value = base.get(name);
                if (value == null) continue;
                Path path = Path.of(value);
                if (path.startsWith(runHome))
                    out.put(name, workerHome.resolve(runHome.relativize(path)).toString());
            }
        }
        return out;
    }
}
