// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.engine.plugin.JobWorkers;
import cc.jumpkick.engine.plugin.PluginProcess;
import cc.jumpkick.engine.plugin.WorkerAotCache;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.PickedUpOptions;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.UserHome;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.TimeUnit;
import java.util.function.BooleanSupplier;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * Evaluates project build-logic {@code .groovy} scripts in a forked JVM, one per script, started from
 * a recorded startup cache when jk's own JDK can map one.
 *
 * <p>The fork runs {@link GroovyHostJar}'s runner. A script is compiled once into a jar under {@code
 * <cache>/groovy-scripts/}, keyed by its bytes and everything its classes depend on, and every later run
 * loads that jar without loading the Groovy compiler. Groovy is not linked into the engine fat jar;
 * its jars are fetched once into the product tool cache. The child process is the isolation
 * boundary: {@code System.exit} / OOM in a script cannot take the engine down. Bindings exposed to
 * scripts:
 *
 * <ul>
 *   <li>{@code projectDir}: {@link Path} project root
 *   <li>{@code outDir}: {@link Path} action-cached task output
 *   <li>{@code properties}: mutable {@link java.util.Map}{@code <String,Object>}
 *   <li>{@code ant}: {@code groovy.ant.AntBuilder} when groovy-ant + Ant resolve
 * </ul>
 *
 * <p>{@code @Grab} is available when Ivy is on the child classpath (Grape lives in groovy.jar).
 */
public final class BuildLogicGroovyHost {

    /**
     * The Groovy build-logic scripts run on: the latest 5.x. Groovy 6 moved {@code @Grab}'s Ivy engine out
     * of groovy.jar into groovy-grape-ivy, which {@link #PINNED_JARS} does not carry.
     */
    public static final String GROOVY_VER = "5.1.5";

    private static final String ANT_VER = "1.10.18";
    /** Ant's optional tasks (regexpmapper, …), which Netty's codegen.groovy still uses; the last ever released. */
    private static final String ANT_OPTIONAL_VER = "1.5.3-1";

    private static final String IVY_VER = "2.6.0";

    /** How often a run looks at its step's cancel probe while the child evaluates. */
    private static final long CANCEL_POLL_MS = 50;

    /** How long the output of a script that ended may take to end too. */
    private static final long OUTPUT_GRACE_MS = 2_000;

    private BuildLogicGroovyHost() {}

    /**
     * Run one script, returning its captured stdout/stderr. See {@link BuildLogicKtsHost#evaluate}.
     * The child, whose whole environment is {@code env}, is killed when {@code cancelled} — the owning step's probe, covering a sibling
     * step's failure as well as Ctrl-C — flips while it runs, and the run reports as cancelled with
     * the jk prefix rather than as a script failure. The pinned Groovy jars are fetched from {@code
     * repos} on first use.
     */
    public static String evaluate(
            Path script,
            Path projectDir,
            Path outDir,
            Map<String, String> env,
            BooleanSupplier cancelled,
            Supplier<RepoGroup> repos)
            throws Exception {
        return evaluate(script, projectDir, outDir, env, cancelled, ensureJars(repos));
    }

    /**
     * As above on {@code jars}, the {@link #PINNED_JARS} as a caller fetched and verified them
     * (jkd's Java pack: the build-logic action's package inputs, fetched by jkd against these
     * digests), in the pins' order.
     */
    public static String evaluate(
            Path script, Path projectDir, Path outDir, Map<String, String> env, BooleanSupplier cancelled, Path[] jars)
            throws Exception {
        if (cancelled.getAsBoolean()) throw cancelled(script);
        String classpath = childClasspath(jars);
        Path compiled = compiledJar(script);
        touch(compiled);
        String javaBin = JdkFingerprint.java(JavaHomes.runningJavaHome()).toString();
        List<String> cmd = new ArrayList<>();
        cmd.add(javaBin);
        cmd.add(HostTemp.jvmFlag());
        // Once a script's classes are cached, the fork is most of its cost: a JVM, Groovy and Ant
        // loading. A startup cache maps the classes it starts with.
        cmd.addAll(WorkerAotCache.flags(
                AOT_TOOL,
                JavaHomes.runningJavaHome(),
                classpath,
                List.of(),
                (aotOut, scratch) -> trainerCommand(javaBin, classpath, aotOut, scratch)));
        cmd.addAll(UserHome.flags(env));
        cmd.addAll(List.of("-cp", classpath, GroovyHostJar.HOST, "run"));
        cmd.add(script.toAbsolutePath().normalize().toString());
        cmd.add(compiled.toString());
        cmd.add(projectDir.toAbsolutePath().normalize().toString());
        cmd.add(outDir.toAbsolutePath().normalize().toString());
        ProcessBuilder pb = ChildEnv.replace(new ProcessBuilder(cmd), env);
        JavaHomes.underJdk(pb, JavaHomes.runningJavaHome());
        pb.redirectErrorStream(true);
        pb.directory(projectDir.toFile());
        Process p = JobWorkers.start(pb);
        // A script that reads System.in reads end-of-input rather than waiting on an open pipe.
        PluginProcess.closeStdin(p);
        // Drained on a thread of its own so this one can watch the cancel probe between
        // polls; a blocking read would see the cancel only once the script chose to exit.
        ByteArrayOutputStream captured = new ByteArrayOutputStream();
        Thread pump = startPump(p, captured);
        try {
            while (!p.waitFor(CANCEL_POLL_MS, TimeUnit.MILLISECONDS)) {
                if (cancelled.getAsBoolean()) throw cancelled(script);
            }
        } finally {
            // Cancelled or interrupted: the script ends with every program it started.
            if (p.isAlive()) Processes.killTree(p);
        }
        // Bounded: a program the script left running keeps the pipe open for as long as it likes.
        pump.join(OUTPUT_GRACE_MS);
        String log = captured.toString(StandardCharsets.UTF_8);
        int exit = p.exitValue();
        if (exit != 0) throw new IllegalStateException(failure(exit, log));
        return PickedUpOptions.drop(log);
    }

