// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.PackagedTree;
import cc.jumpkick.engine.plugin.HeapLadder;
import cc.jumpkick.engine.plugin.WorkerFate;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.PickedUpOptions;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.MainClassScanner;
import cc.jumpkick.plugin.RepositoryRoute;
import cc.jumpkick.plugin.RuntimeEntry;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.plugin.protocol.StepLogins;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.tool.TrustedPlugins;
import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import java.util.jar.JarFile;
import org.jspecify.annotations.Nullable;

/**
 * One fork of a jk plugin worker on a spec file, as jk's engine forks it:
 * {@code java -cp <the plugin's jars> <its Main-Class> <spec>}, the plugin named by its protocol
 * prefix. Its replies are the lines of a file this host makes for it ({@link
 * PluginProtocol#REPLIES}), read as they come; what it, a library or a process of its own prints is
 * the plugin's own output, kept as a tail for a failure's message. And the {@code plugin-step}
 * op of the {@code javac} worker, which runs one declared step ({@link Plugins}).
 */
final class PluginFork {

    private PluginFork() {}

    /** The worker op that runs a plugin step. */
    static final String OP = "plugin-step";

    /** The worker op that runs a plugin's packager in place of the plain jar. */
    static final String OP_PACKAGE = "plugin-package";

    /** The keys of a packager's spec: the action's output it writes, "jar" without one, and the war's web files. */
    static final String OUTPUT = "output";

    static final String WEBAPP = "webapp";

    /** The key of an entry of a spec that where the program runs may bring. */
    static final String PROVIDED = "provided";

    /** The key of an entry of a spec that is another member of the workspace. */
    static final String MEMBER = "member";

    /** How a fork ended: its exit, its protocol replies other than labels, its error, its output tail. */
    record Result(int exit, List<String> replies, @Nullable String error, List<String> tail) {
        String failure() {
            String why = error != null ? error : "exit " + exit;
            return tail.isEmpty() ? why : why + "\n" + String.join("\n", tail);
        }
    }

    static final int TAIL = 40;

    /** Fork plugin {@code id}'s worker on {@code spec}; labels and diagnostics go to their sinks as they come. */
    static Result run(
            String id,
            String prefix,
            Path spec,
            String javaHome,
            @Nullable Consumer<String> onLabel,
            @Nullable Consumer<String> onDiagnostic)
            throws IOException, InterruptedException {
        return run(id, prefix, spec, javaHome, onLabel, onDiagnostic, () -> false);
    }

    /**
     * {@link #run(String, String, Path, String, Consumer, Consumer)}, its fork (and whatever the
     * plugin forked: Checkstyle, SpotBugs, PMD) killed once {@code cancelled} says so: a step jkd
     * cancelled (a sibling failed the build) must not run on and hold its memory into the next
     * command, as commons-io's lint JVMs held 1.7 GiB into its test step.
     */
    static Result run(
            String id,
            String prefix,
            Path spec,
            String javaHome,
            @Nullable Consumer<String> onLabel,
            @Nullable Consumer<String> onDiagnostic,
            BooleanSupplier cancelled)
            throws IOException, InterruptedException {
        return run(id, prefix, spec, javaHome, onLabel, onDiagnostic, cancelled, null);
    }

    /**
     * As above, what the run starts read by {@code peak} (the step's children, for the lease jkd
     * remembers). A plugin whose worker only forks its tool runs in this JVM ({@link
     * InHostPlugins}): one process per step, the tool's.
     */
    static Result run(
            String id,
            String prefix,
            Path spec,
            String javaHome,
            @Nullable Consumer<String> onLabel,
            @Nullable Consumer<String> onDiagnostic,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak)
            throws IOException, InterruptedException {
        return run(id, prefix, spec, javaHome, onLabel, onDiagnostic, cancelled, peak, Map.of());
    }

    /**
     * As above, jk's own plugin handed the logins of its step's repositories ({@code logins}, by
     * {@code id + "\n" + url}; {@link RepositoryLogins}): in this JVM's memory when it runs here,
     * on its standard input when it forks. Never in the spec, an argument or a variable.
     */
    static Result run(
            String id,
            String prefix,
            Path spec,
            String javaHome,
            @Nullable Consumer<String> onLabel,
            @Nullable Consumer<String> onDiagnostic,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak,
            Map<String, String[]> logins)
            throws IOException, InterruptedException {
        if (InHostPlugins.runsHere(id)) {
            return InHostPlugins.run(
                    id, prefix, spec, new Lines(prefix, onLabel, onDiagnostic), cancelled, peak, logins);
        }
        return fork(
                id,
                Plugins.classpath(id),
                false,
                prefix,
                spec,
                javaHome,
                onLabel,
                onDiagnostic,
                cancelled,
                peak,
                logins);
    }

