// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.KspProcessors;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.PickedUpOptions;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.runtime.PlannerKsp;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;

/**
 * The KSP round ahead of a Kotlin compile, run on the {@link Langs#POOL} worker (op {@link
 * Langs#OP_KSP}): KSP2 forked on this JVM's runtime with the member's processor path, its outputs
 * laid into the action's four directories. {@link Langs#ksp} plans it.
 */
final class KspRound {

    private KspRound() {}

    /** The KSP round (op {@link Langs#OP_KSP}) on this worker. */
    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Path kotlinOut = x.output("kotlin");
        Path javaOut = x.output("java");
        Path classesOut = x.output("classes");
        Path resourcesOut = x.output("resources");
        List<Path> processorPath = x.inputs("processorpath");
        KspProcessors.Split split = KspProcessors.split(processorPath);
        Path work = HostTemp.directory("ksp");
        try {
            for (Path d : List.of(kotlinOut, javaOut, classesOut, resourcesOut)) {
                PathUtil.deleteRecursively(d);
                Files.createDirectories(d);
            }
            boolean kotlinSources = false;
            for (Path p : x.inputs("source")) kotlinSources |= p.toString().endsWith(".kt");
            if (split.ksp().isEmpty() || !kotlinSources) return nothingToRun(x, kotlinSources, split);
            List<String> cmd = command(x, spec, work, processorPath);
            x.event(
                    "label",
                    J.obj(
                            "text",
                            "KSP " + J.str(spec, "version", "") + ": "
                                    + split.ksp().size() + " processor jar"
                                    + (split.ksp().size() == 1 ? "" : "s")));
            Ran ran = fork(cmd, x.cwd());
            if (!said(x, ran)) return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
            for (String[] sub : new String[][] {
                {"kotlin", kotlinOut.toString()},
                {"java", javaOut.toString()},
                {"classes", classesOut.toString()},
                {"resources", resourcesOut.toString()}
            }) {
                Path from = work.resolve(sub[0]);
                if (Files.isDirectory(from)) PathUtil.copyTree(from, Path.of(sub[1]));
            }
            return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
        } finally {
            PathUtil.deleteRecursively(work);
        }
    }

    /**
     * No KSP processor on the path, or no Kotlin to run one on: nothing runs, and javac's
     * processors over Kotlin code are said to miss what they would generate from it.
     */
    private static PackWorkerMain.Outcome nothingToRun(
            PackWorkerMain.Exec x, boolean kotlinSources, KspProcessors.Split split) {
        if (kotlinSources && !split.javac().isEmpty()) {
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    "warning",
                                    "code",
                                    "java:unsupported",
                                    "message",
                                    "the annotation processors are not KSP processors: they run on the Java"
                                            + " sources only (kapt is not built), so what they would generate"
                                            + " from Kotlin code is missing")));
        }
        x.event("label", J.obj("text", "KSP: no KSP processor"));
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    /** KSP2's command line as jk's engine spells it ({@code PlannerKsp}), on this JVM's runtime. */
    private static List<String> command(
            PackWorkerMain.Exec x, Map<String, Object> spec, Path work, List<Path> processorPath) {
        List<Path> ktRoots = new ArrayList<>();
        for (String root : J.strs(spec, "roots")) {
            Path d = x.cwd().resolve(root);
            if (Files.isDirectory(d)) ktRoots.add(d);
        }
        List<Path> libs = PluginProvided.compileClasspath(x, spec);
        libs.removeIf(p -> !Files.exists(p));
        libs.addAll(LangCompile.pathsOf(spec, "library"));
        Path javaHome = Path.of(J.str(spec, "javaHome", System.getProperty("java.home")));
        List<String> cmd = PlannerKsp.command(
                JdkFingerprint.java(Path.of(System.getProperty("java.home"))),
                LangCompile.pathsOf(spec, "closure"),
                J.str(spec, "moduleName", "main"),
                ktRoots,
                x.cwd(),
                work,
                J.str(spec, "kotlinVersion", ""),
                String.valueOf((int) J.num(spec, "jvmTarget", 21)),
                javaHome,
                libs,
                List.of(),
                processorPath);
        // KSP's JVM takes this worker's user.home (Rpc.homeFromEnvironment), not the account's.
        cmd = new ArrayList<>(cmd);
        cmd.add(1, "-Duser.home=" + System.getProperty("user.home"));
        return cmd;
    }

    /** How the KSP JVM ended: within the time it has, its exit, and everything it printed. */
    private record Ran(boolean done, int exit, String output) {}

    private static Ran fork(List<String> cmd, Path cwd) throws IOException, InterruptedException {
        ProcessBuilder pb = new ProcessBuilder(cmd).directory(cwd.toFile()).redirectErrorStream(true);
        Process proc = ChildEnv.start(pb);
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        Future<?> drain = JkThreads.platform().submit(() -> {
            try (var in = proc.getInputStream()) {
                in.transferTo(bytes);
            } catch (IOException ignored) {
                // closed with the process
            }
        });
        boolean done = proc.waitFor(15, TimeUnit.MINUTES);
        if (!done) proc.destroyForcibly();
        try {
            drain.get(5, TimeUnit.SECONDS);
        } catch (ExecutionException | TimeoutException ignored) {
            // the output read so far is what there is
        }
        return new Ran(done, done ? proc.exitValue() : -1, bytes.toString(StandardCharsets.UTF_8));
    }

    /** KSP's warnings and notes as diagnostics; false, with an error saying why, when it failed. */
    private static boolean said(PackWorkerMain.Exec x, Ran ran) {
        for (String[] d : PlannerKsp.diagnostics(ran.output())) {
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    "warn".equals(d[0]) ? "warning" : "info",
                                    "code",
                                    "java:ksp",
                                    "message",
                                    d[1])));
        }
        if (ran.done() && ran.exit() == 0) return true;
        String said = PickedUpOptions.drop(ran.output());
        x.event(
                "diagnostic",
                J.obj(
                        "diagnostic",
                        J.obj(
                                "severity",
                                "error",
                                "code",
                                "java:ksp",
                                "message",
                                (ran.done() ? "KSP exited " + ran.exit() : "KSP timed out after 15 minutes")
                                        + (said.isBlank() ? "" : ":\n" + tailOf(said, 60)))));
        return false;
    }

    private static String tailOf(String s, int lines) {
        String[] all = s.strip().split("\n");
        return String.join("\n", Arrays.asList(all).subList(Math.max(0, all.length - lines), all.length));
    }
}
