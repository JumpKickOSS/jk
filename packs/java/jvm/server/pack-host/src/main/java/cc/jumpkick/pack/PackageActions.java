// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.LibDir;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.runtime.PackagingKeys;
import cc.jumpkick.runtime.PlannerTails;
import java.io.IOException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * What a member packages from its main classes: the jar (jk's plain jar, or a build plugin's
 * packager in its place), the launch layout {@code jk run} starts, and {@code [java.application]}'s
 * fat jar and lib directory.
 */
final class PackageActions {

    private PackageActions() {}

    /** The member's jar, added to {@code out}. */
    static void jar(MemberActions a, Plugins.@Nullable Packaging packaging, List<Object> out) throws IOException {
        Members.Member m = a.m;
        List<Object> jarIns = new ArrayList<>();
        jarIns.add(J.obj("role", "classes", "action", a.classes, "output", "classes"));
        List<Object> jarOuts = new ArrayList<>();
        String ext = packaging == null ? "jar" : packaging.extension();
        jarOuts.add(J.obj("name", "jar", "path", m.name() + "-" + m.version() + "." + ext, "kind", "file"));
        if (packaging != null) {
            out.add(pluginJar(a, packaging, jarIns, jarOuts));
            return;
        }
        // A plugin's jar names the worker host every plugin runs under as its entry point, as jk's
        // packaging writes it (PluginModule.mainClass): its author declares none, and jk 0.60.0's jar
        // of the same sources is then byte for byte this one.
        String main = PluginModule.isWorker(m.dir()) ? PluginModule.WORKER_MAIN : Planner.mainClass(m);
        // [java.manifest]: the thin jar carries the attributes as jk's packaging wrote them
        // (the project's manifest on every jar).
        Map<String, Object> attrs = new LinkedHashMap<>(new TreeMap<>(a.b.manifest()));
        out.add(J.obj(
                "id",
                a.prefix + "java:jar",
                "member",
                m.id(),
                "kind",
                Planner.KIND_JAR,
                "label",
                "jar",
                "stage",
                "package",
                "inputs",
                jarIns,
                "outputs",
                jarOuts,
                "toolchain",
                a.toolchain,
                "key",
                jarKey(a, main, attrs),
                "run",
                worker(jarSpec(a, main, attrs))));
    }

    /** The worker's jar op: the main class, the attributes, and {@code [java.jar] exclude} when set. */
    private static Map<String, Object> jarSpec(MemberActions a, String main, Map<String, Object> attrs) {
        Map<String, Object> spec = J.obj("op", "jar", "mainClass", main.isEmpty() ? null : main, "attributes", attrs);
        List<String> exclude = a.b.build().jarExclude();
        if (!exclude.isEmpty()) spec.put("exclude", new ArrayList<Object>(exclude));
        return spec;
    }

    /** The plain jar's key: the main class, the attributes and {@code [java.jar] exclude} when set. */
    private static Map<String, Object> jarKey(MemberActions a, String main, Map<String, Object> attrs) {
        List<String> exclude = a.b.build().jarExclude();
        if (exclude.isEmpty()) return Planner.key(a.code, "main", main, "attributes", MiniJson.write(attrs));
        return Planner.key(
                a.code, "main", main, "attributes", MiniJson.write(attrs), "exclude", String.join("\n", exclude));
    }

    /**
     * A plugin packages the main artifact (Spring Boot's boot jar): jk's packager runs in place of
     * the plain jar, over the classes and the runtime entries.
     */
    private static Map<String, Object> pluginJar(
            MemberActions a, Plugins.Packaging packaging, List<Object> jarIns, List<Object> jarOuts) {
        jarIns.addAll(packaging.inputs());
        jarOuts.addAll(packaging.outputs());
        Map<String, Object> jarAction = J.obj(
                "id",
                a.prefix + "java:jar",
                "member",
                a.m.id(),
                "kind",
                Planner.KIND_JAR,
                "label",
                packaging.plugin() + " jar",
                "stage",
                "package",
                "inputs",
                jarIns,
                "outputs",
                jarOuts,
                "toolchain",
                a.toolchain,
                "key",
                Planner.tookEnv(Planner.key(a.code, "packager", packaging.key()), "packager", packaging.env()),
                "cost",
                J.obj("childBytes", Plugins.STEP_CHILD_BYTES),
                "run",
                packaging.run());
        if (a.want.program()
                && packaging.program()
                && (packaging.scansMain() || !Planner.mainClass(a.m).isEmpty())) {
            // The artifact is the whole program: jk run starts it with java -jar.
            List<Object> argv = Planner.launchArgv(a.b);
            argv.addAll(argv.indexOf("-jar"), packaging.runArgs());
            jarAction.put("program", J.obj("name", ".", "output", "jar", "argv", argv));
        }
        return jarAction;
    }

    /**
     * What runs the member as a program, added to {@code out}: the launch layout {@code jk run}
     * starts (unless a plugin's jar is the program), and the fat jar and lib directory {@code
     * [java.application]} asks for.
     */
    static void program(MemberActions a, Plugins.@Nullable Packaging packaging, List<Object> out) throws IOException {
        JkBuild.Application app = a.b.application();
        if (a.want.program() && !Planner.mainClass(a.m).isEmpty() && !(packaging != null && packaging.program())) {
            out.add(launch(a));
        }
        if (a.want.jar() && app != null && (app.assembly() || app.libDir() != null)) {
            List<Object> deps = a.seams.graph().runtimeDeps(a.m, a.r);
            if (app.assembly()) out.add(assemble(a, deps));
            if (app.libDir() != null) out.add(libDir(a, app.libDir(), deps));
        }
    }

