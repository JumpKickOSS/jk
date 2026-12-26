// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.config.PluginTuning;
import cc.jumpkick.config.PluginTunings;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PreferIpv4;
import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Properties;
import org.jspecify.annotations.Nullable;

/**
 * JVM flags for jk's own forked workers (compilers, plugin tools). Concurrent workers share a
 * RAM budget ({@link #DEFAULT_MAX_RAM_PERCENT} divided by concurrency). Tuning comes from the
 * request {@link cc.jumpkick.config.Session} via {@link #tuning()} (CLI &gt; env &gt; {@code [java.jvm]}
 * &gt; default).
 */
public final class JvmOptions {

    private JvmOptions() {}

    /** Conservative default: a worker plus the resident CLI fit under it. */
    public static final double DEFAULT_MAX_RAM_PERCENT = 50.0;

    /**
     * Batch GC for jk-owned forks (compilers/plugins).
     */
    public static final String BATCH_DEFAULT_GC = "parallel";

    /**
     * First JDK feature that accepts {@code --sun-misc-unsafe-memory-access} (JEP 498). Older hosts
     * abort with "Unrecognized option" if the flag is present.
     */
    public static final int JEP498_UNSAFE_MEMORY_ACCESS_MIN_FEATURE = 23;

    /** Acknowledges memory-access {@code sun.misc.Unsafe} use on JDK ≥ 23 batch hosts. */
    public static final String JEP498_UNSAFE_MEMORY_ACCESS_ALLOW = "--sun-misc-unsafe-memory-access=allow";

    /**
     * Metaspace cap for jk-owned batch workers, outside the heap budget (avoids concurrent-worker
     * native overcommit).
     */
    public static final long DEFAULT_MAX_METASPACE_MB = 256;

    /**
     * Thread stack for jk-owned batch workers (compilers, plugin tools): they rarely need deep
     * stacks, so a smaller reserve buys headroom.
     */
    public static final long DEFAULT_STACK_KB = 512;

    /**
     * The JVM flags of a batch fork under {@code settings}, dividing the heap cap across {@code
     * concurrency} simultaneously-launched JVMs (pass {@code 1} for a lone worker). A heap pinned in
     * the tuning's own args leaves out jk's {@code MaxRAMPercentage}.
     */
    static List<String> flags(PluginTuning settings, int concurrency) {
        PluginTuning s = settings == null ? PluginTuning.NONE : settings;
        double perJvm = ramPercent(s.maxRamPercent()) / Math.max(1, concurrency);
        String gc = (s.gc() != null ? s.gc() : BATCH_DEFAULT_GC).toLowerCase(Locale.ROOT);

        List<String> out = new ArrayList<>();
        if (!anyPinsHeap(s.extraArgs())) out.add("-XX:MaxRAMPercentage=" + fmt(perJvm));
        addCollector(out, s, gc);
        addHardening(out, s, concurrency, gc);
        out.addAll(s.extraArgs());
        return out;
    }

    /**
     * {@code requested} within the (0, 100] HotSpot accepts: above 100 is all of RAM, and none, zero
     * or less is {@link #DEFAULT_MAX_RAM_PERCENT}. A JVM refuses to start on a value outside it.
     */
    static double ramPercent(@Nullable Double requested) {
        if (requested == null || !(requested > 0)) return DEFAULT_MAX_RAM_PERCENT;
        return Math.min(100.0, requested);
    }

    /**
     * The flag for {@code gc} (none for {@code default}, {@code none} or an unrecognized name), then
     * string deduplication where it has an effect (G1, ZGC).
     */
    private static void addCollector(List<String> out, PluginTuning s, String gc) {
        switch (gc) {
            case "zgc" -> out.add("-XX:+UseZGC");
            case "g1" -> out.add("-XX:+UseG1GC");
            case "parallel" -> out.add("-XX:+UseParallelGC");
            case "serial" -> out.add("-XX:+UseSerialGC");
            default -> {
                /* the JVM's own default */
            }
        }
        boolean dedup = s.stringDedup() == null || s.stringDedup();
        if (dedup && (gc.equals("zgc") || gc.equals("g1"))) out.add("-XX:+UseStringDeduplication");
    }

