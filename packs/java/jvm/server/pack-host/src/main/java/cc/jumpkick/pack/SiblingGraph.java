// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.SnapshotQualifier;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.WorkspaceClasspath;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.runtime.PackagedClasses;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/**
 * How a member's actions reach its siblings' outputs: where jk's engine puts each member's outputs
 * mapped to the action outputs that stand for them, jk's {@code WorkspaceClasspath} closures over
 * those paths, and what a jk workspace member's jar carries from its siblings. The closures and the
 * jar extras are kept while the workspace's lock and manifests are as they were.
 */
final class SiblingGraph {

    private final Members members;

    SiblingGraph(Members members) {
        this.members = members;
    }

    /**
     * Where jk's engine puts each member's outputs (its {@code BuildLayout}), mapped to the action
     * output that stands for it here: jk's {@code WorkspaceClasspath} answers a member's sibling
     * closure as those paths.
     */
    Map<Path, Planner.SiblingOutput> outputs() {
        Map<Path, Planner.SiblingOutput> out = new HashMap<>();
        for (Members.Member s : members.all().values()) {
            if (!s.javaWorkspace()) continue;
            String pre = Planner.prefix(s);
            for (BuildLayout l : layouts(s)) {
                out.put(norm(l.classesDir()), new Planner.SiblingOutput(pre + "java:compile", "classes", true));
                out.put(
                        norm(l.testFixturesClassesDir()),
                        new Planner.SiblingOutput(pre + "java:compile-fixtures", "classes", true));
                out.put(
                        norm(l.testClassesDir()),
                        new Planner.SiblingOutput(pre + "java:compile-test", "test-classes", false));
                out.put(norm(l.mainJar()), new Planner.SiblingOutput(pre + "java:jar", "jar", false));
                if (s.build().assembly())
                    out.put(norm(l.assemblyJar()), new Planner.SiblingOutput(pre + "java:assemble", "jar", false));
            }
        }
        return out;
    }

    private static List<BuildLayout> layouts(Members.Member s) {
        List<BuildLayout> l = new ArrayList<>();
        l.add(BuildLayout.of(s.dir(), s.build()));
        if (s.javaRoot() != null) l.add(BuildLayout.of(s.javaRoot(), s.dir(), s.build()));
        return l;
    }

    static Path norm(Path p) {
        return p.toAbsolutePath().normalize();
    }

    /**
     * The sibling outputs a member's compile, test compile or test run reads, in jk's order: jk's
     * own {@code WorkspaceClasspath} closure over {@code scopes}, its classes trees ({@code jars}
     * false) or its jars and test outputs ({@code jars} true), each mapped to the sibling action's
     * output. A member outside a jk workspace takes its sibling edges from member/read.
     */
    List<Planner.SiblingOutput> siblings(
            Members.Member m, Set<Scope> scopes, boolean jars, Map<Path, Planner.SiblingOutput> outputs)
            throws IOException {
        return siblings(m, scopes, jars, false, outputs);
    }

