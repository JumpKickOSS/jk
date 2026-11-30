// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildLogicStems;
import cc.jumpkick.config.BuildLogicToml;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.ModuleLayoutPlugins;
import cc.jumpkick.repo.RepoGroup;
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
import java.util.function.Supplier;

/**
 * A module's build-logic stem scripts ({@code .jk/scripts/<stem>.groovy|.kts}, or {@code [build]
 * logic}), run as jk's engine runs them ({@code BuildLogicSupport}): each script one action, the
 * Groovy one in a JVM of its own ({@link BuildLogicGroovyHost}), the Kotlin one in jk's shared
 * script host ({@link BuildLogicKtsHost}), with the bindings {@code projectDir} and {@code outDir}.
 * A script declares no inputs, so it is keyed, as under jk, on everything it could read: the
 * module's source and resource roots, its manifest and lock, and its own bytes. What it writes to
 * {@code outDir} joins the compile: a {@code before-compile} script's as generated sources, an
 * {@code after-resources}, {@code after-compile} or {@code before-package} script's as files laid
 * below the classes (jk merged them into the classes before the jar). A script with the {@code jk:
 * always} pragma runs on every build ({@code cacheable: false}). The workspace-root stems ({@code
 * after-build}, {@code guard}) are not run here ({@link Unsupported#buildLogic}).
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

    /** A Groovy script's JVM, which jkd leases beside the javac worker's. */
    private static final long CHILD_BYTES = 768L << 20;

    /**
     * The module's scripts as actions, added to {@code out}, and what they write as compile inputs
     * (added to {@code compileInputs}); the Groovy jars fetched from {@code repos} when a Groovy
     * script runs, at plan time, as jk's engine fetches them before the script's first run. A
     * script that cannot run (its jars not to be had) is an error, returned: the member's build
     * would lack what it writes.
     */
    static List<String> plan(
            Members.Member m,
            String prefix,
            String code,
            String toolchain,
            Supplier<RepoGroup> repos,
            List<Object> compileInputs,
            List<Object> out)
            throws IOException {
        List<String> errors = new ArrayList<>();
        for (Path dir : BuildLogicToml.dirs(m.dir())) {
            String rel = m.dir()
                    .toAbsolutePath()
                    .normalize()
                    .relativize(dir.toAbsolutePath().normalize())
                    .toString()
                    .replace('\\', '/');
            for (BuildLogicScripts.ScriptTask s : BuildLogicScripts.discover(dir)) {
                if (s.anchor().workspaceScoped()) continue;
                if (s.kind() == BuildLogicScripts.ScriptKind.GROOVY) {
                    try {
                        BuildLogicGroovyHost.ensureJars(repos);
                    } catch (IOException | RuntimeException e) {
                        errors.add("[build] logic script " + rel + "/"
                                + s.file().getFileName()
                                + " cannot run: Groovy " + BuildLogicGroovyHost.GROOVY_VER + " could not be fetched ("
                                + e.getMessage() + ")");
                        continue;
                    }
                }
                String id = prefix + "java:logic:" + s.name();
                List<Object> ins = new ArrayList<>();
                ins.add(J.obj("role", ROLE_SCRIPT, "glob", rel + "/" + s.file().getFileName()));
                reads(m, ins);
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
                        Planner.key(
                                code,
                                "script",
                                s.kind().name(),
                                "groovy",
                                s.kind() == BuildLogicScripts.ScriptKind.GROOVY
                                        ? BuildLogicGroovyHost.GROOVY_VER
                                        : null),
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
                                                "op",
                                                OP,
                                                "script",
                                                s.file().toAbsolutePath().toString(),
                                                "kind",
                                                s.kind().name(),
                                                "moduleDir",
                                                m.dir().toString()))));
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
        return errors;
    }

    /**
     * What a script may read, by content: the module's source and resource roots (jk's {@code
     * fingerprintRoots}: the layout's, {@code extra-src}, fixtures) and its manifest and lock.
     */
    private static void reads(Members.Member m, List<Object> ins) throws IOException {
        Path dir = m.dir().toAbsolutePath().normalize();
        List<Path> roots;
        try {
            roots = ModuleLayoutPlugins.fingerprintRoots(m.dir(), false);
        } catch (IOException | RuntimeException e) {
            roots = List.of(dir.resolve("src"));
        }
        for (Path root : roots) {
            Path abs = root.toAbsolutePath().normalize();
            if (!abs.startsWith(dir) || abs.equals(dir)) continue;
            String rel = dir.relativize(abs).toString().replace('\\', '/');
            ins.add(J.obj("role", ROLE_READS, "glob", Files.isRegularFile(abs) ? rel : rel + "/**"));
        }
        for (String f : List.of(ManifestNames.MANIFEST, ManifestNames.LOCK)) {
            if (Files.isRegularFile(dir.resolve(f))) ins.add(J.obj("role", ROLE_READS, "glob", f));
        }
    }

    /** The op: the script run into the action's output, its lines as the step's output. */
    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Path outDir = x.output(OUTPUT);
        PathUtil.deleteRecursively(outDir);
        Files.createDirectories(outDir);
        Path script = Path.of(J.str(spec, "script", ""));
        Path moduleDir = Path.of(J.str(spec, "moduleDir", J.str(x.params, "cwd", ".")));
        String log;
        try {
            log = BuildLogicScripts.ScriptKind.KTS.name().equals(J.str(spec, "kind", ""))
                    ? BuildLogicKtsHost.evaluate(script, moduleDir, outDir, () -> false)
                    : BuildLogicGroovyHost.evaluate(script, moduleDir, outDir, () -> false, () -> {
                        throw new IllegalStateException("the Groovy jars were not fetched when the build was planned");
                    });
        } catch (Exception e) {
            String msg = e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage();
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    "error",
                                    "message",
                                    "[build] logic script " + script.getFileName() + " failed:\n" + msg,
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

    /** Whether {@code stem} (a script's base stem) is one this pack runs: a module's, not the root's. */
    static boolean runs(String stem) {
        return BuildLogicStems.MODULE.contains(stem);
    }
}