    private static PluginTuning tuning() {
        var session = SessionContext.current();
        PluginTuning t = session.jvm();
        PluginTuning base = t == null ? PluginTuning.NONE : t;
        // The jk.toml [java.jvm] table overlays here, at fork time, engine-side (thin-client contract):
        // the session carries only the client's flag/env layers, so a client of any age gets
        // current-engine [java.jvm] interpretation.
        return PluginTunings.overlayProject(base, session.workingDir());
    }

    /**
     * Worker-fork JVM flags for {@code concurrency} simultaneously-launched batch JVMs (compilers,
     * plugin tools), built from the request's {@linkplain #tuning() tuning}, so a {@code [java.jvm]}
     * table reaches the worker. The collector is {@link #BATCH_DEFAULT_GC} unless the tuning names one.
     *
     * <p>When the host JVM is feature ≥ {@link #JEP498_UNSAFE_MEMORY_ACCESS_MIN_FEATURE}, also
     * acknowledges JEP 498 memory-access {@code sun.misc.Unsafe} use so annotation processors and
     * compiler hosts (Lombok, KSP's IntelliJ containers, …) do not flood stderr with HotSpot's
     * terminal-deprecation banner. The running engine feature is assumed (engine-hosted workers).
     * For a different host (e.g. project-pinned {@code javac}), use {@link #batchFlags(int, int)}.
     */
    public static List<String> batchFlags(int concurrency) {
        return batchFlags(concurrency, Runtime.version().feature());
    }

    /**
     * As {@link #batchFlags(int)}, but sizes the JEP 498 allow flag for {@code hostFeature} — the
     * feature major of the JVM that will actually start (from {@code release} / {@link
     * Runtime#version()}). Hosts below {@link #JEP498_UNSAFE_MEMORY_ACCESS_MIN_FEATURE} never get
     * the flag.
     */
    public static List<String> batchFlags(int concurrency, int hostFeature) {
        List<String> out = flags(tuning(), concurrency);
        appendJep498AllowIfSupported(out, hostFeature);
        return out;
    }

    /**
     * Feature major of {@code javaHome} from its {@code release} file ({@code JAVA_VERSION}), or
     * {@link Runtime#version()} when the file is missing or unreadable.
     */
    public static int hostFeature(Path javaHome) {
        Integer fromRelease = featureFromRelease(javaHome);
        return fromRelease != null ? fromRelease : Runtime.version().feature();
    }