    /**
     * As {@link #siblings(Members.Member, Set, boolean, Map)}; with {@code packaged} (and {@code
     * jars}) the siblings' jars themselves, not the classes trees that stand for them: what a test
     * module on the module path reads, since the module system takes a multi-release tree's
     * versioned descriptor, and a plain tree's name, only from a jar (gson's {@code
     * META-INF/versions/9/module-info.class}), as Maven's verify and Gradle hand tests the jars.
     */
    List<Planner.SiblingOutput> siblings(
            Members.Member m,
            Set<Scope> scopes,
            boolean jars,
            boolean packaged,
            Map<Path, Planner.SiblingOutput> outputs)
            throws IOException {
        List<Planner.SiblingOutput> out = new ArrayList<>();
        if (!m.javaWorkspace()) {
            // jkd's own workspaces: sibling edges from member/read, main edges for the compile,
            // main and test edges for the tests, none on a processor path.
            boolean test = scopes.contains(Scope.TEST);
            if (!test && !scopes.contains(Scope.MAIN)) return out;
            for (Members.Member s : members.closure(m.id(), test)) {
                if (jars && packaged)
                    out.add(new Planner.SiblingOutput(Planner.prefix(s) + Planner.KIND_JAR, "jar", false));
                // A test run reads the classes the sibling runs from (ClassesTransform); a compile, its own.
                else if (jars) out.add(new Planner.SiblingOutput(ClassesTransform.classesAction(s), "classes", false));
                else out.add(new Planner.SiblingOutput(Planner.prefix(s) + "java:compile", "classes", true));
            }
            // kind = "tests": the sibling's test classes too (MemberActions drops the edge to a
            // sibling that has no tests to compile).
            if (test) {
                for (String id : m.testOutputSiblings()) {
                    Members.Member s = members.all().get(id);
                    if (s != null)
                        out.add(new Planner.SiblingOutput(
                                Planner.prefix(s) + "java:compile-test", "test-classes", false));
                }
                // fixtures = true: the sibling's compiled test fixtures, as jk's WorkspaceClasspath
                // puts its fixtures directory on the test classpaths (MemberActions drops the edge to
                // a sibling with no fixtures to compile).
                for (String id : m.fixtureSiblings()) {
                    Members.Member s = members.all().get(id);
                    if (s != null)
                        out.add(new Planner.SiblingOutput(
                                Planner.prefix(s) + "java:compile-fixtures", "classes", false));
                }
            }
            return out;
        }
        WorkspaceClasspath.Result r = closure(m, scopes);
        for (Path p : jars ? r.siblingClosureJars() : r.siblingClosureClasses()) {
            Planner.SiblingOutput o = outputs.get(norm(p));
            if (o == null && members.frontEnd(p)) continue; // carried as static files, not on a classpath
            if (o == null) {
                throw new Rpc.Failure(
                        Rpc.REQUEST_FAILED,
                        m.name() + ": the sibling output " + p
                                + " belongs to no member jkd listed; build the workspace, not a part of it");
            }
            // A jar input of the test run stands for the sibling's classes: the same types, and
            // ready before the jar is written: the classes it runs from (ClassesTransform).
            if (jars && !packaged && o.output().equals("jar")) o = runClasses(o);
            if (!out.contains(o)) out.add(o);
        }
        return out;
    }

    /**
     * The classes a sibling's jar output {@code jar} stands for in a test run: those the sibling
     * runs from ({@link ClassesTransform#classesAction}), its compile's unless a plugin step
     * replaces them.
     */
    private Planner.SiblingOutput runClasses(Planner.SiblingOutput jar) {
        for (Members.Member s : members.all().values()) {
            if (jar.action().equals(Planner.prefix(s) + Planner.KIND_JAR))
                return new Planner.SiblingOutput(ClassesTransform.classesAction(s), "classes", false);
        }
        return new Planner.SiblingOutput(jar.action().replace(":java:jar", ":java:compile"), "classes", false);
    }

    /**
     * The runtime classpath jk packages, as dependency inputs: the lock's runtime rows, then the
     * siblings' jars (jk's {@code WorkspaceClasspath} closure in a jk workspace, else the
     * member's main sibling edges).
     */
    List<Object> runtimeDeps(Members.Member m, Resolutions.Resolved r, Map<Path, Planner.SiblingOutput> outputs)
            throws IOException {
        List<Object> deps = new ArrayList<>();
        Planner.addPackages(deps, r.runtime(), "dependency");
        if (!m.javaWorkspace()) {
            for (Members.Member s : members.closure(m.id(), false)) {
                deps.add(J.obj("role", "dependency", "action", Planner.prefix(s) + "java:jar", "output", "jar"));
            }
            return deps;
        }
        for (Path p : closure(m, WorkspaceClasspath.RUNTIME_SCOPES).siblingClosureJars()) {
            Planner.SiblingOutput o = outputs.get(norm(p));
            if (o == null && members.frontEnd(p)) continue; // carried as static files, not on a classpath
            if (o == null)
                throw new Rpc.Failure(
                        Rpc.REQUEST_FAILED, m.name() + ": the sibling jar " + p + " belongs to no member jkd listed");
            deps.add(J.obj("role", "dependency", "action", o.action(), "output", o.output()));
        }
        return deps;
    }

