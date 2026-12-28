// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.orchestrator.DiscoveryRules;
import cc.jumpkick.test.EnvProbeJar;
import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteReads;
import cc.jumpkick.testrunner.env.EnvLookups;
import cc.jumpkick.testrunner.env.SocketPeers;
import cc.jumpkick.util.TestHomes;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.Semaphore;
import org.jspecify.annotations.Nullable;

/**
 * One test run's recording of what its suite reads, the worker's half of {@link TestInputs}: the
 * flags the test JVM starts with (jk's JFR recording of files, programs and sockets, {@link
 * SuiteReads}, and jk's probe of the environment, and of the sockets where JFR cannot be asked,
 * {@code EnvProbe}), and after the run what it was found
 * to read: reported to jkd, which keys the result over it, and kept where jk's engine keeps it
 * ({@link SuiteReads#save}) for the next plan to tell whether the suite is cached at all.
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

    /**
     * Ready a recording under {@code dir} for a suite of {@code testClasses} run by {@code runnerJar}
     * on a JDK of release {@code feature}.
     */
    static TestReads start(Path dir, Path runnerJar, Path testClasses, int feature) throws IOException {
        Path jfr = dir.resolve("jfr");
        Path env = dir.resolve("env");
        List<String> flags = new ArrayList<>();
        flags.add(SuiteReads.prepare(jfr, feature));
        flags.add(QUIET_RECORDING);
        String missing = null;
        // The probe sits on the boot class path; a suite that defines its package (the test
        // runner's own) runs without it, as under jk's engine.
        if (Files.isDirectory(testClasses.resolve("cc/jumpkick/testrunner/env"))) {
            missing = "the suite defines the environment probe's own classes";
        } else {
            try {
                Files.createDirectories(env);
                flags.add(EnvProbeJar.flag(
                        runnerJar,
                        CacheTree.ENV_READS.under(JkDirs.cache()),
                        env,
                        !DiscoveryRules.socketEvents(feature)));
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
     * against {@code readsWorkspace}, both as the planner named them), and reported to jkd on
     * {@code x} ({@link #reported}): jkd stores the result under the key those reads give, so it
     * replays from this run on. Returns why the run's result may not be stored at all (the probe or
     * the recording missing, a program started, another host reached), or null. Variables jk fixes
     * ({@code fixed}) are no reads of the caller's; {@code spec} is the action's. A file under the
     * member's build output ({@code outputs}) that a test read is keyed by content as any read is,
     * unless the run wrote it after reading it: what it read there was the last run's, so the run
     * says so and is not stored.
     */
    @Nullable
    String settle(
            Path moduleDir,
            Path workspace,
            Path readsFile,
            Path readsWorkspace,
            Path outputs,
            Collection<Path> keyed,
            Set<String> fixed,
            Map<String, Object> spec,
            PackWorkerMain.Exec x) {
        boolean networkAllowed = J.bool(spec, "networkAllowed");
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
        String rewritten = readThenWritten(read, seen.written(), outputs);
        Set<String> started = DiscoveryRules.undeclaredCommands(seen.commands(), roots, workspace, startedMillis);
        Set<String> hosts = new TreeSet<>();
        if (!networkAllowed) {
            hosts.addAll(seen.hosts());
            hosts.addAll(peers(envDir));
        }
        SuiteEnvReads.Record env = probeMissing == null ? envReads(envDir, fixed) : SuiteEnvReads.Record.NONE;
        if (!started.isEmpty()) env = env.with(new SuiteEnvReads.Record(Set.of(), false, true));
        // This run read all the suite reads now: what it no longer reads drops out of the files.
        // What it read of the environment only grows (another shell reads other names).
        SuiteReads.Discovered after = SuiteReads.Discovered.NONE.with(
                read, started, hosts, before.env().with(env));
        if (!after.equals(before)) SuiteReads.save(readsFile, readsWorkspace, after);
        TestInputs.saveReach(readsFile, readsWorkspace, after);
        if (probeMissing != null) return probeMissing;
        if (rewritten != null) return rewritten;
        String why = TestInputs.uncacheable(SuiteReads.Discovered.NONE.with(read, started, hosts, env), networkAllowed);
        if (why != null) return why;
        // A program a test started is keyed by its file, found as the launch found it; the whole
        // environment it saw, by every name and each one's value.
        Map<String, String> caller = x.jobEnv();
        TestPrograms.Resolved programs = TestPrograms.resolve(started, programSearchPath(spec, caller));
        if (programs.unknowable() != null) return programs.unknowable();
        List<String> whole = null;
        if (after.env().whole()) {
            if (caller == null)
                return "its tests start a program, which sees the whole environment, and no caller's environment"
                        + " came with the run to key it on";
            whole = TestInputs.wholeNames(caller.keySet(), CaseRun.policy(J.map(spec, "envPolicy")), fixed);
        }
        x.reads = reported(after.env(), read, workspace, spec, programs.files(), whole);
        return null;
    }

    /**
     * Why a run is not kept when it read a file under the member's build output ({@code outputs})
     * and then wrote it (a report a test appends to, a state file it updates), or null: the next
     * run would read what this one wrote, so no content of it keys the result.
     */
    static @Nullable String readThenWritten(Set<Path> read, Map<Path, Long> written, Path outputs) {
        Path out = outputs.toAbsolutePath().normalize();
        for (Path f : new TreeSet<>(read)) {
            Path abs = f.toAbsolutePath().normalize();
            if (abs.startsWith(out) && written.containsKey(abs)) {
                return "a test read " + abs + " and then wrote it";
            }
        }
        return null;
    }

    /** The {@code PATH} a test JVM had: the one jk fixed for it, else the caller's; null with neither. */
    static @Nullable String programSearchPath(Map<String, Object> spec, @Nullable Map<String, String> caller) {
        Object fixed = J.map(spec, "env").get("PATH");
        if (fixed != null) return String.valueOf(fixed);
        return caller == null ? null : caller.get("PATH");
    }

    /**
     * What a run read beyond its planned key, as jkd's {@code ExecuteResult.reads}: the caller's
     * variables it looked up that the module's {@code [env]} policy lets its JVMs see and the key
     * does not already hold ({@code callerEnv}), the files it read with the listing of each
     * directory they sit in where the workspace keys one ({@link SuiteReads#keysListing}, a module
     * directory's listing without its build output), and the environment's names when it listed
     * them ({@link TestInputs#ENV_NAMES}). For a suite that started a program ({@code whole}, null
     * when none did): each of those names ({@link TestInputs#wholeNames}) by value, and the names
     * themselves ({@link TestInputs#ENV_ALL_NAMES}); {@code programs} are the files that identify
     * the programs ({@link TestPrograms}), keyed by content. Null when it read none of these.
     */
    static @Nullable Map<String, Object> reported(
            SuiteEnvReads.Record env,
            Set<Path> files,
            Path workspace,
            Map<String, Object> spec,
            List<Path> programs,
            @Nullable List<String> whole) {
        SuiteEnvReads.Policy policy = CaseRun.policy(J.map(spec, "envPolicy"));
        Set<String> keyedAlready = new TreeSet<>(J.strs(spec, "callerEnv"));
        List<Object> names = new ArrayList<>();
        for (String n : new TreeSet<>(env.names())) {
            if (keyedAlready.contains(n)) continue;
            if (policy.strict() ? policy.held(n) : policy.visible(n) || policy.held(n)) names.add(n);
        }
        List<Object> paths = new ArrayList<>();
        Set<Path> dirs = new TreeSet<>();
        Path root = workspace.toAbsolutePath().normalize();
        Map<Path, Boolean> outputs = new HashMap<>();
        for (Path f : new TreeSet<>(files)) {
            Path abs = f.toAbsolutePath().normalize();
            paths.add(abs.toString());
            Path parent = abs.getParent();
            if (parent != null && SuiteReads.keysListing(parent, root, outputs)) dirs.add(parent);
        }
        List<Object> listings = new ArrayList<>();
        for (Path d : dirs) {
            boolean module = Files.isRegularFile(ManifestPaths.manifestIn(d));
            listings.add(J.obj("path", d.toString(), "except", module ? J.list(BuildLayout.TARGET) : null));
        }
        for (Path p : programs) {
            String abs = p.toAbsolutePath().normalize().toString();
            if (!paths.contains(abs)) paths.add(abs);
        }
        List<Object> material = new ArrayList<>();
        if (env.listed()) material.add(TestInputs.ENV_NAMES);
        if (whole != null) {
            material.add(TestInputs.ENV_ALL_NAMES);
            for (String n : whole) {
                if (!keyedAlready.contains(n) && !names.contains(n)) names.add(n);
            }
        }
        if (names.isEmpty() && paths.isEmpty() && listings.isEmpty() && material.isEmpty()) return null;
        return J.obj("env", names, "files", paths, "dirs", listings, "material", material);
    }

    /**
     * The hosts past this one the probe saw connections to or from, one {@code <pid>.peers} file per
     * JVM of a JDK whose recordings cannot say ({@link DiscoveryRules#socketEvents}); an unknown host
     * for a JVM whose sockets the probe could not watch, or a file that cannot be read.
     */
    static Set<String> peers(Path dir) {
        DiscoveryRules.Recording seen = new DiscoveryRules.Recording(dir, dir, f -> false);
        Set<String> unknown = new TreeSet<>();
        try {
            for (Path f : written(dir, ".peers")) {
                for (String line : Files.readAllLines(f, StandardCharsets.UTF_8)) {
                    int tab = line.indexOf('\t');
                    if (tab < 0) unknown.add(line);
                    else seen.peer(line.substring(0, tab), line.substring(tab + 1));
                }
            }
        } catch (IOException unread) {
            unknown.add(SocketPeers.UNWATCHED);
        }
        unknown.addAll(seen.hosts());
        return unknown;
    }

    /** The files the probe wrote into {@code dir} under {@code suffix}, one per JVM; none before a JVM wrote any. */
    private static List<Path> written(Path dir, String suffix) throws IOException {
        List<Path> files = new ArrayList<>();
        if (!Files.isDirectory(dir)) return files;
        PathUtil.forEachChild(dir, (f, attrs) -> {
            if (f.getFileName().toString().endsWith(suffix)) files.add(f);
            return true;
        });
        return files;
    }

    /**
     * The caller's variables the probe saw read, one {@code <pid>.lookups} file per JVM (lines of
     * test class, calling class, name, set or unset): every name but those jk fixes, the names that
     * move between terminals and jk's withheld ones; a read of the whole map lists the names.
     */
    static SuiteEnvReads.Record envReads(Path dir, Set<String> fixed) {
        Set<String> names = new TreeSet<>();
        boolean listed = false;
        try {
            for (Path f : written(dir, ".lookups")) {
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
