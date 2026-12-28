// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.KspProcessors;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.PickedUpOptions;
import cc.jumpkick.host.Processes;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.runtime.PlannerKsp;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import org.jspecify.annotations.Nullable;

/**
 * The KSP round ahead of a Kotlin compile, run on the {@link Langs#POOL} worker (op {@link
 * Langs#OP_KSP}): KSP2 forked on this JVM's runtime with the member's processor path, its outputs
 * laid into the action's four directories. {@link Langs#ksp} plans it.
 */
final class KspRound {

    /** What one KSP round may take. */
    private static final Duration DEADLINE = Duration.ofMinutes(15);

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
            ProcessBuilder ksp =
                    new ProcessBuilder(cmd).directory(x.cwd().toFile()).redirectErrorStream(true);
            Processes.Captured ran = Processes.capture(ksp, DEADLINE);
            if (!said(x, ran, processorPath)) return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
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

    /** KSP's warnings and notes as diagnostics; false, with an error saying why, when it failed. */
    private static boolean said(PackWorkerMain.Exec x, Processes.Captured ran, List<Path> processorPath) {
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
        if (ran.ok()) return true;
        String said = PickedUpOptions.drop(ran.output());
        String broken = ran.timedOut() ? null : brokenProcessor(said, processorPath);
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
                                broken != null
                                        ? broken
                                        : (!ran.timedOut()
                                                        ? "KSP exited " + ran.exit()
                                                        : "KSP timed out after 15 minutes")
                                                + (said.isBlank() ? "" : ":\n" + tailOf(said, 60)))));
        return false;
    }

    /** What {@code ServiceLoader} says of a provider a service file names and it cannot load. */
    private static final Pattern NOT_LOADED =
            Pattern.compile("ServiceConfigurationError: (\\S+): (?:Provider )?(\\S+)[ :]+([^\\r\\n]+)");

    /**
     * The sentence for a run that ended because a processor jar's service file names a class that
     * cannot be loaded, the jar and the class in it; null for any other end. KSP says it as a stack
     * trace of its own loader, which names no jar.
     */
    static @Nullable String brokenProcessor(String output, List<Path> processorPath) {
        Matcher m = NOT_LOADED.matcher(output);
        if (!m.find()) return null;
        String service = m.group(1);
        String provider = m.group(2);
        String jar = null;
        for (Path p : processorPath) {
            if (names(p, "META-INF/services/" + service, provider))
                jar = p.getFileName().toString();
        }
        String why = m.group(3).strip().equals("not found")
                ? "has no such class"
                : "cannot load it: " + m.group(3).strip();
        return "the KSP processor " + (jar == null ? "" : jar + " ") + "names " + provider + " in META-INF/services/"
                + service + " and " + why + ". Use another version of it in [java.processor-dependencies]";
    }

    /** Whether the service file {@code entry} of the jar or directory {@code at} has a line that is {@code provider}. */
    private static boolean names(Path at, String entry, String provider) {
        try {
            byte[] text;
            if (Files.isDirectory(at)) {
                Path file = at.resolve(entry);
                if (!Files.isRegularFile(file)) return false;
                text = Files.readAllBytes(file);
            } else {
                try (ZipFile zip = new ZipFile(at.toFile())) {
                    ZipEntry e = zip.getEntry(entry);
                    if (e == null) return false;
                    text = zip.getInputStream(e).readAllBytes();
                }
            }
            return new String(text, StandardCharsets.UTF_8)
                    .lines()
                    .map(l -> l.replaceFirst("#.*", "").strip())
                    .anyMatch(provider::equals);
        } catch (IOException unreadable) {
            // The jar only names the culprit better: the failure is said without it.
            return false;
        }
    }

    private static String tailOf(String s, int lines) {
        String[] all = s.strip().split("\n");
        return String.join("\n", Arrays.asList(all).subList(Math.max(0, all.length - lines), all.length));
    }
}