    /**
     * A declared (third-party) plugin's run on {@code spec}: always a fork of its own, on its
     * classpath in jk's store ({@code cp}, its jar first), with only {@link #DECLARED_ENV}, and only
     * once {@link #declaredRefusal} finds the user still trusts {@code trustKey} and every file of
     * {@code cp} is the bytes the store names it by, read now (no cache): whatever the op (describe,
     * a step, any kind added later), whatever id the plugin takes. Nothing of it loads in this JVM.
     */
    static Result runDeclared(
            String id,
            List<Path> cp,
            String trustKey,
            String prefix,
            Path spec,
            String javaHome,
            @Nullable Consumer<String> onLabel,
            @Nullable Consumer<String> onDiagnostic,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak,
            Map<String, String[]> secrets)
            throws IOException, InterruptedException {
        String why = declaredRefusal(id, trustKey, cp);
        if (why != null) return new Result(1, List.of(), why, List.of());
        // A declared plugin is never handed a login; the secrets its own table names are its own.
        return fork(id, cp, true, prefix, spec, javaHome, onLabel, onDiagnostic, cancelled, peak, secrets);
    }

    /**
     * The variables a declared (third-party) plugin's fork gets, by name, and no other: what a JVM
     * and the tools it may start need to find themselves, the user's home and locale. Nothing of
     * jk's ({@code JK_*}), no token or login the shell holds.
     */
    static final List<String> DECLARED_ENV = List.of(
            "PATH",
            "HOME",
            "USER",
            "USERNAME",
            "LOGNAME",
            "LANG",
            "LC_ALL",
            "LC_CTYPE",
            "TZ",
            "TMPDIR",
            "TMP",
            "TEMP",
            "JAVA_HOME",
            "SYSTEMROOT",
            "WINDIR",
            "COMSPEC",
            "PATHEXT",
            "SYSTEMDRIVE");

    /**
     * A fork of plugin {@code id}'s worker on the classpath {@code cp}, never in this JVM; a {@code
     * declared} plugin's fork gets only {@link #DECLARED_ENV}, and never {@code logins}. jk's own
     * plugin reads the {@code logins} it is handed (by {@code id + "\n" + url}) from its standard
     * input, a pipe only this process and the fork hold, written and closed as the fork starts.
     */
    static Result fork(
            String id,
            List<Path> cp,
            boolean declared,
            String prefix,
            Path spec,
            String javaHome,
            @Nullable Consumer<String> onLabel,
            @Nullable Consumer<String> onDiagnostic,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak,
            Map<String, String[]> logins)
            throws IOException, InterruptedException {
        if (cp.isEmpty()) throw new IOException("plugin " + id + " has no classpath");
        if (declared && !logins.keySet().stream().allMatch(k -> k.startsWith(StepLogins.SECRET + "\n")))
            throw new IOException("plugin " + id + ": a declared plugin is not handed logins");
        List<String> cmd = new ArrayList<>();
        cmd.add(JdkFingerprint.java(Path.of(javaHome)).toString());
        cmd.add("-Xmx" + (Plugins.STEP_HEAP_BYTES >> 20) + "m");
        // The tools it forks share the step's lease with it: theirs is what its own JVM leaves.
        long tools = forkedToolMemory(peak == null ? 0 : peak.leased());
        if (tools > 0) cmd.add("-D" + ChildEnv.TOOL_MEMORY_PROPERTY + "=" + tools);
        cmd.add("-Xlog:disable");
        cmd.add("-Xlog:all=warning:stderr");
        // The worker's user.home (HOME, Rpc.homeFromEnvironment): a JVM would read the account's
        // from the password database, and with it a private HOME's ~/.m2 and git config would not be.
        cmd.add("-Duser.home=" + System.getProperty("user.home"));
        cmd.add(HostTemp.jvmFlag());
        if (!prefix.isBlank()) cmd.add("-Djk.plugin.prefix=" + prefix);
        // Where the logins come from, never what they are.
        if (!logins.isEmpty()) cmd.add("-D" + StepLogins.PROPERTY + "=" + StepLogins.STDIN);
        cmd.add("-cp");
        cmd.add(Classpaths.join(cp));
        cmd.add(mainClass(cp.getFirst()));
        cmd.add(spec.toAbsolutePath().toString());
        Path replies = HostTemp.file("plugin-replies", ".jsonl");
        cmd.add(1, "-D" + PluginProtocol.REPLIES + "=" + replies);
        try {
            return forked(
                    new ProcessBuilder(cmd),
                    replies,
                    declared,
                    new Lines(prefix, onLabel, onDiagnostic),
                    cancelled,
                    peak,
                    logins);
        } finally {
            Files.deleteIfExists(replies);
        }
    }

