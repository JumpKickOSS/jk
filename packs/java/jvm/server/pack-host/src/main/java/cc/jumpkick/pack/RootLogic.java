// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildLogicToml;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.BuildLogicScripts;
import cc.jumpkick.runtime.base.BuildLogicAnchor;
import cc.jumpkick.runtime.base.BuildLogicGroovyHost;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * The workspace root's build-logic stems ({@code .jk/scripts/after-build|guard.groovy|.kts}), run
 * as jk's engine runs them: {@code after-build} once per build of a workspace root with no sources
 * of its own, after every member has built; {@code guard} once per {@code jk test -g} or {@code jk
 * build -g}, at a workspace root or a standalone project, after the members' tests and jars. Each
 * is one action of the root's first member (the root itself when it is a member), with {@code
 * projectDir} the root, keyed on its own bytes, the root's manifest and lock and every member's
 * classes and jar (jk's whole-tree key), and after every member's actions. A stem the root's scope
 * does not take (after-build in a standalone project, either in a member below a root) is an
 * error, as under jk.
 */
final class RootLogic {

    private RootLogic() {}

    /** The root stems of the plan's members, grouped by their root, as actions added after {@code actions}. */
    static List<Object> plan(
            List<Quality.Planned> planned,
            List<Object> actions,
            Path workspaceRoot,
            boolean build,
            boolean guard,
            String code,
            List<Object> diags)
            throws IOException {
        Map<Path, List<Members.Member>> byRoot = new LinkedHashMap<>();
        for (Quality.Planned p : planned)
            byRoot.computeIfAbsent(root(p.m(), workspaceRoot), k -> new ArrayList<>())
                    .add(p.m());
        Map<String, List<Map<String, Object>>> byMember = new LinkedHashMap<>();
        for (Object o : actions) {
            @SuppressWarnings("unchecked")
            Map<String, Object> a = (Map<String, Object>) o;
            // What only another member's action asks for is not made for a stem to read.
            if (J.bool(a, "onDemand")) continue;
            byMember.computeIfAbsent(J.str(a, "member", ""), k -> new ArrayList<>())
                    .add(a);
        }
        List<Object> out = new ArrayList<>();
        for (Map.Entry<Path, List<Members.Member>> e : byRoot.entrySet()) {
            Path root = e.getKey();
            Members.Member owner = e.getValue().getFirst();
            boolean standalone = false;
            for (Members.Member m : e.getValue()) {
                Path dir = m.dir().toAbsolutePath().normalize();
                if (dir.equals(root)) {
                    owner = m;
                    standalone = true;
                } else {
                    misplaced(m, "a module", "before-compile, after-compile, after-resources or before-package", diags);
                }
            }
            List<BuildLogicScripts.ScriptTask> scripts = scripts(root, diags);
            List<Object> ins = new ArrayList<>();
            List<String> deps = new ArrayList<>();
            String toolchain = null;
            for (Members.Member m : e.getValue()) {
                for (Map<String, Object> a : byMember.getOrDefault(m.id(), List.of())) {
                    String id = J.str(a, "id", "");
                    deps.add(id);
                    if (m == owner && toolchain == null) toolchain = J.str(a, "toolchain");
                    String prefix = Planner.prefix(m);
                    if (id.equals(prefix + "java:compile"))
                        ins.add(J.obj("role", "built", "action", id, "output", "classes"));
                    if (id.equals(prefix + Planner.KIND_JAR))
                        ins.add(J.obj("role", "built", "action", id, "output", "jar"));
                }
            }
            ScriptEnv env = null;
            for (BuildLogicScripts.ScriptTask s : scripts) {
                if (!s.anchor().workspaceScoped()) continue;
                boolean after = s.anchor() == BuildLogicAnchor.AFTER_BUILD;
                if (after && standalone) {
                    diags.add(misplacedDiag(
                            root, s, "a standalone project", "a module stem, or guard for a check once per build"));
                    continue;
                }
                if (after ? !build : !guard) continue;
                if (env == null) env = env(owner, root);
                out.add(action(owner, root, workspaceRoot, s, ins, deps, toolchain, code, env));
            }
        }
        return out;
    }

    /**
     * The root a member's root stems live at: jkd's workspace root (the member's directory without
     * its id's segments, as {@link Planner#workspaceRoot}).
     */
    static Path root(Members.Member m, Path workspaceRoot) {
        if (workspaceRoot != null) return workspaceRoot.toAbsolutePath().normalize();
        Path dir = m.dir().toAbsolutePath().normalize();
        if (m.id().equals(".") || m.id().isEmpty()) return dir;
        for (String seg : m.id().split("/")) {
            if (dir.getParent() == null) break;
            dir = dir.getParent();
        }
        return dir;
    }

    /** Whether a Groovy root stem lives at {@code m}'s root: the member lists the script host's jars. */
    static boolean groovyAtRoot(Members.Member m) {
        for (BuildLogicScripts.ScriptTask s : scripts(root(m, null), new ArrayList<>())) {
            if (s.anchor().workspaceScoped() && s.kind() == BuildLogicScripts.ScriptKind.GROOVY) return true;
        }
        return false;
    }

    private static List<BuildLogicScripts.ScriptTask> scripts(Path dir, List<Object> diags) {
        List<BuildLogicScripts.ScriptTask> out = new ArrayList<>();
        try {
            for (Path d : BuildLogicToml.dirs(dir)) out.addAll(BuildLogicScripts.discover(d));
        } catch (IOException | RuntimeException e) {
            diags.add(J.obj(
                    "severity",
                    "error",
                    "code",
                    "java:build-logic",
                    "message",
                    "the build-logic scripts of " + dir + " could not be read: " + e.getMessage()));
        }
        return out;
    }

    /** An error for each root stem in a member below its root: jk refuses it there. */
    private static void misplaced(Members.Member m, String where, String use, List<Object> diags) {
        for (BuildLogicScripts.ScriptTask s : scripts(m.dir().toAbsolutePath().normalize(), diags)) {
            if (s.anchor().workspaceScoped()) diags.add(misplacedDiag(m.dir(), s, where, use));
        }
    }

    private static Map<String, Object> misplacedDiag(
            Path dir, BuildLogicScripts.ScriptTask s, String where, String use) {
        return J.obj(
                "severity",
                "error",
                "code",
                "java:build-logic",
                "message",
                "[java.build] " + s.file().getFileName() + " in " + dir + " is not a valid stem for " + where + "; use "
                        + use,
                "location",
                J.obj("file", s.file().toAbsolutePath().toString()));
    }

    /** A root script's environment: the root's own {@code [env]}, which no member hands on. */
    private static ScriptEnv env(Members.Member owner, Path root) throws IOException {
        JkBuild own = owner.dir().toAbsolutePath().normalize().equals(root)
                ? owner.build()
                : RootInheritance.shared(owner.id(), owner.dir());
        return ScriptEnv.of(own == null ? owner.build() : own, root);
    }

    private static Map<String, Object> action(
            Members.Member owner,
            Path root,
            Path workspaceRoot,
            BuildLogicScripts.ScriptTask s,
            List<Object> built,
            List<String> deps,
            String toolchain,
            String code,
            ScriptEnv env) {
        Path base = workspaceRoot != null ? workspaceRoot.toAbsolutePath().normalize() : root;
        List<Object> ins = new ArrayList<>();
        ins.add(J.obj("role", "script", "path", rel(base, s.file()), "base", "workspace"));
        // Globs, as a module stem's reads: the lock jkd writes during this build's plan is read too.
        String rootRel = rel(base, root);
        for (String f : List.of(ManifestNames.MANIFEST, ManifestNames.LOCK))
            ins.add(J.obj("role", "reads", "glob", rootRel.isEmpty() ? f : rootRel + "/" + f, "base", "workspace"));
        if (s.kind() == BuildLogicScripts.ScriptKind.GROOVY) {
            for (BuildLogicGroovyHost.PinnedJar jar : BuildLogicGroovyHost.PINNED_JARS) {
                ins.add(J.obj(
                        "role",
                        BuildLogic.ROLE_GROOVY,
                        "package",
                        "maven:" + jar.group() + ":" + jar.artifact(),
                        "version",
                        jar.version()));
            }
        }
        ins.addAll(built);
        Map<String, Object> spec = J.obj(
                "op",
                BuildLogic.OP,
                "script",
                s.file().toAbsolutePath().toString(),
                "kind",
                s.kind().name(),
                "moduleDir",
                root.toString());
        boolean after = s.anchor() == BuildLogicAnchor.AFTER_BUILD;
        Map<String, Object> a = J.obj(
                "id",
                Planner.prefix(owner) + "java:logic:root:" + s.name(),
                "member",
                owner.id(),
                "kind",
                BuildLogic.KIND,
                "label",
                s.name(),
                "stage",
                after ? "package" : "check",
                "inputs",
                ins,
                "outputs",
                J.list(J.obj("name", "out", "path", "logic/root-" + s.name(), "kind", "dir")),
                "deps",
                deps,
                "key",
                Planner.tookEnv(
                        Planner.key(
                                code,
                                "root-script",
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
                J.obj("childBytes", BuildLogic.CHILD_BYTES),
                "run",
                J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", spec)));
        env.apply(a, ins, spec);
        if (toolchain != null) a.put("toolchain", toolchain);
        if (s.always()) a.put("cacheable", false);
        return a;
    }

    private static String rel(Path base, Path p) {
        return base.relativize(p.toAbsolutePath().normalize()).toString().replace('\\', '/');
    }
}
