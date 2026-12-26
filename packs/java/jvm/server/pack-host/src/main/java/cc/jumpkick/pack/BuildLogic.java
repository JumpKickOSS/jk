// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildLogicToml;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.ModuleLayoutPlugins;
import cc.jumpkick.runtime.BuildLogicScripts;
import cc.jumpkick.runtime.base.BuildLogicAnchor;
import cc.jumpkick.runtime.base.BuildLogicGroovyHost;
import cc.jumpkick.runtime.base.BuildLogicKtsHost;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;

/**
 * A module's build-logic stem scripts ({@code .jk/scripts/<stem>.groovy|.kts}, or {@code [java.build]
 * logic}), run as jk's engine runs them: each script one action, the
 * Groovy one in a JVM of its own ({@link BuildLogicGroovyHost}), the Kotlin one in jk's shared
 * script host ({@link BuildLogicKtsHost}), with the bindings {@code projectDir} and {@code outDir}.
 * A script declares no inputs, so it is keyed, as under jk, on everything it could read: the
 * module's source and resource roots, its manifest and lock, its environment ({@link ScriptEnv}) and
 * its own bytes. What it writes to
 * {@code outDir} joins the compile: a {@code before-compile} script's as generated sources, an
 * {@code after-resources}, {@code after-compile} or {@code before-package} script's as files laid
 * below the classes (jk merged them into the classes before the jar). A script with the {@code jk:
 * always} pragma runs on every build ({@code cacheable: false}). The workspace-root stems ({@code
 * after-build}, {@code guard}) are {@link RootLogic}'s.
 */
final class BuildLogic {

    private BuildLogic() {}

    static final String KIND = "java:build-logic";

    static final String OP = "logic-script";

    /** The input role of the script itself. */
    private static final String ROLE_SCRIPT = "script";

    /** The input role of what the script may read. */
    private static final String ROLE_READS = "reads";

    /** The action's output: the script's {@code outDir}. */
    private static final String OUTPUT = "out";

    /** The input role of the Groovy script host's jars (fetched by jkd against their pins). */
    static final String ROLE_GROOVY = "groovy";

    /** A Groovy script's JVM, which jkd leases beside the javac worker's. */
    static final long CHILD_BYTES = 768L << 20;