    /**
     * jk run: the thin jar with every runtime jar laid out beside it, its manifest naming them and
     * the main class, started on the member's JDK.
     */
    private static Map<String, Object> launch(MemberActions a) throws IOException {
        Members.Member m = a.m;
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "jar", "action", a.prefix + "java:jar", "output", "jar"));
        ins.addAll(a.seams.graph().runtimeDeps(m, a.r));
        // The JVM modules a carried plugin asks for (JvmModules: JavaFX's): laid into modules/
        // beside lib/, the module path of the program's arguments.
        List<JvmModules.Use> modules = JvmModules.of(a.b, m.dir());
        List<Object> outs = new ArrayList<>(List.of(
                J.obj("name", "jar", "path", "launch/" + m.name() + ".jar", "kind", "file"),
                J.obj("name", "lib", "path", "launch/lib", "kind", "dir")));
        if (!modules.isEmpty())
            outs.add(J.obj("name", JvmModules.OUTPUT, "path", "launch/" + JvmModules.OUTPUT, "kind", "dir"));
        List<Object> argv = Planner.launchArgv(a.b);
        argv.addAll(argv.indexOf("-jar"), JvmModules.runArgs(modules));
        return J.obj(
                "id",
                a.prefix + "java:launch",
                "member",
                m.id(),
                "kind",
                Planner.KIND_JAR,
                "label",
                "launch",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                outs,
                "toolchain",
                a.jdk.toolchain(),
                "key",
                Planner.key(
                        a.code,
                        "main",
                        Planner.mainClass(m),
                        "dir",
                        "lib",
                        "jvmModules",
                        JvmModules.token(a.b, m.dir())),
                "run",
                worker(J.obj(
                        "op",
                        "lib-dir",
                        "mainClass",
                        Planner.mainClass(m),
                        "dir",
                        "lib",
                        JvmModules.SPEC,
                        JvmModules.spec(modules))),
                "program",
                J.obj("name", ".", "output", "jar", "argv", argv));
    }

    /** The fat jar: the main classes and every runtime jar, with jk's attributes and relocations. */
    private static Map<String, Object> assemble(MemberActions a, List<Object> deps) throws IOException {
        Members.Member m = a.m;
        JkBuild b = a.b;
        String main = Planner.mainClass(m);
        Map<String, String> attrs = new TreeMap<>(PlannerTails.assemblyAttributes(b));
        Map<String, String> relocate = PackagingKeys.relocate(b);
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "classes", "action", a.classes, "output", "classes"));
        ins.addAll(deps);
        return J.obj(
                "id",
                a.prefix + "java:assemble",
                "member",
                m.id(),
                "kind",
                Planner.KIND_JAR,
                "label",
                "assemble",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "jar", "path", m.name() + "-" + m.version() + "-all.jar", "kind", "file")),
                "toolchain",
                a.toolchain,
                "key",
                Planner.key(
                        a.code,
                        "main",
                        main,
                        "attributes",
                        MiniJson.write(new LinkedHashMap<String, Object>(attrs)),
                        "relocate",
                        MiniJson.write(new LinkedHashMap<String, Object>(relocate))),
                "run",
                worker(J.obj(
                        "op",
                        "assemble",
                        "mainClass",
                        main.isEmpty() ? null : main,
                        "attributes",
                        new LinkedHashMap<String, Object>(attrs),
                        "relocate",
                        new LinkedHashMap<String, Object>(relocate))));
    }

    /** {@code [java.application] lib-dir}: the thin jar and the runtime jars laid out beside it. */
    private static Map<String, Object> libDir(MemberActions a, LibDir libDir, List<Object> deps) {
        Members.Member m = a.m;
        String main = Planner.mainClass(m);
        String dirName = libDir.dir();
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "jar", "action", a.prefix + "java:jar", "output", "jar"));
        ins.addAll(Shipping.libDirDeps(deps, libDir));
        return J.obj(
                "id",
                a.prefix + "java:lib-dir",
                "member",
                m.id(),
                "kind",
                Planner.KIND_JAR,
                "label",
                "lib-dir",
                "stage",
                "package",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj("name", "jar", "path", m.name() + ".jar", "kind", "file"),
                        J.obj("name", "lib", "path", dirName, "kind", "dir")),
                "toolchain",
                a.toolchain,
                "key",
                Planner.key(
                        a.code,
                        "main",
                        main,
                        "dir",
                        dirName,
                        "exclude",
                        String.join(",", libDir.exclude()),
                        "unversioned",
                        libDir.versions() ? null : "true"),
                "run",
                worker(J.obj(
                        "op",
                        "lib-dir",
                        "mainClass",
                        main,
                        "dir",
                        dirName,
                        "unversioned",
                        libDir.versions() ? null : true)));
    }

    /** A run on the javac worker pool with {@code spec}. */
    private static Map<String, Object> worker(Map<String, Object> spec) {
        return J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", spec));
    }
}