    /** The fork itself: {@code pb}'s command, its replies read from {@code replies}. */
    private static Result forked(
            ProcessBuilder pb,
            Path replies,
            boolean declared,
            Lines lines,
            BooleanSupplier cancelled,
            @Nullable ChildPeak peak,
            Map<String, String[]> logins)
            throws IOException, InterruptedException {
        pb.redirectErrorStream(true);
        pb.redirectInput(logins.isEmpty() ? ProcessBuilder.Redirect.from(nullFile()) : ProcessBuilder.Redirect.PIPE);
        if (declared) {
            Map<String, String> kept = ChildEnv.map();
            for (String name : DECLARED_ENV) {
                String v = ChildEnv.get(ProcessEnv.all(), name);
                if (v != null) kept.put(name, v);
            }
            ChildEnv.replace(pb, kept);
        }
        Process p = ChildEnv.start(pb);
        if (!logins.isEmpty()) {
            try (var in = p.getOutputStream()) {
                in.write(RepositoryLogins.stdin(logins).getBytes(StandardCharsets.UTF_8));
            } catch (IOException gone) {
                // The fork ended before it read them: its exit says why.
            }
        }
        if (peak != null) peak.watch(p);
        Future<?> watch = killWhenCancelled(p, cancelled);
        try (ResultsTail said = new ResultsTail(replies)) {
            said.startLines(lines::reply);
            try (BufferedReader r =
                    new BufferedReader(new InputStreamReader(p.getInputStream(), StandardCharsets.UTF_8))) {
                String line;
                while ((line = r.readLine()) != null) lines.printed(line);
            } finally {
                if (p.isAlive() && !p.waitFor(30, TimeUnit.SECONDS)) killTree(p);
                watch.cancel(true);
            }
            int exit = p.waitFor();
            said.end();
            String unread = said.unread();
            if (unread == null) return lines.result(exit, null);
            return lines.result(exit == 0 ? 1 : exit, "the plugin's replies: " + unread);
        }
    }

    /**
     * What a plugin's run says: its replies, labels and diagnostics going to their sinks as they
     * come, and the lines it prints, kept as a tail for a failure's message. A plugin run in this
     * JVM writes both to one stream of its own ({@link #accept}), a reply behind the prefix.
     */
    static final class Lines {
        private final String prefix;
        private final @Nullable Consumer<String> onLabel;
        private final @Nullable Consumer<String> onDiagnostic;
        private final List<String> replies = new ArrayList<>();
        private final Deque<String> tail = new ArrayDeque<>();
        private @Nullable String error;

        Lines(String prefix, @Nullable Consumer<String> onLabel, @Nullable Consumer<String> onDiagnostic) {
            this.prefix = prefix;
            this.onLabel = onLabel;
            this.onDiagnostic = onDiagnostic;
        }

        void accept(String line) {
            int at = prefix.isEmpty() ? -1 : line.indexOf(prefix);
            if (at < 0) printed(line);
            else reply(line.substring(at + prefix.length()));
        }

        /** A line of the plugin's own output. */
        synchronized void printed(String line) {
            if (tail.size() >= TAIL) tail.removeFirst();
            tail.addLast(line);
        }

        /** A protocol reply, one JSON object. */
        synchronized void reply(String json) {
            String t = String.valueOf(Jsonl.str(json, "t"));
            switch (t) {
                case "label" -> {
                    if (onLabel != null) onLabel.accept(String.valueOf(Jsonl.str(json, "text")));
                }
                case "error" -> error = Jsonl.str(json, "message");
                case "diagnostic" -> {
                    if (onDiagnostic != null) onDiagnostic.accept(json);
                    else replies.add(json);
                }
                default -> replies.add(json);
            }
        }

        /** How the run ended: {@code exit}, and {@code thrown} when the plugin threw rather than said. */
        synchronized Result result(int exit, @Nullable String thrown) {
            String why = error != null ? error : thrown;
            return new Result(exit, List.copyOf(replies), why, PickedUpOptions.drop(List.copyOf(tail)));
        }
    }

    /** How often a fork's watch asks whether its step was cancelled. */
    static final long CANCEL_POLL_MS = 100;

