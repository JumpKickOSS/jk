// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.JavaArgs;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.LibDir;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.runtime.PackagingKeys;
import cc.jumpkick.runtime.PlannerTails;
import java.io.IOException;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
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
        Map<String, Object> plain = plainJar(a, new ArrayList<>(jarIns), jarOuts, packaging == null);
        if (packaging == null) {
            out.add(plain);
            return;
        }
        out.add(pluginJar(a, packaging, jarIns, new ArrayList<>(jarOuts)));
        out.add(LibraryJar.beside(m, plain));
    }

    /** jk's own jar of the member's classes; {@code own} when it is what the member packages. */
    private static Map<String, Object> plainJar(MemberActions a, List<Object> jarIns, List<Object> jarOuts, boolean own)
            throws IOException {
        Members.Member m = a.m;
        // A plugin's jar names the worker host every plugin runs under as its entry point, as jk's
        // packaging writes it (PluginModule.mainClass): its author declares none, and jk 0.60.0's jar
        // of the same sources is then byte for byte this one.
        boolean worker = PluginModule.isWorker(m.dir());
        String main = worker ? PluginModule.WORKER_MAIN : Planner.mainClass(m);
        // [java.manifest]: the thin jar carries the attributes as jk's packaging wrote them
        // (the project's manifest on every jar).
        Map<String, Object> attrs = new LinkedHashMap<>(new TreeMap<>(a.b.manifest()));
        Map<String, Object> spec = jarSpec(a, main, attrs);
        if (own && !worker) MainClass.look(a, main, spec, jarIns);
        return J.obj(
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
                worker(spec));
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
                && !launchesClasses(a)
                && (packaging.scansMain() || !Planner.mainClass(a.m).isEmpty())) {
            // The artifact is the whole program: jk run starts it with java -jar.
            List<Object> argv = Planner.launchArgv(a.b);
            argv.addAll(argv.indexOf("-jar"), packaging.runArgs());
            jarAction.put("program", Planner.program(argv, null));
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
        if (a.want.program()) {
            // jkd's client starts the program, with a path under the member's directory: what java
            // cannot read of it is said here, where a JVM the pack starts says it at its start.
            String why = JavaArgs.unreadable(a.m.dir().toString());
            if (why != null) {
                a.diags.add(a.diagnostic("error", "java:run", why));
                return;
            }
        }
        if (a.want.program() && !Planner.mainClass(a.m).isEmpty() && !(packaging != null && packaging.program())) {
            out.add(launch(a, null));
        } else if (a.want.program() && packaging != null && packaging.program() && develops(a)) {
            if (launchesClasses(a)) out.add(launch(a, packaging));
            else
                a.diags.add(
                        a.diagnostic("warning", "java:dev-dependencies", a.m.name() + ": " + notLaunched(packaging)));
        }
        if (a.want.jar() && app != null && (app.assembly() || app.libDir() != null)) {
            List<Object> deps = a.seams.graph().runtimeDeps(a.m, a.r, a.r.runtime());
            if (app.assembly()) out.add(assemble(a, deps));
            if (app.libDir() != null) out.add(libDir(a, app.libDir(), deps));
        }
    }

    /** Whether the member runs with packages or members that it does not ship: development ones, or optional ones. */
    private static boolean develops(MemberActions a) {
        Members members = a.seams.members();
        Unshipped unshipped = Unshipped.of(a.b, a.m.dir(), a.r.lock());
        return !a.r.launched().equals(a.r.runtime())
                || !members.closure(a.m.id(), unshipped.launches())
                        .equals(members.closure(a.m.id(), unshipped.ships()));
    }

    /**
     * Whether {@code jk run} starts the member's classes and not the program its packager writes:
     * a boot jar is what ships, and holds no development dependency.
     */
    private static boolean launchesClasses(MemberActions a) {
        return develops(a) && PluginShapes.nestsClasses(a.b, a.m.dir());
    }

    private static String notLaunched(Plugins.Packaging packaging) {
        return "jk run and jk dev start the program " + packaging.plugin() + " packages, which holds nothing of"
                + " [java.dev-dependencies] or [java.test-dev-dependencies]: they are on no class path of it";
    }

    /**
     * jk run: the thin jar with every runtime jar laid out beside it, its manifest naming them and
     * the main class, started on the member's JDK. The development scopes' jars are among them.
     * With {@code packaging} the member's jar is a program of its own shape: the classes are taken
     * in its place, their main class found where none is declared.
     */
    private static Map<String, Object> launch(MemberActions a, Plugins.@Nullable Packaging packaging)
            throws IOException {
        String attrs = packaging == null ? null : MiniJson.write(new LinkedHashMap<>(new TreeMap<>(a.b.manifest())));
        Members.Member m = a.m;
        List<Object> ins = new ArrayList<>();
        if (packaging == null) ins.add(J.obj("role", "jar", "action", a.prefix + "java:jar", "output", "jar"));
        else ins.add(J.obj("role", "classes", "action", a.classes, "output", "classes"));
        ins.addAll(a.seams.graph().launchedDeps(m, a.r));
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
        if (packaging != null) argv.addAll(argv.indexOf("-jar"), packaging.runArgs());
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
                        "attributes",
                        attrs,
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
                        "attributes",
                        packaging == null ? null : new LinkedHashMap<>(new TreeMap<>(a.b.manifest())),
                        JvmModules.SPEC,
                        JvmModules.spec(modules))),
                "program",
                Planner.program(argv, notThere(a.b, a.r)));
    }

    /** The columns a program's hint has. */
    private static final int HINT = 70;

    /**
     * That what the member declares provided is not where its program runs, in the client's one line
     * for a program that failed; null when there is none. An optional entry is for the compiler alone.
     */
    static @Nullable String notThere(JkBuild b, Resolutions.Resolved r) {
        Set<String> there = new HashSet<>();
        for (Resolutions.Pkg k : r.launched()) there.add(k.id());
        List<String> names = new ArrayList<>();
        for (Dependency d : b.dependencies().of(Scope.PROVIDED)) {
            if (!d.optional() && !d.isWorkspace() && !there.contains("maven:" + d.module())) names.add(d.library());
        }
        if (names.isEmpty()) return null;
        String said = "provided, so not on its class path: ";
        String more = names.size() == 1 ? "" : " and " + (names.size() - 1) + " more";
        String all = said + String.join(", ", names);
        String first = said + names.getFirst() + more;
        if (all.length() <= HINT) return all;
        return first.length() <= HINT
                ? first
                : "what is provided is not on its class path (" + names.size() + " entries)";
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
