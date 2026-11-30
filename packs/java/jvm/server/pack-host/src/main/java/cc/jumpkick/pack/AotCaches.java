// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.JlinkImage;
import cc.jumpkick.compile.LibDirLayout;
import cc.jumpkick.engine.plugin.JobWorkers;
import cc.jumpkick.host.AotTraining;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.ClassPathJar;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.jdk.JdkFingerprint;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.time.Duration;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/**
 * {@code jk build --aot-cache} (the request's {@code startupCache}): the program laid out under the
 * member's {@code aot-cache} directory as jk's {@code AotCachePackage} lays it out (the thin jar
 * with a {@code Class-Path} onto {@code lib/}, the runtime jars there under their own names), a JVM
 * startup cache trained from a run of it ({@link AotTraining}, as the jlink image trains its own: a
 * JEP 483/514 AOT cache on JDK 25 and later, a CDS archive before), proved to map, and a launcher
 * and {@code aot-cache.toml} that pin the JVM it is keyed to.
 *
 * <p>The cache holds each jar's modification time, and the JVM refuses it when one moved ("timestamp
 * has changed"); a relocated directory is fine, its paths being relative. The worker writes the
 * directory where the member's outputs are, so what it trained is what the user runs; a restore
 * from jkd's store would lay the jars down with new times, so the action is never cached and
 * trains on each such build, as jk's did.
 */
final class AotCaches {

    private AotCaches() {}

    static final String OP = "aot-cache";

    /** The directory's name beside the member's jar, as jk's. */
    static final String DIR = "aot-cache";

    /** The training JVMs, which jkd leases beside the worker. */
    private static final long CHILD_BYTES = 1L << 30;

    /** A run that has not settled by then fails the training. */
    private static final Duration TIMEOUT = Duration.ofSeconds(180);

    /** Whether {@code request} asks for the startup cache. */
    static boolean asked(Map<String, Object> request) {
        return J.bool(request, "startupCache");
    }