    private static IllegalStateException cancelled(Path script) {
        return new IllegalStateException("[java.build] logic: " + script.getFileName() + " cancelled with its build");
    }

    /**
     * Why a script that exited {@code exit} failed: what it printed, verbatim (a compiler dump's first
     * error line already names file and line), or that it printed nothing.
     */
    static String failure(int exit, String output) {
        String said = PickedUpOptions.drop(output).strip();
        return said.isEmpty() ? "groovy exited " + exit + " with no output" : said;
    }

    /** The pinned jars, then the runner compiled against them. */
    static String childClasspath(Path[] jars) throws IOException {
        List<Path> cp = new ArrayList<>(List.of(jars));
        cp.add(GroovyHostJar.ensure(jars[0]));
        return Classpaths.join(cp);
    }

    /**
     * Where {@code script}'s compiled jar lives: {@code <cache>/groovy-scripts/<key>.jar}. The key is the
     * script's bytes, the pinned jars and the runner (which carries the Groovy version and the JDK
     * release); never a path, so every checkout of the same script shares one entry.
     */
    static Path compiledJar(Path script) throws IOException {
        return CacheTree.GROOVY_SCRIPTS.under(JkDirs.cache()).resolve(scriptKey(Files.readAllBytes(script)) + ".jar");
    }

    /** The cache key of a script whose bytes are {@code bytes}. */
    static String scriptKey(byte[] bytes) throws IOException {
        StringBuilder key =
                new StringBuilder("script:").append(Hashing.sha256Hex(bytes)).append('\n');
        for (PinnedJar jar : PINNED_JARS)
            key.append("jar:").append(jar.sha256()).append('\n');
        key.append("host:").append(GroovyHostJar.hash()).append('\n');
        return Hashing.sha256Hex(key.toString().getBytes(StandardCharsets.UTF_8));
    }

    /** Stamps a cached jar as used, which is the age the cache retention reads. Never throws. */
    static void touch(Path jar) {
        try {
            if (Files.isRegularFile(jar)) Files.setLastModifiedTime(jar, FileTime.fromMillis(Clock.SYSTEM.millis()));
        } catch (IOException ignored) {
            // A missed stamp costs one recompile a month early.
        }
    }

    /** The startup cache's tool name under {@link WorkerAotCache#dir()}. */
    static final String AOT_TOOL = "build-logic-groovy";

    /**
     * What the startup cache is recorded from: never a user's script, which may write anywhere, but
     * a synthetic one through the same runner and bindings, touching what a build-logic script
     * usually does: a tree walk, text read and written, closures and strings, and Ant.
     */
    static final String TRAINING_SCRIPT = """
            def templates = projectDir.resolve('src/main/templates')
            templates.toFile().eachFileRecurse(groovy.io.FileType.FILES) { f ->
                def rel = templates.relativize(f.toPath())
                def out = outDir.resolve(rel.toString()).toFile()
                out.parentFile.mkdirs()
                out.text = f.text.replace('${project.version}', "1.${rel.nameCount}").trim()
            }
            properties.put('trained', [1, 2, 3].collect { it * 2 }.sum())
            if (binding.hasVariable('ant')) ant.mkdir(dir: outDir.resolve('ant').toString())
            println "trained ${properties.trained}"
            """;

