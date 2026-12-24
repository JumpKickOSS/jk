// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.Platform;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.ConditionalDependencies;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import cc.jumpkick.resolver.LockOrchestrator;
import cc.jumpkick.resolver.ResolveObserver;
import cc.jumpkick.runtime.LockPipeline;
import cc.jumpkick.runtime.RepoGroupBuilder;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * What one member's solve is handed besides its manifest and repositories, as jk's {@code
 * LockPipeline} hands it to the solver: the {@code [java.resolve]} policies (platform pins exact or
 * floors, unmapped fills mediated or exact, the repositories a dependency's POM names used or
 * ignored, the platforms the lock covers), the conditional dependencies of the plugins active in the member, and the compiler
 * versions the lock pins, which the injected stdlibs follow exactly (a floating {@code kotlin =
 * "2.4"} resolved to one release, a version below jk's floor raised to it, a platform's Kotlin
 * family moved to the compiler's). Each left at the solver's default was a lock that differed from
 * the Java jk's for the same manifest. In a jkd workspace the root's repositories and {@code
 * [java.resolve]} reach every member's solve, as the Java jk's one workspace solve read them.
 */
final class MemberSolve {

    private MemberSolve() {}

    /** The settings a member's solve reads from its manifest and its active plugins. */
    record Settings(
            PlatformPolicy platform,
            UnmappedPolicy unmapped,
            PomRepositoriesPolicy pomRepositories,
            List<Platform> lockPlatforms,
            List<ConditionalDependencies.Rule> conditional) {}

    /** {@code eff}'s settings, for the member in {@code dir}. */
    static Settings settings(JkBuild eff, Path dir) {
        return new Settings(
                eff.build().platformPolicy(),
                eff.build().unmappedPolicy(),
                eff.build().pomRepositories(),
                eff.build().lockPlatforms(),
                conditionalRules(eff, dir));
    }

    /**
     * Member {@code m}'s settings in its workspace: a {@code [java.resolve]} key the member does not
     * write is the root's, as the Java jk's workspace lock read the root's {@code [java.resolve]} for
     * every member.
     */
    static Settings settings(Members members, Members.Member m, JkBuild eff) {
        Settings own = settings(eff, m.dir());
        if (SourceDeps.ownId(m.id()).equals(".")) return own;
        Map<String, Object> mine = J.map(members.packTable(m.id()), "resolve");
        JkBuild root = members.root(m);
        return new Settings(
                mine.containsKey("platform") ? own.platform() : root.build().platformPolicy(),
                mine.containsKey("unmapped") ? own.unmapped() : root.build().unmappedPolicy(),
                mine.containsKey("pom-repositories")
                        ? own.pomRepositories()
                        : root.build().pomRepositories(),
                mine.containsKey("lock-platforms")
                        ? own.lockPlatforms()
                        : root.build().lockPlatforms(),
                own.conditional());
    }

    /**
     * {@code eff}, a manifest of {@code m}, with the repositories every request for the member is
     * asked of ({@link Resolutions#asks}): the workspace root's {@code [java.repositories]}, then the
     * member's own, then every other member's (by id), one per id ({@link
     * WorkspaceMerge#joinRepositories}). A project built from source ({@code @lib}) has a root of its
     * own: its repositories count too, after the workspace's.
     *
     * <p>A claim ranks by who makes it: the workspace root, then an included project's root, then a
     * member.
     */
    static JkBuild repositories(Members members, Members.Member m, JkBuild eff) {
        return repositories(members, m.id(), m.dir(), eff, true);
    }

    /**
     * As {@link #repositories(Members, Members.Member, JkBuild)} for the member {@code id} in {@code
     * dir}, which may still be being read; without {@code siblings}, whose reading may not be done
     * either, only the roots' repositories join its own.
     */
    static JkBuild repositories(Members members, String id, Path dir, JkBuild eff, boolean siblings) {
        TreeMap<String, Members.Member> others = new TreeMap<>(members.all());
        others.remove(id);
        boolean included = id.startsWith("@");
        JkBuild own = members.shared(id, dir);
        JkBuild workspace = included ? members.workspaceRoot(id) : own;
        Path ownRoot = RootInheritance.rootDir(id, dir);
        Path workspaceDir = included ? members.workspaceDir(id) : ownRoot;
        Map<Path, JkBuild> includes = new TreeMap<>();
        for (Members.Member o : others.values()) {
            if (!o.id().startsWith("@")) {
                if (workspace != null) continue;
                workspace = members.shared(o.id(), o.dir());
                workspaceDir = RootInheritance.rootDir(o.id(), o.dir());
            } else {
                Path root = RootInheritance.rootDir(o.id(), o.dir());
                if (!includes.containsKey(root)) includes.put(root, members.shared(o.id(), o.dir()));
            }
        }
        List<WorkspaceMerge.Declares> declaring = new ArrayList<>();
        declare(declaring, workspaceDir, workspace, 0);
        if (included) {
            includes.remove(ownRoot);
            declare(declaring, ownRoot, own, 1);
        }
        // A lone project, or a root as a member, claims as its root does.
        declare(declaring, dir, eff, !SourceDeps.ownId(id).equals(".") ? 2 : included ? 1 : 0);
        includes.forEach((at, root) -> declare(declaring, at, root, 1));
        if (siblings) others.values().forEach(o -> declare(declaring, o.dir(), o.build(), 2));
        if (declaring.isEmpty()) return eff;
        List<RepositorySpec> joined = WorkspaceMerge.joinRepositories(declaring);
        // The user's configuration joins them where they are asked (RepoGroupBuilder); a name it gives
        // another URL is refused here, where the manifest that declares the name is known.
        declaring.add(RepoGroupBuilder.userRepositories());
        WorkspaceMerge.joinRepositories(declaring);
        return eff.withRepositories(joined);
    }

    /** Adds the repositories of {@code build}, the manifest in {@code dir}, to {@code declaring}. */
    private static void declare(
            List<WorkspaceMerge.Declares> declaring, @Nullable Path dir, @Nullable JkBuild build, int rank) {
        if (build == null || dir == null || build.repositories().isEmpty()) return;
        declaring.add(WorkspaceMerge.Declares.of(String.valueOf(dir.resolve(ManifestNames.MANIFEST)), build, rank));
    }

    /**
     * The conditional dependencies the plugins active in the member declare (Quarkus's
     * extensions: quarkus-rest beside quarkus-kotlin brings quarkus-rest-kotlin), as the solve
     * follows them: without them a locked graph lacks what the extension's runtime needs, and the
     * application fails as it starts.
     */
    static List<ConditionalDependencies.Rule> conditionalRules(JkBuild build, Path dir) {
        List<ConditionalDependencies.Rule> out = new ArrayList<>();
        for (PluginDescriptor.ConditionalDependencies c : PluginContributions.conditionalDependencies(build, dir)) {
            out.add(new ConditionalDependencies.Rule(c.descriptor(), c.dependencies(), c.condition()));
        }
        return out;
    }

    /**
     * The compiler versions the lock pins for {@code eff}, resolved as jk lock resolves them
     * ({@link LockPipeline#toolVersions}): {@code pins}' (the lock a {@code lock}-mode solve keeps)
     * when it holds one, else the newest release the declared selector matches; a version below
     * jk's floor is the floor, and the note that says so is logged.
     */
    static LanguageRuntimeInject.ToolVersions tools(JkBuild eff, @Nullable Lockfile pins, RepoGroup repos) {
        ResolveObserver notes = new ResolveObserver() {
            @Override
            public void onTotal(int total) {}

            @Override
            public void onPackage(String module, String version) {}

            @Override
            public void onNote(String line) {
                Log.info("pack-host: " + line);
            }
        };
        return LockPipeline.toolVersions(eff, pins, repos, LockPipeline.Progress.SILENT, notes);
    }

    /** The solver for member {@code m}, over {@code repos}, with every setting jk lock gives it. */
    static LockOrchestrator orchestrator(
            RepoGroup repos,
            Members.Member m,
            WorkspaceMerge.Applied applied,
            Map<String, String> siblings,
            Settings s,
            LanguageRuntimeInject.ToolVersions tools) {
        return new LockOrchestrator(repos)
                .withProjectDir(m.dir())
                .withJdkLevel(m.release())
                .withCarriedFloors(applied.carried())
                .withSiblingModules(siblings)
                .withConditionalDependencies(s.conditional())
                .withPlatformPolicy(s.platform())
                .withUnmappedPolicy(s.unmapped())
                .withPomRepositories(s.pomRepositories())
                .withLockPlatforms(s.lockPlatforms())
                .withToolVersions(tools);
    }

    /** {@code lock} with the compiler pins it was solved for, as jk lock records them. */
    static Lockfile stamped(Lockfile lock, LanguageRuntimeInject.ToolVersions tools) {
        Lockfile out = lock;
        if (tools.kotlin() != null) out = out.withKotlin(tools.kotlin());
        if (tools.scala() != null) out = out.withScala(tools.scala());
        return out;
    }
}