    /** A watch that kills {@code p} and its descendants once {@code cancelled} holds; it ends with {@code p}. */
    static Future<?> killWhenCancelled(Process p, BooleanSupplier cancelled) {
        return JkThreads.platform().submit(() -> {
            try {
                while (!p.waitFor(CANCEL_POLL_MS, TimeUnit.MILLISECONDS)) {
                    if (cancelled.getAsBoolean()) {
                        killTree(p);
                        return;
                    }
                }
            } catch (InterruptedException done) {
                // the fork's reader finished with it
            }
        });
    }

    /**
     * Kill {@code p} and every process below it (a plugin's own tool forks first): {@code p} before
     * them, so it never sees them end and exits as if it had finished (a shell that waits on its
     * children ends 0 when they are killed), and starts none after.
     */
    static void killTree(Process p) {
        List<ProcessHandle> below = p.descendants().toList();
        p.destroyForcibly();
        below.forEach(ProcessHandle::destroyForcibly);
    }

    private static File nullFile() {
        return new File(Os.isWindows() ? "NUL" : "/dev/null");
    }

    /** The jar's own {@code Main-Class} (jk's plugin host, {@code PluginMain}, for every first-party plugin). */
    static String mainClass(Path jar) throws IOException {
        try (JarFile j = new JarFile(jar.toFile())) {
            var m = j.getManifest();
            String main = m == null ? null : m.getMainAttributes().getValue("Main-Class");
            return main == null || main.isBlank() ? "cc.jumpkick.plugin.process.PluginMain" : main.strip();
        }
    }

    // ---- the worker op -------------------------------------------------------------------------