    /** How long compiling the training script may take before the recording is abandoned. */
    private static final Duration TRAINING_COMPILE_TIMEOUT = Duration.ofSeconds(120);

    /**
     * The trainer: {@link #TRAINING_SCRIPT} through the runner, recording into {@code aotOut}. A fork
     * of its own compiles the script first, so the recording sees a cache hit, the common run, and
     * maps no compiler class.
     */
    static List<String> trainerCommand(String javaBin, String classpath, Path aotOut, Path scratch) throws IOException {
        Path project = scratch.resolve("project");
        Path templates = Files.createDirectories(project.resolve("src/main/templates/demo"));
        Files.writeString(templates.resolve("Version.java"), "class Version { String v = \"${project.version}\"; }\n");
        Path script = scratch.resolve("train.groovy");
        Files.writeString(script, TRAINING_SCRIPT, StandardCharsets.UTF_8);
        Path jar = scratch.resolve("train.jar");
        Processes.Captured compiled = Processes.capture(
                List.of(javaBin, "-cp", classpath, GroovyHostJar.HOST, "compile", script.toString(), jar.toString()),
                TRAINING_COMPILE_TIMEOUT);
        if (compiled.timedOut() || compiled.exit() != 0) {
            throw new IOException("compiling the Groovy training script failed: "
                    + PickedUpOptions.drop(compiled.output()).strip());
        }
        return List.of(
                javaBin,
                "-XX:AOTCacheOutput=" + aotOut,
                "-cp",
                classpath,
                GroovyHostJar.HOST,
                "run",
                script.toString(),
                jar.toString(),
                project.toString(),
                scratch.resolve("out").toString());
    }

    /**
     * Drain the child's merged output into {@code captured} on a thread of its own. The read
     * blocks for as long as the script is silent.
     */
    static Thread startPump(Process p, OutputStream captured) {
        return SessionContext.startPlatform("jk-groovy-pump", () -> {
            try {
                p.getInputStream().transferTo(captured);
            } catch (IOException gone) {
                // The child is gone; what it printed so far is the log.
            }
        });
    }

    /**
     * Child-side driver: bind the same variables {@code GroovyShell} used to, then evaluate the
     * user file so {@code @Grab} / imports on that file stay intact.
     */
    /** One child-classpath jar: Maven coordinate plus the sha256 jk pins for it. */
    public record PinnedJar(String group, String artifact, String version, String sha256) {
        public Coordinate coordinate() {
            return Coordinate.of(group, artifact, version);
        }

        public String fileName() {
            return artifact + "-" + version + ".jar";
        }
    }

    /**
     * The seven jars with the digests jk pins for them. They become the classpath of a JVM that
     * evaluates the user's script, so they are code: bytes that do not hash to a pin are never
     * published and never trusted. Bump a digest with its version.
     */
    public static final List<PinnedJar> PINNED_JARS = List.of(
            new PinnedJar(
                    "org.apache.groovy",
                    "groovy",
                    GROOVY_VER,
                    "cd64f34689932fc3ca4fb82e6290e31da557b0a511e468208d69657389609192"),
            new PinnedJar(
                    "org.apache.groovy",
                    "groovy-ant",
                    GROOVY_VER,
                    "d95d57bd424fca67f0132fbe8d657a47ef36c5df6becad9927b699b6944203e8"),
            new PinnedJar(
                    "org.apache.groovy",
                    "groovy-xml",
                    GROOVY_VER,
                    "050d13a5a483623e0ca44432d4aa9c3edac4f44ede5c995f3ffaac96d005114d"),
            new PinnedJar(
                    "org.apache.ivy",
                    "ivy",
                    IVY_VER,
                    "7e14fe77306a8cc71197cb3f1681e9e673ccc04254a5ede7e848e2248491ec78"),
            new PinnedJar(
                    "org.apache.ant",
                    "ant",
                    ANT_VER,
                    "a12d775f581ad87592b1b1c7ff6fa5bcf6bb784974b94c848b0695ae15765f46"),
            new PinnedJar(
                    "org.apache.ant",
                    "ant-launcher",
                    ANT_VER,
                    "b96e61ec45a9cbb2cf8d009c47ca544b451f419df105195a919205af7af47aa2"),
            new PinnedJar(
                    "ant",
                    "ant-optional",
                    ANT_OPTIONAL_VER,
                    "206b6edca13aeafe4f10995589b7cefd7aff403a24cb34cf085893e2b3e44b19"));