    /**
     * The module's scripts as actions, added to {@code out}, and what they write as compile inputs
     * (added to {@code compileInputs}). A Groovy script's host jars are its action's package
     * inputs ({@link #hostJars}, listed by the member's resolution), which jkd fetches against
     * their pins when the action runs; nothing is fetched while planning.
     */
    static void plan(
            Members.Member m,
            String prefix,
            String code,
            String toolchain,
            Planner.Picked picked,
            List<Object> compileInputs,
            List<Object> out)
            throws IOException {
        ScriptEnv env = null;
        for (Path dir : BuildLogicToml.dirs(m.dir())) {
            String rel = m.dir()
                    .toAbsolutePath()
                    .normalize()
                    .relativize(dir.toAbsolutePath().normalize())
                    .toString()
                    .replace('\\', '/');
            for (BuildLogicScripts.ScriptTask s : BuildLogicScripts.discover(dir)) {
                if (s.anchor().workspaceScoped()) continue;
                String id = prefix + "java:logic:" + s.name();
                List<Object> ins = new ArrayList<>();
                ins.add(J.obj("role", ROLE_SCRIPT, "glob", rel + "/" + s.file().getFileName()));
                // The Groovy script host: its pinned jars as packages jkd fetches (once, into its
                // store, under its fetch and offline rules), never a fetch while planning.
                if (s.kind() == BuildLogicScripts.ScriptKind.GROOVY) {
                    for (BuildLogicGroovyHost.PinnedJar jar : BuildLogicGroovyHost.PINNED_JARS) {
                        ins.add(J.obj(
                                "role",
                                ROLE_GROOVY,
                                "package",
                                "maven:" + jar.group() + ":" + jar.artifact(),
                                "version",
                                jar.version()));
                    }
                }
                reads(m, picked, ins);
                if (env == null) env = ScriptEnv.of(m.build(), m.dir());
                Map<String, Object> spec = J.obj(
                        "op",
                        OP,
                        "script",
                        s.file().toAbsolutePath().toString(),
                        "kind",
                        s.kind().name(),
                        "moduleDir",
                        m.dir().toString());
                Map<String, Object> a = J.obj(
                        "id",
                        id,
                        "member",
                        m.id(),
                        "kind",
                        KIND,
                        "label",
                        s.name(),
                        "stage",
                        s.anchor() == BuildLogicAnchor.BEFORE_COMPILE ? "generate" : "compile",
                        "inputs",
                        ins,
                        "outputs",
                        J.list(J.obj("name", OUTPUT, "path", "logic/" + s.name(), "kind", "dir")),
                        "toolchain",
                        toolchain,
                        "key",
                        Planner.tookEnv(
                                Planner.key(
                                        code,
                                        "script",
                                        s.kind().name(),
                                        "groovy",
                                        s.kind() == BuildLogicScripts.ScriptKind.GROOVY
                                                ? BuildLogicGroovyHost.GROOVY_VER
                                                : null,
                                        "env",
                                        env.token()),
                                "env",
                                env.taken()),
                        "cost",
                        J.obj("childBytes", CHILD_BYTES),
                        "run",
                        J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", spec)));
                env.apply(a, ins, spec);
                if (s.always()) a.put("cacheable", false);
                out.add(a);
                compileInputs.add(J.obj(
                        "role",
                        s.anchor() == BuildLogicAnchor.BEFORE_COMPILE
                                ? Plugins.ROLE_GENERATED_SOURCES
                                : Plugins.ROLE_GENERATED_RESOURCES,
                        "action",
                        id,
                        "output",
                        OUTPUT));
            }
        }
    }

    /**
     * What a script may read, by content: the module's source and resource roots (jk's {@code
     * fingerprintRoots}: the layout's, {@code extra-src}, fixtures) and its manifest and lock. As
     * globs, whether they are there or not and a file or a directory: what is there is judged when
     * the script runs, so nothing of it is the plan's to go stale. Which directories are suites, in
     * the simple layout, is.
     */
    private static void reads(Members.Member m, Planner.Picked picked, List<Object> ins) throws IOException {
        Path dir = m.dir().toAbsolutePath().normalize();
        List<Path> roots;
        try {
            picked.suiteRoots(m, s -> List.of());
            roots = ModuleLayoutPlugins.fingerprintRoots(m.dir());
        } catch (IOException | RuntimeException e) {
            roots = List.of(dir.resolve("src"));
        }
        for (Path root : roots) {
            Path abs = root.toAbsolutePath().normalize();
            if (!abs.startsWith(dir) || abs.equals(dir)) continue;
            String rel = dir.relativize(abs).toString().replace('\\', '/');
            ins.add(J.obj("role", ROLE_READS, "glob", rel + "/**"));
        }
        for (String f : List.of(ManifestNames.MANIFEST, ManifestNames.LOCK)) {
            ins.add(J.obj("role", ROLE_READS, "glob", f));
        }
    }

    /** The op: the script run into the action's output, its lines as the step's output. */
    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Path outDir = x.output(OUTPUT);
        PathUtil.deleteRecursively(outDir);
        Files.createDirectories(outDir);
        Path script = Path.of(J.str(spec, "script", ""));
        Path moduleDir = Path.of(J.str(spec, "moduleDir", J.str(x.params, "cwd", ".")));
        Map<String, String> env = ScriptEnv.of(x, spec);
        String log;
        try {
            log = BuildLogicScripts.ScriptKind.KTS.name().equals(J.str(spec, "kind", ""))
                    ? BuildLogicKtsHost.evaluate(
                            script,
                            moduleDir,
                            outDir,
                            env,
                            x::cancelled,
                            waits -> x.event("label", J.obj("text", waits)))
                    : BuildLogicGroovyHost.evaluate(script, moduleDir, outDir, env, x::cancelled, groovyJars(x));
        } catch (Exception e) {
            // The job's cancel ended the script: that is no failure of the script's to report.
            if (x.cancelled()) return new PackWorkerMain.Outcome("cancelled", 130, List.of(), 0);
            String msg = e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage();
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    "error",
                                    "message",
                                    "[java.build] logic script " + script.getFileName() + " failed:\n" + msg,
                                    "location",
                                    J.obj("file", script.toString()))));
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        }
        if (log != null && !log.isBlank()) {
            for (String line : log.stripTrailing().split("\\R", -1)) {
                x.event("output", J.obj("stream", "stdout", "line", line));
            }
        }
        return new PackWorkerMain.Outcome("succeeded", 0, J.list(J.obj("name", OUTPUT)), 0);
    }

    /**
     * The Groovy host's jars as jkd laid them down, in the pins' order (the child's classpath);
     * each was fetched against its pin, so a missing one is a plan that did not ask for it.
     */
    private static Path[] groovyJars(PackWorkerMain.Exec x) {
        List<Path> given = x.inputs(ROLE_GROOVY);
        List<Path> out = new ArrayList<>();
        for (BuildLogicGroovyHost.PinnedJar jar : BuildLogicGroovyHost.PINNED_JARS) {
            Path found = null;
            for (Path p : given) {
                if (p.getFileName().toString().equals(jar.fileName())) found = p;
            }
            if (found == null) {
                throw new IllegalStateException(
                        "the Groovy script host's " + jar.fileName() + " is not among the action's inputs " + given);
            }
            out.add(found);
        }
        return out.toArray(Path[]::new);
    }

    /**
     * The Groovy script host's pinned jars when a module stem script of {@code m}, or a root stem
     * at its root, is Groovy (the packages its resolution lists for jkd to fetch), else none.
     */
    /**
     * The build-logic directories a plan or a resolution of the members {@code ids} reads, each member's and its
     * root's, present or not, for jkd's plan cache ({@code PlanReads.dirs}): a script added,
     * removed or edited there (which scripts run, whether one runs always, whether the Groovy host's
     * jars are listed) makes a kept answer stale. The descriptor's {@code planCache} names the
     * default {@code .jk/scripts}; these add a {@code [java.build] logic} directory and a jk workspace
     * root that is not jkd's.
     */
    static List<Object> readDirs(Members members, Iterable<String> ids, Path workspaceRoot) {
        Set<String> out = new TreeSet<>();
        for (String id : ids) {
            Members.Member m = members.get(id);
            if (m == null) continue;
            BuildLogicToml.watched(m.dir()).ifPresent(d -> out.add(d.toString()));
            BuildLogicToml.watched(RootLogic.root(m, workspaceRoot)).ifPresent(d -> out.add(d.toString()));
        }
        return new ArrayList<>(out);
    }

    static List<BuildLogicGroovyHost.PinnedJar> hostJars(Members.Member m) {
        if (RootLogic.groovyAtRoot(m)) return BuildLogicGroovyHost.PINNED_JARS;
        try {
            for (Path dir : BuildLogicToml.dirs(m.dir())) {
                for (BuildLogicScripts.ScriptTask s : BuildLogicScripts.discover(dir)) {
                    if (!s.anchor().workspaceScoped() && s.kind() == BuildLogicScripts.ScriptKind.GROOVY)
                        return BuildLogicGroovyHost.PINNED_JARS;
                }
            }
        } catch (IOException | RuntimeException e) {
            return List.of();
        }
        return List.of();
    }
}