    /** A closure's key: the member, the scopes, and whether the request ships a release (its jars' names). */
    private record ClosureKey(String member, Set<Scope> scopes, boolean release) {}

    private record Closure(String fingerprint, WorkspaceClasspath.Result result) {}

    /** jk's sibling closures, kept while the workspace's manifests are as they were. */
    private final Map<ClosureKey, Closure> closures = new ConcurrentHashMap<>();

    private WorkspaceClasspath.Result closure(Members.Member m, Set<Scope> scopes) throws IOException {
        Path root = m.javaRoot();
        Path lock = root == null ? null : root.resolve(ManifestNames.LOCK);
        String fp = lock == null
                ? ""
                : JavaWorkspace.fingerprint(lock, members.all().values());
        ClosureKey k = new ClosureKey(m.id(), Set.copyOf(scopes), !SnapshotQualifier.active());
        Closure c = closures.get(k);
        if (c != null && !fp.isEmpty() && c.fingerprint().equals(fp)) return c.result();
        WorkspaceClasspath.Result r = WorkspaceClasspath.resolve(m.dir(), m.build(), scopes);
        closures.put(k, new Closure(fp, r));
        return r;
    }

    /** What a jk workspace member's jar action carries besides its classes: jk's POM, the vendored sibling classes. */
    record JarExtras(String pom, List<Path> contributes) {}

    private record JarMemo(String fingerprint, JarExtras extras) {}

    /**
     * {@link JarExtras} per member and kind of build (the POM names the version the request
     * ships), kept while the workspace's lock and manifests are as they were.
     */
    private final Map<String, JarMemo> jarMemos = new ConcurrentHashMap<>();

    JarExtras jarExtras(Members.Member m) throws IOException {
        Path root = m.javaRoot() == null ? m.dir() : m.javaRoot();
        String fp = JavaWorkspace.fingerprint(
                root.resolve(ManifestNames.LOCK), members.all().values());
        String key = m.id() + (SnapshotQualifier.active() ? "" : "\0release");
        JarMemo memo = jarMemos.get(key);
        if (memo != null && memo.fingerprint().equals(fp)) return memo.extras();
        JarExtras extras = new JarExtras(Planner.sidecarPom(m, members.shipped(m)), vendoredSiblings(m, root, fp));
        jarMemos.put(key, new JarMemo(fp, extras));
        return extras;
    }

    private record RootMemo(String fingerprint, JkBuild root, Map<Path, JkBuild> members) {}

    private volatile @Nullable RootMemo rootMemo;

    /**
     * The sibling classes jk vendors into a worker module's jar ({@code
     * PackagedClasses.workerCodecClassDirs}) over the members this host has read, so the siblings are
     * not parsed again for every worker; empty for a module that is no worker.
     */
    private List<Path> vendoredSiblings(Members.Member m, Path root, String fp) throws IOException {
        if (!PluginModule.isWorker(m.dir())) return List.of();
        RootMemo r = rootMemo;
        if (r == null || !r.fingerprint().equals(fp)) {
            JkBuild rootBuild = JkBuildParser.parse(ManifestPaths.manifestIn(root));
            Map<Path, JkBuild> byDir = new HashMap<>();
            for (Members.Member s : members.all().values()) {
                if (s.javaWorkspace()) byDir.put(norm(s.dir()), s.build());
            }
            Map<Path, JkBuild> ordered = new LinkedHashMap<>();
            for (Path dir : WorkspaceModules.memberDirs(root, rootBuild)) {
                JkBuild b = byDir.get(norm(dir));
                if (b != null) ordered.put(dir, b);
            }
            r = new RootMemo(fp, rootBuild, ordered);
            rootMemo = r;
        }
        return PackagedClasses.workerCodecClassDirs(m.build(), root, r.root(), r.members());
    }
}