    /**
     * Runs one declared plugin step: the spec the plan wrote (op, config, project facts), then the
     * paths of this execution (the module, the step's scratch, the JDK, the classpaths, the tools,
     * the chained steps' and the siblings' directories), and the job's network policy; then the
     * plugin's fork on it. The step's scratch is the directory its declared outputs lie in.
     */
    static PackWorkerMain.Outcome step(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        HostSettle.settleBeforeForks();
        String id = J.str(spec, "plugin", "");
        String stepName = J.str(spec, "step", "");
        List<String> outputs = J.strs(spec, "outputs");
        if (outputs.isEmpty()) return failed(x, "plugin step " + stepName + " declares no output");
        Path first = x.output(Plugins.outputName(outputs.getFirst()));
        Path scratch = first;
        for (int i = 0; i < Path.of(outputs.getFirst()).getNameCount(); i++) scratch = scratch.getParent();
        for (String out : outputs) {
            Path dir = x.output(Plugins.outputName(out));
            PathUtil.deleteRecursively(dir);
            Files.createDirectories(dir);
        }
        Path moduleDir = Path.of(J.str(spec, "moduleDir", J.str(x.params, "cwd", ".")));
        // A check reads the member's compiled classes (SpotBugs analyses them); a generator, none.
        List<Path> classes = x.inputs("classes");
        SpecWriter w = new SpecWriter()
                .layout(classes.isEmpty() ? scratch.resolve(".classes") : classes.getFirst(), moduleDir, scratch)
                .javaHome(Path.of(J.str(spec, "javaHome", System.getProperty("java.home"))))
                .classpath(Unshipped.shipped(x.inputs("runtime-classpath"), spec), PluginProtocol.ROLE_RUNTIME)
                .classpath(x.inputs("compile-classpath"), PluginProtocol.ROLE_COMPILE)
                .offline(J.bool(x.params, "offline") || Resolutions.offlineByEnv());
        for (Map.Entry<String, Object> e : J.map(spec, "extras").entrySet()) {
            w.extra(e.getKey(), Path.of(String.valueOf(e.getValue())));
        }
        entries(w, x, spec);
        repositories(w, spec);
        chained(w, x, spec);
        for (Map.Entry<String, Object> e : J.map(spec, "siblingFiles").entrySet()) {
            @SuppressWarnings("unchecked")
            List<Object> dirs = (List<Object>) e.getValue();
            for (Object d : dirs) w.siblingFiles(e.getKey(), Path.of(String.valueOf(d)));
        }
        List<String> lines = new ArrayList<>(J.strs(spec, "head"));
        if (J.bool(spec, Plugins.SPEC_SCAN_MAIN)) {
            try {
                lines = withMain(lines, soleMain(classes.getFirst()));
            } catch (IOException none) {
                return failed(x, "plugin " + id + " step " + stepName + ": " + none.getMessage());
            }
        }
        lines.addAll(w.lines());
        // A declared plugin forks from jk's store, where its jar and SDK floor are named by their
        // bytes, and only while the user still trusts it (runDeclared: a revoke after the plan holds).
        List<Path> cp = new ArrayList<>();
        boolean declared = spec.get("declared") != null;
        Map<String, Object> d = J.map(spec, "declared");
        for (String f : J.strs(d, "classpath")) cp.add(Path.of(f));
        String trustKey = J.str(d, "trustKey", "");
        // The logins of the step's routed repositories, asked of jkd now, for this run alone; a
        // declared plugin is refused if one of them has a login, rather than run without it.
        RepositoryLogins.Handed handed;
        try {
            handed = RepositoryLogins.ask(x, spec, declared);
        } catch (RuntimeException e) {
            return failed(
                    x, "plugin " + id + " step " + stepName + ": the logins of its repositories: " + e.getMessage());
        }
        String refused = RepositoryLogins.refusal(id, stepName, declared, handed);
        if (refused != null) return failed(x, refused);
        StepSecrets secrets;
        try {
            secrets = StepSecrets.of(x, spec);
        } catch (IllegalStateException unset) {
            return failed(x, "plugin " + id + " step " + stepName + ": " + unset.getMessage());
        }
        Path specFile =
                Files.createTempFile(scratch.getParent() == null ? scratch : scratch.getParent(), ".step-", ".jsonl");
        Files.write(specFile, lines, StandardCharsets.UTF_8);
        Result r;
        // The step's findings go to its report (jkd reads it after the run and on a cache hit).
        Path report = x.optionalOutput(Plugins.DIAGNOSTICS);
        List<String> diags = new ArrayList<>();
        try (ChildPeak peak = new ChildPeak(true)) {
            Consumer<String> onLabel = label -> x.event("label", J.obj("text", secrets.mask(label)));
            Consumer<String> onDiag = said -> {
                String diag = secrets.mask(said);
                if (report == null) x.event("diagnostic", J.obj("diagnostic", diagnostic(diag)));
                else diags.add(MiniJson.write(diagnostic(diag)));
            };
            String prefix = J.str(spec, "prefix", "");
            String javaHome = System.getProperty("java.home");
            // A declared plugin always forks, on its stored classpath; only jk's own may run here.
            r = toolLadder(
                    x,
                    peak,
                    "plugin " + id + " step " + stepName,
                    () -> declared
                            ? runDeclared(
                                    id,
                                    cp,
                                    trustKey,
                                    prefix,
                                    specFile,
                                    javaHome,
                                    onLabel,
                                    onDiag,
                                    x::cancelled,
                                    peak,
                                    secrets.beside(Map.of()))
                            : run(
                                    id,
                                    prefix,
                                    specFile,
                                    javaHome,
                                    onLabel,
                                    onDiag,
                                    x::cancelled,
                                    peak,
                                    secrets.beside(handed.logins())));
            r = secrets.mask(r);
            // What the step's processes held together: jkd leases that for them next time.
            x.childPeak.set(peak.peakBytes());
        } finally {
            Files.deleteIfExists(specFile);
        }
        if (report != null) {
            if (r.error() != null || r.exit() != 0)
                diags.add(MiniJson.write(failure("plugin " + id + " step " + stepName + ": " + r.failure())));
            Files.createDirectories(report.getParent());
            Files.write(report, diags, StandardCharsets.UTF_8);
            if (r.error() != null || r.exit() != 0) return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        }
        if (r.error() != null || r.exit() != 0)
            return failed(x, "plugin " + id + " step " + stepName + ": " + r.failure());
        List<Object> outs = new ArrayList<>();
        for (String out : outputs) outs.add(J.obj("name", Plugins.outputName(out)));
        return new PackWorkerMain.Outcome("succeeded", 0, outs, 0);
    }