    /**
     * The training action of {@code c.m()} when the request asks for it and the member has a
     * program; a member without one says so (info) and trains nothing.
     */
    static void plan(
            Shipping.Context c, String prefix, Map<String, Object> request, List<Object> diags, List<Object> out) {
        if (!asked(request)) return;
        Members.Member m = c.m();
        if (c.mainClass().isEmpty()) {
            diags.add(J.obj(
                    "severity", "info",
                    "code", "java:aot-cache",
                    "message", m.name() + ": no program (no main class), so no startup cache to train"));
            return;
        }
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "jar", "action", c.jar(), "output", "jar"));
        ins.addAll(c.runtimeDeps());
        out.add(J.obj(
                "id",
                prefix + "java:aot-cache",
                "member",
                m.id(),
                "kind",
                Shipping.KIND_PACKAGE,
                "label",
                "startup cache",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "cache", "path", DIR, "kind", "dir")),
                "toolchain",
                c.jdk().toolchain(),
                "toolchainExact",
                true,
                "key",
                Planner.key(c.code(), "op", OP, "main", c.mainClass()),
                "cacheable",
                false,
                "jobEnv",
                true,
                "cost",
                J.obj("childBytes", CHILD_BYTES),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JAVAC,
                                "spec",
                                J.obj(
                                        "op", OP,
                                        "javaHome", c.jdk().home(),
                                        "appName", m.name(),
                                        "mainClass", c.mainClass())))));
    }

    /** The worker's side: lay the program out, train and prove the cache, write its pins. */
    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Map<String, Object> spec)
            throws IOException, InterruptedException {
        Path out = x.output("cache");
        PathUtil.deleteRecursively(out);
        Files.createDirectories(out.resolve("lib"));
        Path thin = x.inputs("jar").getFirst();
        List<String> names = new ArrayList<>();
        boolean boot = false;
        for (LibDirLayout.Lib lib : ShipOps.libs(x.inputs("dependency"))) {
            Files.copy(lib.jar(), out.resolve("lib").resolve(lib.name()), StandardCopyOption.REPLACE_EXISTING);
            names.add(lib.name());
            if (lib.name().startsWith("spring-boot-")) boot = true;
        }
        String appJar = thin.getFileName().toString();
        ClassPathJar.write(thin, out.resolve(appJar), ClassPathJar.under("lib", names), J.str(spec, "mainClass", ""));
        JlinkImage.stamp(out);

        Path home = Path.of(J.str(spec, "javaHome", System.getProperty("java.home")));
        String java = JdkFingerprint.java(home).toString();
        boolean aot = Planner.feature(home) >= 25;
        String cacheFile = aot ? "app.aot" : "app.jsa";
        // A Spring Boot program refreshes its whole context and exits: the start worth caching.
        List<String> jvmArgs = boot ? List.of("-Dspring.context.exit=onRefresh") : List.of();
        List<String> runArgs = List.of("-jar", appJar);
        Map<String, String> env = new HashMap<>(x.jobEnv() == null ? ProcessEnv.all() : x.jobEnv());
        env.put("JAVA_HOME", home.toString());
        AotTraining.Launcher launcher = new AotTraining.Launcher() {
            @Override
            public List<String> java(String runName) {
                return List.of(java);
            }

            @Override
            public Path cwd() {
                return out;
            }

            @Override
            public Map<String, String> env() {
                return env;
            }

            @Override
            public boolean wholeEnv() {
                return true;
            }

            @Override
            public Process start(ProcessBuilder pb) throws IOException {
                Process process = ChildEnv.start(pb);
                JobWorkers.register(process);
                return process;
            }
        };
        Path work = Files.createTempDirectory(out.getParent(), ".aot-train-");
        try {
            x.event("label", J.obj("text", "training the " + (aot ? "AOT cache" : "CDS archive")));
            if (aot) {
                AotTraining.trainAotCache(
                        launcher,
                        jvmArgs,
                        runArgs,
                        AotTraining.Target.local(out.resolve(cacheFile)),
                        AotTraining.Target.local(work.resolve("app.aotconf")),
                        TIMEOUT,
                        line -> x.event("output", J.obj("stream", "stderr", "line", line)));
            } else {
                AotTraining.trainCdsArchive(
                        launcher,
                        jvmArgs,
                        runArgs,
                        AotTraining.Target.local(out.resolve(cacheFile)),
                        TIMEOUT,
                        line -> x.event("output", J.obj("stream", "stderr", "line", line)));
            }
        } catch (IOException e) {
            x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", e.getMessage())));
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        } finally {
            PathUtil.deleteRecursively(work);
        }
        String runFlag = (aot ? "-XX:AOTCache=" : "-XX:SharedArchiveFile=") + cacheFile;
        writePins(out, thin, java, cacheFile, runFlag, appJar);
        x.event(
                "label",
                J.obj(
                        "text",
                        "trained " + DIR + "/" + cacheFile + " ("
                                + Files.size(out.resolve(cacheFile)) / (1024 * 1024) + " MiB, verified); run it with "
                                + DIR + "/" + launcherName()));
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    private static String launcherName() {
        return Os.isWindows() ? "run.cmd" : "run.sh";
    }

    /**
     * jk's {@code aot-cache.toml} (what the cache is pinned to) and its launcher, which pins the JVM
     * and the working directory, both part of the cache's key.
     */
    private static void writePins(Path out, Path thin, String java, String cacheFile, String runFlag, String appJar)
            throws IOException {
        Files.writeString(
                out.resolve("aot-cache.toml"),
                """
                # Written by `jk build --aot-cache`. The cache is void if a jar here changes (or its
                # modification time), or a JVM other than the one below runs it: the JVM says none of
                # that at default log level (-Xlog:aot says why it refused one).
                cache        = "%s"
                app-sha256   = "%s"
                java         = "%s"
                run          = "%s %s -jar %s"
                """.formatted(cacheFile, Hashing.sha256Hex(thin), java, java, runFlag, appJar),
                StandardCharsets.UTF_8);
        Path launcher = out.resolve(launcherName());
        // JVM options ride JK_JAVA_OPTS: "$@" lands after -jar, the application's arguments.
        String body = Os.isWindows()
                ? "@echo off\r\ncd /d \"%~dp0\"\r\n\"" + java + "\" %JK_JAVA_OPTS% " + runFlag + " -jar " + appJar
                        + " %*\r\n"
                : "#!/bin/sh\n"
                        + "# The cache is keyed to this JVM and these jars; both are pinned here.\n"
                        + "# JVM options: JK_JAVA_OPTS=... ./run.sh   application arguments: ./run.sh a b c\n"
                        + "cd \"$(dirname \"$0\")\" || exit 1\n"
                        + "exec \"" + java + "\" ${JK_JAVA_OPTS} " + runFlag + " -jar " + appJar + " \"$@\"\n";
        Files.writeString(launcher, body, StandardCharsets.UTF_8);
        launcher.toFile().setExecutable(true, false);
    }
}
