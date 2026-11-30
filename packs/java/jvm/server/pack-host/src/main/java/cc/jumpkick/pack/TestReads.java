// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.orchestrator.DiscoveryRules;
import cc.jumpkick.test.EnvProbeJar;
import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteReads;
import cc.jumpkick.testrunner.env.EnvLookups;
import cc.jumpkick.util.TestHomes;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.Semaphore;
import org.jspecify.annotations.Nullable;

/**
 * One test run's recording of what its suite reads, the worker's half of {@link TestInputs}: the
 * flags the test JVM starts with (jk's JFR recording of files, programs and sockets, {@link
 * SuiteReads}, and jk's environment probe, {@code EnvProbe}), and after the run what it was found
 * to read, kept where jk's engine keeps it ({@link SuiteReads#save}) for the next plan to key.
 */
final class TestReads {

    /**
     * The suites' recordings read at once in this driver: each read peaks at {@link
     * SuiteReads#READ_PEAK_BYTES}, and a driver runs many suites at once in a heap sized for its
     * slots, so the reads take turns in what the heap holds beside its 64 MiB of everything else.
     */
    static final Semaphore READS =
            new Semaphore(readPermits(Runtime.getRuntime().maxMemory()));

    static int readPermits(long maxHeap) {
        return (int) Math.max(1, Math.min(8, (maxHeap - (64L << 20)) / SuiteReads.READ_PEAK_BYTES));
    }

    private final Path jfrDir;
    private final Path envDir;
    private final List<String> flags;
    private final @Nullable String probeMissing;
    private final long startedMillis;

    private TestReads(Path jfrDir, Path envDir, List<String> flags, @Nullable String probeMissing) {
        this.jfrDir = jfrDir;
        this.envDir = envDir;
        this.flags = flags;
        this.probeMissing = probeMissing;
        this.startedMillis = Clock.SYSTEM.millis();
    }

    /**
     * Keeps the recording's start-up note ("Started recording 1 ... Use jcmd ... JFR.dump") off the
     * test JVM's stdout, which is the suite's output: JFR logs it at info on jfr+startup unless that
     * tag set is configured, and only a level above warning silences it. Its errors still print.
     */
    static final String QUIET_RECORDING = "-Xlog:jfr+startup=error";

    /** Ready a recording under {@code dir} for a suite of {@code testClasses} run by {@code runnerJar}. */
    static TestReads start(Path dir, Path runnerJar, Path testClasses) throws IOException {
        Path jfr = dir.resolve("jfr");
        Path env = dir.resolve("env");
        List<String> flags = new ArrayList<>();
        flags.add(SuiteReads.prepare(jfr));
        flags.add(QUIET_RECORDING);
        String missing = null;
        // The probe sits on the boot class path; a suite that defines its package (the test
        // runner's own) runs without it, as under jk's engine.
        if (Files.isDirectory(testClasses.resolve("cc/jumpkick/testrunner/env"))) {
            missing = "the suite defines the environment probe's own classes";
        } else {
            try {
                Files.createDirectories(env);
                flags.add(EnvProbeJar.flag(runnerJar, CacheTree.ENV_READS.under(JkDirs.cache()), env));
            } catch (IOException | RuntimeException e) {
                missing = "the environment probe could not be cut: " + e.getMessage();
            }
        }
        return new TestReads(jfr, env, List.copyOf(flags), missing);
    }

    /** The flags every test JVM of the run starts with. */
    List<String> flags() {
        return flags;
    }