    /**
     * Why a declared plugin's step may not fork now, or null: the user no longer trusts {@code
     * trustKey}, or a file of its classpath is not the bytes jk's store names it by.
     */
    static @Nullable String declaredRefusal(String id, String trustKey, List<Path> cp) {
        try {
            String listProblem = null;
            TrustedPlugins list = null;
            try {
                list = JkdTrust.load();
            } catch (IOException e) {
                listProblem = e.getMessage();
            }
            if (trustKey.isBlank() || list == null || !list.isTrusted(trustKey)) {
                return "plugin " + id + " is not trusted to run build code on this machine; nothing of it ran."
                        + " Trust it first: jk trust plugin " + trustKey
                        + (listProblem == null ? "" : ". The trust list trusts nothing: " + listProblem);
            }
            if (cp.isEmpty()) return "plugin " + id + " has no classpath; not run";
            Cas cas = JkStores.storeCas();
            // A path pin is trusted by its jar's bytes: the jar that forks is that one.
            String jarKey = "sha256:" + cas.hashFromPath(cp.getFirst()).orElse("");
            if (trustKey.startsWith("sha256:") && !trustKey.equalsIgnoreCase(jarKey)) {
                return "plugin " + id + ": " + cp.getFirst() + " is not the jar trusted as " + trustKey + "; not run";
            }
            for (Path f : cp) {
                String named = cas.hashFromPath(f).orElse(null);
                if (named == null || !named.equals(Hashing.sha256Hex(f))) {
                    return "plugin " + id + ": " + f + " is not the file jk's store holds under its digest; not run";
                }
            }
            return null;
        } catch (IOException | RuntimeException e) {
            return "plugin " + id + ": " + e.getMessage() + "; not run";
        }
    }

    /**
     * The scratch of every step {@code spec} chains from ({@code step-output} lines): the directory
     * that step's first output lies in, found from the input of role {@code step:<name>}.
     */
    private static void chained(SpecWriter w, PackWorkerMain.Exec x, Map<String, Object> spec) {
        for (Map.Entry<String, Object> e : J.map(spec, "chained").entrySet()) {
            List<Path> outs = x.inputs("step:" + e.getKey());
            if (outs.isEmpty()) continue;
            @SuppressWarnings("unchecked")
            List<Object> names = (List<Object>) e.getValue();
            Path other = outs.getFirst();
            int depth = names.isEmpty()
                    ? 1
                    : Path.of(String.valueOf(names.getFirst())).getNameCount();
            for (int i = 0; i < depth; i++) other = other.getParent();
            w.stepOutput(e.getKey(), other);
        }
    }

    /**
     * The runtime entries the plan named ({@code entries}: each with its coordinate and file name),
     * at the paths their inputs of role {@link Plugins#ROLE_ENTRY} resolved to; without the jars
     * {@code spec} leaves out by their manifest ({@link Unshipped}).
     */
    private static void entries(SpecWriter w, PackWorkerMain.Exec x, Map<String, Object> spec) throws IOException {
        Map<String, Path> named = x.named(Plugins.ROLE_ENTRY);
        for (Map<String, Object> e : J.maps(spec, "entries")) {
            Path p = named.get(J.str(e, "name", ""));
            if (p == null || !Unshipped.ships(p, spec)) continue;
            String version = J.str(e, "version", "");
            String file = J.str(e, "file", p.getFileName().toString());
            boolean snapshot = version.endsWith("-SNAPSHOT");
            String group = J.str(e, "group", "");
            String artifact = J.str(e, "artifact", "");
            w.entry(new RuntimeEntry(
                    file, p, snapshot, null, group, artifact, version, J.bool(e, PROVIDED), J.bool(e, MEMBER)));
        }
    }

    /** The routed remote repositories the plan handed the step ({@link StepRoutes}), in resolve order. */
    static void repositories(SpecWriter w, Map<String, Object> spec) {
        for (Map<String, Object> r : J.maps(spec, "repositories")) {
            String proxy = J.str(r, "proxy");
            w.repository(RepositoryRoute.anonymous(J.str(r, "id", ""), URI.create(J.str(r, "url", "")))
                    .through(proxy == null || proxy.isBlank() ? null : URI.create(proxy))
                    .claiming(RepositoryRoute.parseClaims(J.str(r, "claims")))
                    .beside(RepositoryRoute.parseClaims(J.str(r, "blocked"))));
        }
    }

