// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PickedUpOptions;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.plugin.build.KeyProbe;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.runtime.TaskDecl;
import java.io.IOException;
import java.io.Reader;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.function.BooleanSupplier;
import org.jspecify.annotations.Nullable;

/**
 * A step's {@link KeyProbe}: what it reads that no file holds (a live database's schema), measured
 * by an action of its own ahead of the step. That action is never cached, for nothing jkd can see
 * says when the measurement would differ; its one output is what the probe printed last, and the
 * step takes it as an input. So the probe runs in every build that reaches the step, and the step
 * only when what it measured moved.
 */
final class KeyProbes {

    private KeyProbes() {}

    /** The worker op that runs a probe, and the kind of its action. */
    static final String OP = "plugin-probe";

    static final String KIND = "java:" + OP;

    /** The role of the input a step reads its probe's answer under, and that output's name. */
    static final String ROLE = "probe";

    /** How long a probe may take: a database that does not answer must not hold the build. */
    static final long LIMIT_MS = 120_000;

    /** The most of one printed line that is kept; an answer past it is refused, never cut. */
    static final int MAX_LINE = 64 << 10;

    /**
     * The action that runs the probe of {@code plugin}'s {@code step}, whose {@code config} may name secrets the probe
     * reads, over the plugin's code and the fetched {@code
     * tools} the step has, with the step's input on its answer added to {@code stepInputs}; null
     * for a step without a probe.
     */
    static @Nullable Map<String, Object> plan(
            Members.Member m,
            String plugin,
            PluginConfig config,
            PluginCode code,
            TaskDecl step,
            Map<String, Object> tools,
            List<Object> stepInputs,
            String toolchain,
            String javaHome,
            String packCode)
            throws IOException {
        KeyProbe probe = step.keyProbe();
        if (probe == null) return null;
        List<Object> paths = new ArrayList<>();
        for (String tool : probe.tools()) {
            Object path = tools.get(tool);
            if (path == null)
                throw new IOException("its key probe " + probe.main() + " needs " + tool
                        + ", which is no step dependency of the step");
            paths.add(path);
        }
        String id = Planner.prefix(m) + KIND + ":" + step.name();
        stepInputs.add(J.obj("role", ROLE, "action", id, "output", ROLE));
        return J.obj(
                "id",
                id,
                "member",
                m.id(),
                "kind",
                KIND,
                "label",
                step.name() + " key probe",
                "stage",
                "generate",
                "outputs",
                J.list(J.obj("name", ROLE, "path", "plugin/" + step.name() + ".probe", "kind", "file")),
                "toolchain",
                toolchain,
                "cacheable",
                false,
                "key",
                Planner.tookEnv(
                        Planner.key(
                                packCode,
                                "plugin",
                                plugin + "@" + code.digest(),
                                "probe",
                                MiniJson.write(
                                        J.obj("main", probe.main(), "args", new ArrayList<Object>(probe.args()))),
                                StepSecrets.SPEC,
                                StepSecrets.keyed(config)),
                        "probe",
                        config.env()),
                "jobEnv",
                config.secrets().isEmpty() ? null : true,
                "cost",
                J.obj("childBytes", Plugins.STEP_CHILD_BYTES),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JAVAC,
                                "spec",
                                J.obj(
                                        "op",
                                        OP,
                                        "plugin",
                                        plugin,
                                        "declared",
                                        code.spec(),
                                        "step",
                                        step.name(),
                                        "main",
                                        probe.main(),
                                        "args",
                                        new ArrayList<Object>(probe.args()),
                                        "tools",
                                        paths,
                                        "javaHome",
                                        javaHome,
                                        "moduleDir",
                                        m.dir().toString(),
                                        StepSecrets.SPEC,
                                        StepSecrets.named(config),
                                        "secretEnv",
                                        new TreeMap<String, Object>(probe.secretEnv())))));
    }

    /** The worker's side: runs the probe and writes its answer. */
    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        String id = J.str(spec, "plugin", "");
        String who = "plugin " + id + " step " + J.str(spec, "step", "") + ": its key probe";
        boolean declared = spec.get("declared") != null;
        List<Path> cp = new ArrayList<>();
        if (declared) {
            Map<String, Object> d = J.map(spec, "declared");
            for (String f : J.strs(d, "classpath")) cp.add(Path.of(f));
            String why = PluginFork.declaredRefusal(id, J.str(d, "trustKey", ""), cp);
            if (why != null) return PluginFork.failed(x, why);
        } else {
            cp.addAll(Plugins.classpath(id));
        }
        for (String tool : J.strs(spec, "tools")) cp.addAll(ToolJars.classpath(Path.of(tool)));
        List<String> cmd = new ArrayList<>();
        cmd.add(JdkFingerprint.java(Path.of(J.str(spec, "javaHome", System.getProperty("java.home"))))
                .toString());
        cmd.add("-Xmx" + (Plugins.STEP_HEAP_BYTES >> 20) + "m");
        cmd.add("-Xlog:disable");
        cmd.add("-Xlog:all=warning:stderr");
        cmd.add("-Duser.home=" + System.getProperty("user.home"));
        cmd.add(HostTemp.jvmFlag());
        cmd.add("-cp");
        cmd.add(Classpaths.join(cp));
        cmd.add(J.str(spec, "main", ""));
        cmd.addAll(J.strs(spec, "args"));
        ProcessBuilder pb = new ProcessBuilder(cmd)
                .directory(Path.of(J.str(spec, "moduleDir", ".")).toFile());
        if (declared) {
            Map<String, String> kept = ChildEnv.map();
            for (String name : PluginFork.DECLARED_ENV) {
                String v = ChildEnv.get(ProcessEnv.all(), name);
                if (v != null) kept.put(name, v);
            }
            ChildEnv.replace(pb, kept);
        }
        StepSecrets secrets;
        try {
            secrets = StepSecrets.of(x, spec);
        } catch (IllegalStateException unset) {
            return PluginFork.failed(x, who + ": " + unset.getMessage());
        }
        ChildEnv.putAll(pb, secrets.env(J.map(spec, "secretEnv")));
        Answer answer;
        try (ChildPeak peak = new ChildPeak(true)) {
            answer = ask(pb, LIMIT_MS, x::cancelled, peak);
            x.childPeak.set(peak.peakBytes());
        }
        if (answer.problem() != null) return PluginFork.failed(x, who + " " + secrets.mask(answer.problem()));
        Path out = x.output(ROLE);
        Files.createDirectories(out.getParent());
        Files.writeString(out, secrets.mask(answer.line()) + "\n");
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(J.obj("name", ROLE)), 0);
    }

    /** What a probe said: the last line of its standard output, or what went wrong. */
    record Answer(String line, @Nullable String problem) {}

    /**
     * Runs {@code pb} for its answer. Its output is read beside the wait, in bounded memory, so
     * neither a probe that hangs with its output open nor one that never stops printing outlasts
     * {@code limitMs} or a cancel; either way every process below it is killed.
     */
    static Answer ask(ProcessBuilder pb, long limitMs, BooleanSupplier cancelled, @Nullable ChildPeak peak)
            throws IOException, InterruptedException {
        Process p = ChildEnv.start(pb);
        try {
            if (peak != null) peak.watch(p);
            p.getOutputStream().close();
            Said out = new Said();
            Said err = new Said();
            List<Future<?>> readers = List.of(
                    JkThreads.platform().submit(() -> out.read(p.inputReader(StandardCharsets.UTF_8))),
                    JkThreads.platform().submit(() -> err.read(p.errorReader(StandardCharsets.UTF_8))));
            long end = Clock.SYSTEM.nanos() + TimeUnit.MILLISECONDS.toNanos(limitMs);
            while (!p.waitFor(PluginFork.CANCEL_POLL_MS, TimeUnit.MILLISECONDS)) {
                if (cancelled.getAsBoolean()) return new Answer("", "was cancelled");
                if (Clock.SYSTEM.nanos() - end >= 0)
                    return new Answer("", "did not answer within " + limitMs / 1000 + " s; it was stopped");
            }
            for (Future<?> reader : readers) {
                try {
                    reader.get(10, TimeUnit.SECONDS);
                } catch (TimeoutException | ExecutionException heldOpen) {
                    return new Answer("", "ended, and a process it started holds its output open");
                }
            }
            int exit = p.exitValue();
            if (exit != 0) {
                List<String> tail = new ArrayList<>(out.tail());
                tail.addAll(err.tail());
                tail = PickedUpOptions.drop(tail);
                return new Answer("", "failed: exit " + exit + (tail.isEmpty() ? "" : "\n" + String.join("\n", tail)));
            }
            String line = out.last();
            if (line == null) return new Answer("", "printed no answer");
            if (line.length() > MAX_LINE)
                return new Answer("", "answered with a line over " + MAX_LINE + " characters");
            return new Answer(line, null);
        } finally {
            PluginFork.killTree(p);
        }
    }

    /** One output of a probe: its last lines, each kept to one character over {@link #MAX_LINE}. */
    private static final class Said {
        private final Deque<String> lines = new ArrayDeque<>();

        void read(Reader from) {
            try (from) {
                StringBuilder line = new StringBuilder();
                char[] buffer = new char[8192];
                int n;
                while ((n = from.read(buffer)) > 0) {
                    for (int i = 0; i < n; i++) {
                        if (buffer[i] == '\n') {
                            add(line);
                        } else if (line.length() <= MAX_LINE) {
                            line.append(buffer[i]);
                        }
                    }
                }
                add(line);
            } catch (IOException e) {
                throw new UncheckedIOException(e);
            }
        }

        private synchronized void add(StringBuilder line) {
            String said = line.toString().strip();
            line.setLength(0);
            if (said.isEmpty()) return;
            if (lines.size() >= PluginFork.TAIL) lines.removeFirst();
            lines.addLast(said);
        }

        synchronized List<String> tail() {
            return List.copyOf(lines);
        }

        synchronized @Nullable String last() {
            return lines.peekLast();
        }
    }
}