    /**
     * After the run: what the suite read outside {@code keyed} (its classpath, JDK and this member's
     * outputs, every test sandbox), saved for the module at {@code readsFile} (paths spelled
     * against {@code readsWorkspace}, both as the planner named them); returns why the run's result may not be
     * stored, or null when its key ({@code planned}, the names {@link TestInputs#describe} gave at
     * plan time) held everything it read. Variables jk fixes ({@code fixed}) are no reads of the
     * caller's.
     */
    @Nullable
    String settle(
            Path moduleDir,
            Path workspace,
            Path readsFile,
            Path readsWorkspace,
            Collection<Path> keyed,
            Set<String> fixed,
            String planned,
            boolean networkAllowed) {
        List<Path> roots = new ArrayList<>(keyed);
        roots.add(TestHomes.root());
        roots.add(jfrDir.getParent());
        SuiteReads.Observed seen;
        READS.acquireUninterruptibly();
        try {
            seen = SuiteReads.collect(jfrDir, moduleDir, workspace, DiscoveryRules.candidates(roots));
        } finally {
            READS.release();
        }
        SuiteReads.Discovered before = SuiteReads.load(readsFile, readsWorkspace);
        if (!seen.complete()) {
            return "the suite's recording could not be read (" + seen.unread() + ")";
        }
        Set<Path> read = DiscoveryRules.undeclared(seen.files(), roots, workspace, startedMillis);
        // jk's own state (engine endpoints, pids) moves with every engine and is never keyed.
        read.removeAll(DiscoveryRules.under(read, JkDirs.state()));
        Set<String> started = DiscoveryRules.undeclaredCommands(seen.commands(), roots, workspace, startedMillis);
        Set<String> hosts = networkAllowed ? Set.of() : seen.hosts();
        SuiteEnvReads.Record env = probeMissing == null ? envReads(envDir, fixed) : SuiteEnvReads.Record.NONE;
        if (!started.isEmpty()) env = env.with(new SuiteEnvReads.Record(Set.of(), false, true));
        // This run read all the suite reads now: what it no longer reads drops out of the files.
        // What it read of the environment only grows (another shell reads other names).
        SuiteReads.Discovered after = SuiteReads.Discovered.NONE.with(
                read, started, hosts, before.env().with(env));
        if (!after.equals(before)) SuiteReads.save(readsFile, readsWorkspace, after);
        if (probeMissing != null) return probeMissing;
        if (!TestInputs.describe(before).equals(planned)) {
            return "what the suite reads was recorded again after this run was planned";
        }
        SuiteReads.Discovered covered = before.with(read, started, hosts, env);
        String why = TestInputs.uncacheable(covered, networkAllowed);
        if (why != null) return why;
        if (covered.env().listed() && !before.env().listed()) {
            return "the tests listed the environment's names, which their key did not hold yet; the next run keys them";
        }
        if (!covered.equals(before)) {
            int more = covered.files().size()
                    - before.files().size()
                    + covered.env().names().size()
                    - before.env().names().size();
            return "the tests read " + more + " input(s) their key did not hold yet; the next run keys them";
        }
        return null;
    }

    /**
     * The caller's variables the probe saw read, one {@code <pid>.lookups} file per JVM (lines of
     * test class, calling class, name, set or unset): every name but those jk fixes, the names that
     * move between terminals and jk's withheld ones; a read of the whole map lists the names.
     */
    static SuiteEnvReads.Record envReads(Path dir, Set<String> fixed) {
        Set<String> names = new TreeSet<>();
        boolean listed = false;
        List<Path> files = new ArrayList<>();
        try {
            PathUtil.forEachChild(dir, (f, attrs) -> {
                if (f.getFileName().toString().endsWith(".lookups")) files.add(f);
                return true;
            });
            for (Path f : files) {
                for (String line : Files.readAllLines(f, StandardCharsets.UTF_8)) {
                    String[] cols = line.split("\t", -1);
                    if (cols.length < 4) continue;
                    String name = cols[2];
                    if (name.equals(EnvLookups.WHOLE_MAP)) {
                        listed = true;
                    } else if (!fixed.contains(name)
                            && !SuiteEnvReads.volatileName(name)
                            && !BuildEnv.withheld(name)
                            && !name.equals("JAVA_HOME")) {
                        names.add(name);
                    }
                }
            }
        } catch (IOException none) {
            // no JVM wrote one: nothing was looked up
        }
        return new SuiteEnvReads.Record(names, listed, false);
    }
}