    /**
     * Runs a plugin's packager (jk's {@code package} op): the module's classes and its runtime
     * entries (each with the coordinate the plan gave it), the packager's tools, the artifact path;
     * the plugin writes the module's main artifact there.
     */
    static PackWorkerMain.Outcome packageArtifact(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        HostSettle.settleBeforeForks();
        String id = J.str(spec, "plugin", "");
        // The planner never hands a declared plugin the packager; were it to, nothing of it runs.
        if (spec.get("declared") != null)
            return failed(x, "plugin " + id + ": a declared plugin's packager is not run");
        String output = J.str(spec, OUTPUT, "jar");
        Path jar = x.output(output);
        Files.createDirectories(jar.getParent());
        Files.deleteIfExists(jar);
        List<Path> classes = x.inputs("classes");
        if (classes.isEmpty()) return failed(x, "plugin " + id + " packager: no classes input");
        Map<String, Object> gone = MainClass.missing(
                spec,
                PackagedTree.of(classes.getFirst()),
                List.copyOf(x.named(Plugins.ROLE_ENTRY).values()));
        if (gone != null) {
            x.event("diagnostic", J.obj("diagnostic", gone));
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        }
        Path moduleDir = Path.of(J.str(spec, "moduleDir", J.str(x.params, "cwd", ".")));
        Path scratch = Files.createTempDirectory(jar.getParent(), ".package-");
        try {
            SpecWriter w = new SpecWriter()
                    .layout(classes.getFirst(), moduleDir, scratch)
                    .javaHome(Path.of(J.str(spec, "javaHome", System.getProperty("java.home"))))
                    .artifact(jar)
                    .offline(J.bool(x.params, "offline") || Resolutions.offlineByEnv());
            entries(w, x, spec);
            for (Map.Entry<String, Object> e : J.map(spec, "extras").entrySet()) {
                w.extra(e.getKey(), Path.of(String.valueOf(e.getValue())));
            }
            Path web = Path.of(J.str(spec, WEBAPP, ""));
            if (!web.toString().isEmpty() && Files.isDirectory(web)) w.extra(WEBAPP, web);
            chained(w, x, spec);
            List<String> lines = new ArrayList<>(J.strs(spec, "head"));
            if (J.bool(spec, Plugins.SPEC_SCAN_MAIN)) {
                try {
                    lines = withMain(lines, soleMain(classes.getFirst()));
                } catch (MainClassScanner.NoMainFoundException e) {
                    if (!J.bool(spec, "mainOptional"))
                        return failed(x, "plugin " + id + " packager: " + e.getMessage());
                } catch (MainClassScanner.AmbiguousMainException e) {
                    return failed(x, "plugin " + id + " packager: " + e.getMessage());
                }
            }
            lines.addAll(w.lines());
            Path specFile = scratch.resolve("spec.jsonl");
            Files.write(specFile, lines, StandardCharsets.UTF_8);
            Result r;
            try (ChildPeak peak = new ChildPeak(true)) {
                r = toolLadder(
                        x,
                        peak,
                        "plugin " + id + " packager",
                        () -> run(
                                id,
                                J.str(spec, "prefix", ""),
                                specFile,
                                System.getProperty("java.home"),
                                label -> x.event("label", J.obj("text", label)),
                                diag -> x.event("diagnostic", J.obj("diagnostic", diagnostic(diag))),
                                x::cancelled,
                                peak));
                x.childPeak.set(peak.peakBytes());
            }
            if (r.error() != null || r.exit() != 0) {
                return failed(x, "plugin " + id + " packager: " + r.failure());
            }
        } finally {
            PathUtil.deleteRecursively(scratch);
        }
        if (!Files.isRegularFile(jar)) return failed(x, "plugin " + id + " packager wrote no " + jar.getFileName());
        List<Object> outs = J.list(J.obj("name", output));
        // What the packager lays beside the jar (Quarkus's application tree): each declared one
        // must be there, or the cached result would restore a jar whose Class-Path names nothing.
        for (String name : J.strs(spec, "besideJar")) {
            if (!Files.isDirectory(x.output(name))) {
                return failed(x, "plugin " + id + " packager wrote no " + name + "/ beside " + jar.getFileName());
            }
            outs.add(J.obj("name", name));
        }
        // And the files it writes there (the minified jar's rules and its map of names).
        for (String name : J.strs(spec, "besideFiles")) {
            Path file = x.output(name);
            if (!Files.isRegularFile(file)) {
                return failed(x, "plugin " + id + " packager wrote no " + file.getFileName());
            }
            outs.add(J.obj("name", name));
        }
        return new PackWorkerMain.Outcome("succeeded", 0, outs, 0);
    }

    /**
     * What a forked plugin worker's tools may hold of the step's lease {@code lease}: what its own
     * JVM ({@link Plugins#STEP_CHILD_BYTES}) leaves, and never less than that: a lease the size of
     * the worker alone still bounds its tool. 0 when the lease is unknown.
     */
    static long forkedToolMemory(long lease) {
        return lease <= 0 ? 0 : Math.max(lease - Plugins.STEP_CHILD_BYTES, Plugins.STEP_CHILD_BYTES);
    }

    /** One run of a plugin's step or packager. */
    interface Attempt {
        Result run() throws Exception;
    }