    /**
     * The jars last verified under each tool cache, stamped by each jar's stat. {@link #published}
     * hashes every jar (groovy alone is ~8 MB), so a jar whose stat is unchanged is not hashed again;
     * one that is gone or rewritten (a wiped tool cache) is verified, and fetched, again.
     */
    private static final StampedMemo<Path, List<@Nullable FileStamp>, List<Path>> VERIFIED = StampedMemo.bounded(4);

    private static List<@Nullable FileStamp> stamps(List<Path> jars) {
        List<@Nullable FileStamp> out = new ArrayList<>();
        for (Path jar : jars) out.add(FileStamp.of(jar));
        return out;
    }

    /** Verified jars under the tool cache; anything absent or off-pin is re-fetched from {@code repos}. */
    public static Path[] ensureJars(Supplier<RepoGroup> repos) throws IOException {
        return ensureJars(toolCache(), PINNED_JARS, jar -> fetchVerified(jar, repos.get()));
    }

    /** A pinned jar's verified bytes, fetched from wherever the caller fetches. */
    interface Fetch {
        Path fetch(PinnedJar jar) throws IOException;
    }

    /** As {@link #ensureJars(Supplier)}: {@code pins} under {@code cache}, a missing or off-pin one through {@code fetch}. */
    static Path[] ensureJars(Path cache, List<PinnedJar> pins, Fetch fetch) throws IOException {
        try {
            return VERIFIED.getDiscovered(cache, BuildLogicGroovyHost::stamps, () -> {
                        try {
                            return verify(cache, pins, fetch);
                        } catch (IOException e) {
                            throw new UncheckedIOException(e);
                        }
                    })
                    .toArray(Path[]::new);
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    private static List<Path> verify(Path cache, List<PinnedJar> pins, Fetch fetch) throws IOException {
        Files.createDirectories(cache);
        List<Path> jars = new ArrayList<>();
        for (PinnedJar jar : pins) {
            Path out = cache.resolve(jar.fileName());
            if (!published(out, jar.sha256())) {
                publish(Objects.requireNonNull(fetch.fetch(jar)), out, jar.sha256());
            }
            jars.add(out);
        }
        return List.copyOf(jars);
    }

    /**
     * Where the forked Groovy's jars live: {@code <store>/tools/build-logic-groovy}.
     *
     * <p>Beside the other provisioned distributions, and for the same reason — {@link
     * JkDirs#toolsDir()} states it. {@code JK_CACHE_DIR} is deliberately not read here: it selects
     * the action cache, and these are fetched artifacts, so honouring it put seven jars somewhere
     * the retention sweep reclaims.
     */
    static Path toolCache() {
        return JkDirs.tools().resolve("build-logic-groovy");
    }

    /**
     * True when {@code out} holds exactly the pinned bytes. Presence alone is not enough: the old
     * {@code size > 0} test accepted a download truncated by a killed engine <em>forever</em>, and
     * the only symptom was a bare {@code ClassNotFoundException} from the child JVM.
     */
    static boolean published(Path out, String sha256) {
        try {
            return Files.isRegularFile(out) && sha256.equalsIgnoreCase(Hashing.sha256Hex(out));
        } catch (IOException unreadable) {
            return false;
        }
    }

    /**
     * Through {@code repos}, the user's repositories — the verified fetch jk
     * already has: streamed to a temp in a CAS shard, hashed while written, deleted on failure,
     * routed through the mirror that stands in for the repository, refused unless its bytes are the
     * pin. Never a second hand-rolled downloader.
     */
    private static Path fetchVerified(PinnedJar jar, RepoGroup repos) throws IOException {
        try {
            return repos.tryFetchArtifact(jar.coordinate(), jar.sha256())
                    .orElseThrow(() -> new MavenRepo.ArtifactNotFoundException(
                            jar.coordinate() + " (" + jar.fileName() + ") is in none of the configured repositories",
                            jar.coordinate()))
                    .fetched()
                    .cachePath();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("interrupted fetching " + jar.fileName(), e);
        }
    }

    /**
     * Verify {@code source} against the pin, then publish atomically: temp beside the target, one
     * rename. A partial file can never appear at {@code out}, and a mismatch names the jar and the
     * directory so the user can act on it.
     */
    static void publish(Path source, Path out, String sha256) throws IOException {
        String actual = Hashing.sha256Hex(source);
        if (!sha256.equalsIgnoreCase(actual)) {
            throw new IOException("sha256 mismatch for " + out.getFileName() + " under " + out.getParent()
                    + " — expected " + sha256 + ", got " + actual);
        }
        AtomicWrites.copy(source, out);
    }
}