    private static void appendJep498AllowIfSupported(List<String> out, int hostFeature) {
        if (hostFeature < JEP498_UNSAFE_MEMORY_ACCESS_MIN_FEATURE) return;
        if (!hasArgPrefix(out, "--sun-misc-unsafe-memory-access")) {
            out.add(JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        }
    }

    private static @Nullable Integer featureFromRelease(@Nullable Path javaHome) {
        if (javaHome == null) return null;
        Path release = javaHome.resolve("release");
        if (!Files.isRegularFile(release)) return null;
        Properties props = new Properties();
        try (InputStream in = Files.newInputStream(release)) {
            props.load(in);
        } catch (IOException e) {
            return null;
        }
        String raw = props.getProperty("JAVA_VERSION", "").trim();
        if (raw.length() >= 2 && raw.startsWith("\"") && raw.endsWith("\"")) {
            raw = raw.substring(1, raw.length() - 1);
        }
        if (raw.isEmpty()) return null;
        try {
            return Integer.parseInt(raw.split("[.+-]")[0]);
        } catch (NumberFormatException e) {
            return null;
        }
    }

    /**
     * True when {@code arg} sets a heap or a RAM ceiling, with or without a launcher {@code -J}
     * prefix: {@code -Xmx}, {@code -Xms}, {@code -XX:MaxHeapSize}, {@code -XX:SoftMaxHeapSize},
     * {@code -XX:MaxRAM*}.
     */
    public static boolean pinsHeap(String arg) {
        if (arg == null || arg.isEmpty()) return false;
        String bare = bareJvmArg(arg);
        return bare.startsWith("-Xmx")
                || bare.startsWith("-Xms")
                || bare.startsWith("-XX:MaxHeapSize")
                || bare.startsWith("-XX:MinHeapSize")
                || bare.startsWith("-XX:InitialHeapSize")
                || bare.startsWith("-XX:SoftMaxHeapSize")
                || bare.startsWith("-XX:MaxRAM");
    }

    /** Strip one launcher {@code -J} prefix. {@code -javaagent} is not one. */
    private static String bareJvmArg(String arg) {
        if (arg.startsWith("-J") && arg.length() > 2 && arg.charAt(2) == '-') return arg.substring(2);
        return arg;
    }

    private static boolean anyPinsHeap(List<String> args) {
        for (String a : args) {
            if (pinsHeap(a)) return true;
        }
        return false;
    }

    /**
     * For a batch worker the metaspace cap, the CPU share, the stack, the IPv4 preference and {@code
     * ExitOnOutOfMemoryError}, each unless already set in {@code extraArgs}. The CPU share is added only when the fork's collector is named ({@code gc}, or a {@code -XX:+Use…GC} in {@code
     * extraArgs}): HotSpot picks SerialGC for one CPU, and the share bounds thread counts without
     * choosing the collector.
     */
    private static void addHardening(List<String> out, PluginTuning s, int concurrency, String gc) {
        List<String> extra = s.extraArgs();
        if (!hasArgPrefix(extra, "-XX:MaxMetaspaceSize", "-XX:MetaspaceSize")) {
            out.add("-XX:MaxMetaspaceSize=" + DEFAULT_MAX_METASPACE_MB + "m");
        }
        if (namesCollector(gc, extra) && !hasArgPrefix(extra, "-XX:ActiveProcessorCount")) {
            int cores = Math.max(1, Runtime.getRuntime().availableProcessors() / Math.max(1, concurrency));
            out.add("-XX:ActiveProcessorCount=" + cores);
        }
        if (!hasArgPrefix(extra, "-Xss")) {
            out.add("-Xss" + DEFAULT_STACK_KB + "k");
        }
        if (!hasArgPrefix(extra, "-D" + PreferIpv4.PROPERTY)) {
            out.add(PreferIpv4.JVM_FLAG);
        }
        // jk's own forks keep their temporary files on disk (HostTemp); the tuning's own -Djava.io.tmpdir
        // wins.
        if (!HostTemp.named(extra)) {
            String tmpdir = HostTemp.jvmFlag();
            if (tmpdir != null) out.add(tmpdir);
        }
        if (!hasArgPrefix(
                extra, "-XX:+ExitOnOutOfMemoryError", "-XX:-ExitOnOutOfMemoryError", "-XX:+CrashOnOutOfMemoryError")) {
            out.add("-XX:+ExitOnOutOfMemoryError");
        }
    }

    /** True when {@code gc} or a flag in {@code extra} selects a collector. */
    private static boolean namesCollector(String gc, List<String> extra) {
        if (gc.equals("zgc") || gc.equals("g1") || gc.equals("parallel") || gc.equals("serial")) return true;
        for (String a : extra) {
            if (a.startsWith("-XX:+Use") && a.endsWith("GC")) return true;
        }
        return false;
    }

    private static boolean hasArgPrefix(List<String> args, String... prefixes) {
        for (String a : args) {
            for (String p : prefixes) {
                if (a.startsWith(p)) return true;
            }
        }
        return false;
    }

    // ---- helpers --------------------------------------------------------

    /** Whole numbers render without a trailing {@code .0} ({@code 50}, not {@code 50.0}). */
    private static String fmt(double v) {
        if (v == Math.floor(v) && !Double.isInfinite(v)) return Long.toString((long) v);
        return String.format(Locale.ROOT, "%.1f", v);
    }
}