    /**
     * Runs {@code attempt} with the memory jkd leased the step's processes ({@code childBytes}, kept
     * on its {@code peak}) as the ceiling of a JVM tool it forks (R8, through the SDK's {@code ToolRun}). A run that failed
     * because such a tool ran out of its heap runs again on twice the memory, as the test JVMs climb
     * their heap ladder: at most {@link HeapLadder#MAX_RETRIES} times, each leased of jkd ({@code
     * worker/lease}), which remembers where it ended ({@code childCeilingBytes}); refused, the run
     * that ran out is the step's.
     */
    static Result toolLadder(PackWorkerMain.Exec x, ChildPeak peak, String who, Attempt attempt) throws Exception {
        long memory = J.num(x.params, "childBytes", 0);
        for (int climbed = 0; ; climbed++) {
            peak.lease(memory);
            Result r = attempt.run();
            if (memory <= 0
                    || (r.exit() == 0 && r.error() == null)
                    || x.cancelled()
                    || climbed >= HeapLadder.MAX_RETRIES
                    || !WorkerFate.mentionsHeap(r.failure())) {
                return r;
            }
            long next = memory * 2;
            String why = who + ": a tool it forked ran out of heap on " + HeapLadder.format(memory)
                    + " of memory, to run again on " + HeapLadder.format(next);
            Map<String, Object> granted;
            try {
                granted = x.rpc.call("worker/lease", J.obj("exec", x.exec, "bytes", next - memory, "why", why));
            } catch (RuntimeException unanswered) {
                granted = J.obj("granted", false);
            }
            if (!J.bool(granted, "granted")) return r;
            x.event(
                    "diagnostic",
                    J.obj("diagnostic", J.obj("severity", "info", "code", "java:tool-heap", "message", why)));
            x.childCeiling.set(next);
            memory = next;
        }
    }

    /**
     * A plugin's diagnostic reply ({@code PluginReply.diagnostic}: {@code sev}, {@code file},
     * {@code line}, {@code col}, {@code key}, {@code msg}) as the pack contract's diagnostic. A
     * plugin's notice is context, not a problem: info (an agent reads it; a person's terminal does
     * not show it). Anything else not an error is a warning.
     */
    static Map<String, Object> diagnostic(String json) {
        String file = Jsonl.str(json, "file");
        String sev = String.valueOf(Jsonl.str(json, "sev")).toLowerCase(Locale.ROOT);
        if (sev.equals("notice")) sev = "info";
        else if (!sev.equals("error") && !sev.equals("info")) sev = "warning";
        String key = Jsonl.str(json, "key");
        Map<String, Object> d = J.obj(
                "severity",
                sev,
                "message",
                String.valueOf(Jsonl.str(json, "msg")),
                "code",
                key == null || key.isBlank() ? null : key);
        if (file != null && !file.isBlank()) {
            int line = Jsonl.intValue(json, "line", 0);
            int col = Jsonl.intValue(json, "col", 0);
            d.put(
                    "location",
                    J.obj("file", file, "line", line > 0 ? line : null, "col", line > 0 && col > 0 ? col : null));
        }
        return d;
    }

    /** An error diagnostic of the step's own failure. */
    private static Map<String, Object> failure(String message) {
        return J.obj("severity", "error", "message", message);
    }

    /**
     * The one class under {@code classes} that declares a main method: a program's main class where
     * its manifest names none.
     *
     * @throws MainClassScanner.NoMainFoundException when none does, saying what to set
     * @throws MainClassScanner.AmbiguousMainException when several do, naming them
     */
    static String soleMain(Path classes) throws IOException {
        try {
            return MainClassScanner.scanUnique(classes);
        } catch (MainClassScanner.NoMainFoundException e) {
            throw new MainClassScanner.NoMainFoundException(
                    "no compiled class declares a main method; set [java.application] main = \"...\"");
        } catch (MainClassScanner.AmbiguousMainException e) {
            throw new MainClassScanner.AmbiguousMainException(
                    "several classes declare a main method (" + String.join(", ", e.candidates())
                            + "); set [java.application] main = \"...\"",
                    e.candidates());
        }
    }

    /** {@code head} with its project line naming {@code main} as the main class (a scanned one). */
    static List<String> withMain(List<String> head, String main) {
        List<String> out = new ArrayList<>(head.size());
        for (String line : head) {
            if ("project".equals(Jsonl.str(line, PluginProtocol.T)) && Jsonl.str(line, "mainClass") == null) {
                // SpecWriter.project leaves a blank main out: it goes last, as it would have been written.
                line = line.substring(0, line.lastIndexOf('}'))
                        + JsonFields.fields().string("mainClass", main).suffix()
                        + "}";
            }
            out.add(line);
        }
        return out;
    }

    static PackWorkerMain.Outcome failed(PackWorkerMain.Exec x, String message) {
        x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", message)));
        return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
    }
}
