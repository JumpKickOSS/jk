// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SnapshotQualifier;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.FixtureRoots;
import cc.jumpkick.layout.SourceFilter;
import cc.jumpkick.layout.SourceLayout;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.MemberPaths;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.ReleaseSources;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.run.SourceLocation;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.EnumMap;
import java.util.EnumSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * member/read through jk's own manifest model, adapted to jkd's workspace. jkd owns the workspace
 * (its root's {@code [workspace] members}) and the core keys ({@code name}, {@code version},
 * {@code description}); this pack owns the {@code [java]} table. Each member's own {@code jk.toml}
 * is read with {@link JkBuildParser#parseMember}
 * (never through jk's own workspace locator, whose root format is not jkd's), with the core fields
 * jkd sent and the keys the member inherits from the workspace root's {@code [java]} table
 * ({@code group}, {@code version}, the {@code kotlin}, {@code groovy} and {@code scala} versions) written in front of it;
 * the root's profiles, suites, {@code [publish]}, image registry and env scope are merged in after
 * ({@link RootInheritance}).
 *
 * <p>A dependency written {@code lib.workspace = true} whose key names a sibling (by the member
 * names jkd lists in {@code workspace}) is a member edge: its id goes in {@code dependsOn}, and
 * the sibling's classes and its non-optional dependencies reach this member as jk's workspaces
 * define (see {@link Resolutions} and {@link Planner}).
 */
final class Members {

    /**
     * The scopes of the class paths a member's own code is compiled and run with, what it ships and
     * what {@code jk run} starts: every one but its tests'.
     */
    static final Set<Scope> OWN = union(ClasspathResolver.COMPILE_MAIN, ClasspathResolver.RUN);

    /** The scopes of every class path of a member. */
    static final Set<Scope> EVERY = union(OWN, ClasspathResolver.TEST);

    private static Set<Scope> union(Set<Scope> a, Set<Scope> b) {
        Set<Scope> out = EnumSet.copyOf(a);
        out.addAll(b);
        return Collections.unmodifiableSet(out);
    }

    /** A member's edge onto member {@code id}, as its table says it. */
    record Sibling(String id, Dependency declared) {}

    /**
     * A member as read: its manifest model, directory, and the siblings it depends on, by the scope
     * that names them ({@code siblings}). A class path is a set of scopes, so whoever builds one says
     * which it wants ({@link #closure}): a provided sibling is where the member compiles and not
     * where it runs, a runtime one the reverse, a development one only where {@code jk run} starts it.
     * Those of {@link Scope#PROCESSOR} and {@link Scope#TEST_PROCESSOR} run as annotation processors
     * and are on no class path. {@code assetSiblings} are members of another pack (a Node front end)
     * whose static files the member carries under {@code static/}: a workspace dependency on one, or
     * {@code [java.node] dir}.
     */
    record Member(
            String id,
            Path dir,
            JkBuild build,
            boolean simpleLayout,
            String name,
            String declaredVersion,
            Map<Scope, List<Sibling>> siblings,
            List<String> assetSiblings,
            List<String> testOutputSiblings,
            List<String> fixtureSiblings,
            @Nullable String rootGroup) {

        /** The siblings the member's tables of {@code scopes} name, each once, in scope order. */
        List<String> siblings(Set<Scope> scopes) {
            Set<String> out = new LinkedHashSet<>();
            siblings.forEach((scope, ids) -> {
                if (scopes.contains(scope)) for (Sibling s : ids) out.add(s.id());
            });
            return List.copyOf(out);
        }

        /** The members that run as processors in the main compile, or in the tests' ({@link ProcessorTables}). */
        List<String> processorSiblings(boolean tests) {
            if (!tests) return siblings(Set.of(Scope.PROCESSOR));
            return siblings(
                    build.dependencies().testProcessorsInherit() ? LockView.PROCESSOR : Set.of(Scope.TEST_PROCESSOR));
        }

        /** Every member it is built after, but for a front end: each edge, whatever class path it is on. */
        List<String> dependsOn() {
            return siblings(siblings.keySet());
        }

        Project project() {
            return build.project();
        }

        /**
         * The version every output of the member is named and stamped with: the declared one in
         * a release build, else the declared one plus {@code -SNAPSHOT} (not doubled), as the
         * request planning it says ({@link SnapshotQualifier}, bound by {@link Rpc#scoped}). Its
         * jars, POM, war, bundles, plugin zip and image tag, and every sibling's edge onto it, carry
         * this; the lock and member/read keep {@link #declaredVersion}.
         */
        String version() {
            return SnapshotQualifier.version(declaredVersion);
        }

        /** This member with {@code b} as its model, everything else as read. */
        Member withBuild(JkBuild b) {
            return new Member(
                    id,
                    dir,
                    b,
                    simpleLayout,
                    name,
                    declaredVersion,
                    siblings,
                    assetSiblings,
                    testOutputSiblings,
                    fixtureSiblings,
                    rootGroup);
        }

        int release() {
            int r = project().javaRelease();
            return r > 0 ? r : Runtime.version().feature();
        }

        String group() {
            String g = project().group();
            return g == null ? "" : g;
        }
    }

    private final Map<String, Member> byId = new ConcurrentHashMap<>();

    /**
     * The coordinates included members stand in for, by the member whose {@code [java.includes]}
     * (or its root's) names their workspace ({@link SourceDeps.Provider}).
     */
    private final Map<String, Map<String, SourceDeps.Provider>> providers = new ConcurrentHashMap<>();

    /** The members whose last read met a path dependency ({@link SourceDeps}). */
    private final Set<String> withSources = ConcurrentHashMap.newKeySet();

    /** The directories of the workspace's front-end members (the node pack's), as member/read listed them. */
    private final Set<Path> frontEndDirs = ConcurrentHashMap.newKeySet();

    /** The directories of the workspace's front-end members, sorted. */
    List<Path> frontEndDirs() {
        return frontEndDirs.stream().sorted().toList();
    }

    /**
     * A member/read answered while the manifests had the stamp {@code stamp}: asked again with the
     * same parameters under the same stamp, it is answered from here. Reading a member folds the
     * workspace into it anew on every request, so a no-op build would otherwise pay that for every
     * member. The stamp covers the manifests only, so an answer also holds only while the member's
     * layout reads as it did: an {@code auto} layout is judged by the tree ({@code src/main/java}
     * or {@code src/test/java} present), and a member whose tests moved from an {@code extra-src}
     * root into {@code src/test/java} kept its simple layout, and No Tests Matched, until jkd
     * restarted.
     */
    private record Answer(Map<String, Object> params, String stamp, Member member, Map<String, Object> result) {}

    private final Map<String, Answer> answers = new ConcurrentHashMap<>();
    private final Supplier<String> stamp;

    /** {@code stamp}: what every member's reading depends on, as a cheap stamp ({@link Manifests#stamp}). */
    Members(Supplier<String> stamp) {
        this.stamp = stamp;
    }

    private final Map<String, Map<String, Object>> paramsById = new ConcurrentHashMap<>();

    /**
     * Drops what this holds of every member that is no longer in the workspace, and answers them:
     * one that was removed or moved would still count as a sibling, take a published artifact of
     * its name out of the others' graphs and lend them its repositories. The workspace is what the
     * last reads of {@code ids}, the members a request is about, listed, with those members and the
     * included ones they reach; nothing is dropped when none was read with a listing.
     */
    synchronized List<Member> forgetAbsent(Collection<String> ids) {
        Set<String> keep = new LinkedHashSet<>(ids);
        Set<Path> frontEnds = new LinkedHashSet<>();
        boolean listed = false;
        for (String id : ids) {
            Map<String, Object> p = paramsById.getOrDefault(id, Map.of());
            List<Map<String, Object>> workspace = J.maps(p, "workspace");
            listed |= !workspace.isEmpty();
            for (Map<String, Object> w : workspace) keep.add(J.str(w, "member", ""));
            frontEnds.addAll(frontEndDirs(p));
        }
        if (!listed) return List.of();
        // An included member is in no listing of the workspace's: it is kept while one kept builds on it.
        ArrayDeque<String> reached = new ArrayDeque<>(keep);
        while (!reached.isEmpty()) {
            String id = reached.poll();
            List<String> next = new ArrayList<>();
            for (SourceDeps.Provider p : providers.getOrDefault(id, Map.of()).values()) next.add(p.member());
            Member m = byId.get(id);
            if (m != null && !SourceDeps.ownId(id).equals(id)) next.addAll(m.dependsOn());
            for (String n : next) if (keep.add(n)) reached.add(n);
        }
        List<Member> gone =
                byId.values().stream().filter(m -> !keep.contains(m.id())).toList();
        for (Map<String, ?> held : List.of(byId, providers, answers, paramsById, reading))
            held.keySet().retainAll(keep);
        withSources.retainAll(keep);
        frontEndDirs.retainAll(frontEnds);
        frontEndDirs.addAll(frontEnds);
        return gone;
    }

    @Nullable
    Member get(String id) {
        return byId.get(id);
    }

    /**
     * What the workspace root's manifest gives member {@code m} for its solve and its POM, as the
     * root of jk's workspace merge ({@link WorkspaceMerge}): the version catalog the member's {@code
     * workspace = true} references name, the BOMs and managed pins folded into every member's graph,
     * and {@code [java.resolve]}. The root as a member has its own already, but for
     * the catalog. Named as no member is: a sibling is looked up by name.
     */
    JkBuild root(Member m) {
        String group = !blank(m.rootGroup()) ? m.rootGroup() : m.group();
        JkBuild.Builder none = JkBuild.builder(new Project(blank(group) ? ROOT : group, ROOT, "0.0.0", 0));
        try {
            JkBuild shared = RootInheritance.shared(m.id(), m.dir());
            if (shared == null) return none.build();
            none.workspace(shared.workspace());
            if (SourceDeps.ownId(m.id()).equals(".")) return none.build();
            return none.dependencies(shared.dependencies())
                    .build(shared.build())
                    .build();
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /** The manifest of the workspace root of member {@code id} in {@code dir} as its members read it, null when it has none. */
    @Nullable
    JkBuild shared(String id, Path dir) {
        try {
            return RootInheritance.shared(id, dir);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /**
     * The manifest of the root of the workspace a request for {@code id} is about, as jkd names it
     * with every read; null when jkd named none, or it has none. An included project's member is read
     * by it before this host may have read any member of the workspace itself.
     */
    @Nullable
    JkBuild workspaceRoot(String id) {
        Path root = workspaceDir(id);
        return root == null ? null : shared(".", root);
    }

    /** The directory of {@link #workspaceRoot}. */
    @Nullable
    Path workspaceDir(String id) {
        String root = J.str(paramsById.getOrDefault(id, Map.of()), "root");
        return blank(root) ? null : Path.of(root);
    }

    /** The repositories the members being read take their declared plugins from, for their logins. */
    private final Map<String, List<RepositorySpec>> reading = new ConcurrentHashMap<>();

    void reading(String id, List<RepositorySpec> repositories) {
        reading.put(id, repositories);
    }

    List<RepositorySpec> reading() {
        return reading.values().stream().flatMap(List::stream).toList();
    }

    private static final String ROOT = "jkd-workspace-root";

    /** Whether {@code root} ({@link #root}) puts entries of its own into its members' graphs. */
    static boolean folds(JkBuild root) {
        return !root.dependencies().byScope().isEmpty();
    }

    /** The {@code [java]} table of member {@code id}'s manifest, as jkd sent it with the member's last read. */
    Map<String, Object> packTable(String id) {
        Map<String, Object> p = paramsById.get(id);
        return p == null ? Map.of() : packTable(p, "tables");
    }

    /** Whether member {@code id}'s own manifest writes {@code table}, the core's or its half under {@code [java]}. */
    boolean writes(String id, String table) {
        Map<String, Object> p = paramsById.get(id);
        return p != null
                && (J.map(p, "tables").get(table) != null || packTable(id).get(table) != null);
    }

    /** The {@code [java]} table among {@code p}'s {@code tables} or {@code rootTables}; empty when there is none. */
    static Map<String, Object> packTable(Map<String, Object> p, String tables) {
        return J.map(J.map(p, tables), JavaTable.NAME);
    }

    /** Every workspace member's {@code group:artifact} coordinate read so far. */
    Set<String> siblingCoordinates() {
        Set<String> coords = new LinkedHashSet<>();
        for (Member s : byId.values()) {
            String ga = Resolutions.coordinate(s);
            if (ga != null) coords.add(ga);
        }
        return coords;
    }

    /**
     * {@code m}'s model as the request ships it, what its POM says: workspace references resolved
     * against the siblings and the root's catalog ({@link WorkspaceMerge#resolveSiblingCoordinates}),
     * the root's platform BOMs folded in, unshipped ({@code [publish] skip = true}) test-only
     * sibling edges dropped, and its version and edges onto workspace siblings qualified as
     * {@link Member#version} is ({@link SnapshotQualifier#qualify}).
     */
    JkBuild shipped(Member m) {
        JkBuild unit = asUnit(m);
        List<JkBuild> siblings = new ArrayList<>();
        for (Member s : byId.values()) {
            if (!s.id().equals(m.id())) siblings.add(asUnit(s));
        }
        Set<String> skippedSiblings = skippedSiblings(m).keySet();
        JkBuild root = root(m);
        if (WorkspaceMerge.hasWorkspaceDeps(unit) || folds(root)) {
            unit = WorkspaceMerge.resolveSiblingCoordinates(root, unit, siblings);
            List<Dependency> rootBoms = root.dependencies().of(Scope.PLATFORM);
            if (!rootBoms.isEmpty()) {
                JkBuild resolvedRoot = WorkspaceMerge.resolveSiblingCoordinates(root, root, siblings);
                Set<String> internal = siblingCoordinates();
                internal.add(root.project().group() + ":" + root.project().name());
                List<Dependency> platform = new ArrayList<>();
                for (Dependency d : resolvedRoot.dependencies().of(Scope.PLATFORM)) {
                    if (!d.isWorkspace()
                            && !internal.contains(d.module())
                            && platform.stream().noneMatch(e -> e.module().equals(d.module()))) {
                        platform.add(d);
                    }
                }
                for (Dependency d : unit.dependencies().of(Scope.PLATFORM)) {
                    if (platform.stream().noneMatch(e -> e.module().equals(d.module()))) {
                        platform.add(d);
                    }
                }
                if (!platform.isEmpty()) {
                    Map<Scope, List<Dependency>> byScope =
                            new LinkedHashMap<>(unit.dependencies().byScope());
                    byScope.put(Scope.PLATFORM, platform);
                    unit = unit.withDependencyScopes(byScope);
                }
            }
        }
        if (!skippedSiblings.isEmpty()) {
            Map<Scope, List<Dependency>> byScope =
                    new LinkedHashMap<>(unit.dependencies().byScope());
            boolean changed = false;
            for (Scope scope : List.of(Scope.TEST, Scope.TEST_DEV)) {
                List<Dependency> deps = byScope.get(scope);
                if (deps == null || deps.isEmpty()) continue;
                List<Dependency> kept = new ArrayList<>(deps.size());
                for (Dependency d : deps) {
                    if (skippedSiblings.contains(d.module())) changed = true;
                    else kept.add(d);
                }
                if (kept.isEmpty()) byScope.remove(scope);
                else byScope.put(scope, kept);
            }
            if (changed) unit = unit.withDependencyScopes(byScope);
        }
        return SnapshotQualifier.active() ? SnapshotQualifier.qualify(unit, siblingCoordinates()) : unit;
    }

    /**
     * The siblings of {@code m} that {@code [publish] skip = true} keeps out of jk install and jk
     * publish: their {@code group:artifact}, in name order, to their names.
     */
    Map<String, String> skippedSiblings(Member m) {
        Map<String, String> out = new TreeMap<>();
        for (Member s : byId.values()) {
            if (s.id().equals(m.id()) || !s.build().pomMetadata().skip()) continue;
            String ga = Resolutions.coordinate(s);
            if (ga != null) out.put(ga, s.name());
        }
        return out;
    }

    /** {@code s}'s build carrying its resolved group, name and declared version for workspace merges. */
    private static JkBuild asUnit(Member s) {
        Project p = s.project();
        String group = s.group().isBlank() && s.rootGroup() != null ? s.rootGroup() : s.group();
        if (group.isBlank()) group = p.group();
        String name = s.name().isBlank() ? p.name() : s.name();
        String version = s.declaredVersion().isBlank() ? p.version() : s.declaredVersion();
        if (group.equals(p.group()) && name.equals(p.name()) && version.equals(p.version())) {
            return s.build();
        }
        return s.build()
                .withProject(new Project(
                        group,
                        name,
                        version,
                        p.jdk(),
                        p.java(),
                        p.kotlin(),
                        p.groovy(),
                        p.scala(),
                        p.sourcesMode(),
                        p.javadocMode(),
                        p.description(),
                        p.m2integration(),
                        p.installDestination(),
                        p.layout(),
                        p.workspaceInherits(),
                        p.jdkSpec(),
                        p.nodeSpec()));
    }

    /**
     * The coordinates included members stand in for in member {@code id}'s graph, by {@code
     * group:artifact}: every include of the build's, whichever member names it, since an include
     * means its coordinates come from source everywhere in the build (inside another include's
     * members too). By member id order, so two includes of one coordinate answer alike each time.
     */
    Map<String, SourceDeps.Provider> providers(String id) {
        if (providers.isEmpty()) return Map.of();
        Map<String, SourceDeps.Provider> out = new LinkedHashMap<>();
        for (String by : new TreeSet<>(providers.keySet())) {
            for (SourceDeps.Provider p : providers.get(by).values()) {
                if (!p.member().equals(id)) out.putIfAbsent(p.ga(), p);
            }
        }
        return out;
    }

    /**
     * The members from {@code from} to {@code to} over sibling edges of every scope, both ends
     * included; empty when {@code to} is not reached.
     */
    private List<String> pathOf(String from, String to) {
        Map<String, String> parent = new LinkedHashMap<>();
        ArrayDeque<String> queue = new ArrayDeque<>(List.of(from));
        parent.put(from, from);
        while (!queue.isEmpty()) {
            String at = queue.poll();
            if (at.equals(to)) {
                List<String> out = new ArrayList<>();
                for (String x = to; ; x = parent.get(x)) {
                    out.addFirst(x);
                    if (x.equals(from)) return out;
                }
            }
            Member m = byId.get(at);
            if (m == null) continue;
            for (String n : m.dependsOn()) {
                if (parent.putIfAbsent(n, at) == null) queue.add(n);
            }
        }
        return List.of();
    }

    /** Whether member {@code from} reaches {@code to} over sibling edges of every scope. */
    boolean reaches(String from, String to) {
        return !pathOf(from, to).isEmpty();
    }

    /**
     * Member {@code id} with workspace edges onto the included members its resolved graph reaches
     * through a published artifact or its own dependencies ({@code reached}, by the scopes it
     * reaches each in), as if it named them: their classes on its classpaths, their
     * dependencies in its solve. One that reaches {@code id} back is a cycle, refused naming it.
     */
    synchronized Member reach(String id, Map<SourceDeps.Provider, Set<Scope>> reached) {
        Member m = byId.get(id);
        for (SourceDeps.Provider p : reached.keySet()) {
            List<String> back = pathOf(p.member(), id);
            if (!back.isEmpty()) {
                List<String> cycle = new ArrayList<>(List.of(id));
                cycle.addAll(back);
                throw new IllegalStateException("projects built from source depend on each other in a cycle: "
                        + String.join(" → ", cycle)
                        + "; a project built from source cannot depend on one that builds it");
            }
        }
        Map<Scope, List<Dependency>> byScope =
                new LinkedHashMap<>(m.build().dependencies().byScope());
        Map<Scope, List<Sibling>> siblings = new EnumMap<>(Scope.class);
        m.siblings().forEach((scope, edges) -> siblings.put(scope, new ArrayList<>(edges)));
        reached.forEach((p, scopes) -> {
            for (Scope scope : scopes) {
                List<Dependency> ds = new ArrayList<>(byScope.getOrDefault(scope, List.of()));
                Dependency edge = SourceDeps.workspaceEdge(p.name());
                ds.add(edge);
                byScope.put(scope, ds);
                siblings.computeIfAbsent(scope, k -> new ArrayList<>()).add(new Sibling(p.member(), edge));
            }
        });
        Member out = new Member(
                m.id(),
                m.dir(),
                m.build().withDependencyScopes(byScope),
                m.simpleLayout(),
                m.name(),
                m.declaredVersion(),
                listed(siblings),
                m.assetSiblings(),
                m.testOutputSiblings(),
                m.fixtureSiblings(),
                m.rootGroup());
        byId.put(id, out);
        return out;
    }

    /** Every member read, by id and in its order: what a plan makes of them is the same in every host. */
    Map<String, Member> all() {
        return Collections.unmodifiableMap(new TreeMap<>(byId));
    }

    /** The member, read again from its last member/read when this host has not read it (it restarted). */
    Member require(String id, Path dir) {
        Member m = byId.get(id);
        if (m != null && m.dir().equals(dir)) return m;
        Map<String, Object> p = paramsById.get(id);
        if (p == null) p = J.obj("member", id, "dir", dir.toString());
        Map<String, Object> r = read(p);
        m = byId.get(id);
        if (m == null)
            throw new Rpc.Failure(Rpc.REQUEST_FAILED, "member " + id + ": " + MiniJson.write(r.get("diagnostics")));
        return m;
    }

    /**
     * The members on a class path of {@code id}, nearest first, itself excluded: those
     * its tables of {@code scopes} (a class path's: {@link ClasspathResolver#COMPILE_MAIN}, {@link
     * ClasspathResolver#RUNTIME} for what ships, {@link ClasspathResolver#RUN}) reach, by the walk that
     * finds the packages they bring ({@link MemberPaths}).
     */
    List<Member> closure(String id, Set<Scope> scopes) {
        return closure(id, MemberPaths.Shape.of(scopes));
    }

    /** As above, of the class path of {@code shape} ({@link Unshipped}). */
    List<Member> closure(String id, MemberPaths.Shape shape) {
        if (!byId.containsKey(id)) return List.of();
        List<Member> out = new ArrayList<>();
        for (String s : MemberPaths.reach(id, shape, this::edges).members()) {
            Member m = byId.get(s);
            if (m != null) out.add(m);
        }
        return out;
    }

    /** Member {@code id}'s edges of {@code scope}, each named to an exclusion by the coordinate its target publishes. */
    private List<MemberPaths.Edge<String>> edges(String id, Scope scope) {
        Member m = byId.get(id);
        if (m == null) return List.of();
        List<MemberPaths.Edge<String>> out = new ArrayList<>();
        for (Sibling s : m.siblings().getOrDefault(scope, List.of())) {
            Member to = byId.get(s.id());
            String module = to == null
                    ? s.id()
                    : to.project().group() + ":" + to.project().name();
            out.add(new MemberPaths.Edge<>(s.id(), module, s.declared()));
        }
        return out;
    }

    Map<String, Object> read(Map<String, Object> p) {
        String id = J.str(p, "member", ".");
        // Compared as maps (decoded JSON: equal maps, equal requests), not written out again.
        Map<String, Object> params = p;
        String st = stamp.get();
        Answer a = answers.get(id);
        if (a != null
                && !st.isEmpty()
                && a.params().equals(params)
                && a.stamp().equals(st)
                && LibraryRegistry.stillAsRead(a.result())
                && sameLayout(a.member())) {
            paramsById.put(id, p);
            byId.put(id, a.member());
            return a.result();
        }
        // Read as declared whatever the request: jk's own model of a jk workspace's member
        // otherwise carries the snapshot version, and the answer is kept across requests of both
        // kinds. A plan names outputs through Member.version().
        Map<String, Object> result = readDeclared(id, p);
        Member m = byId.get(id);
        // A member with third-party plugins is read anew each time: its answer depends on the
        // plugins' jars, which the manifests' stamp does not cover.
        // An empty stamp vouches for nothing (a manifest written within its racy window), nor does
        // a read of a registry copy that moved under it.
        if (m != null
                && !st.isEmpty()
                && J.maps(result, "diagnostics").isEmpty()
                && LibraryRegistry.stillAsRead(result)
                && m.build().plugins().isEmpty()
                // A member with path dependencies is read anew each time too: its answer depends
                // on whether each project is there, which the manifests' stamp does not cover.
                && !withSources.contains(id)) answers.put(id, new Answer(params, st, m, result));
        else answers.remove(id);
        return result;
    }

    private Map<String, Object> readDeclared(String id, Map<String, Object> p) {
        try {
            LibraryRegistry.Use registry = LibraryRegistry.Use.begin();
            return registry.withReads(SnapshotQualifier.asDeclared(() -> readNow(id, p, registry)));
        } catch (RuntimeException e) {
            throw e;
        } catch (Exception e) {
            throw new IllegalStateException(e);
        }
    }

    /**
     * Where a refused read points: the manifest, line and column a parse failure names (the root's,
     * for a key of the root's refused while a member was read), else {@code toml}.
     */
    private static Map<String, Object> location(Exception e, Path toml) {
        if (e instanceof JkBuildParseException pe
                && pe.location() instanceof SourceLocation at
                && !at.file().isEmpty()) {
            Map<String, Object> loc = J.obj("file", at.file());
            if (at.line() > 0) loc.put("line", at.line());
            if (at.column() > 0) loc.put("col", at.column());
            return loc;
        }
        return J.obj("file", toml.toString());
    }

    /** Whether {@code m}'s layout reads now as it did when {@code m} was read. */
    private static boolean sameLayout(Member m) {
        return SourceLayout.isSimpleLayout(m.project(), m.dir()) == m.simpleLayout();
    }

    /** The workspace's front-end members' directories, as {@code p} lists them. */
    private static List<Path> frontEndDirs(Map<String, Object> p) {
        List<Path> out = new ArrayList<>();
        for (Map<String, Object> w : J.maps(p, "workspace")) {
            List<String> packs = J.strs(w, "packs");
            String wdir = J.str(w, "dir");
            if (wdir != null && !packs.isEmpty() && packs.getFirst().equals(FRONT_END_PACK))
                out.add(Path.of(wdir).toAbsolutePath().normalize());
        }
        return out;
    }

    /** Drops what an earlier manifest of {@code id} said: its errors are not this one's. */
    private void forget(String id) {
        byId.remove(id);
        providers.remove(id);
        withSources.remove(id);
    }

    private Map<String, Object> readNow(String id, Map<String, Object> p, LibraryRegistry.Use registry) {
        Path dir = Path.of(J.str(p, "dir", ".")).toAbsolutePath().normalize();
        Path toml = dir.resolve(ManifestNames.MANIFEST);
        paramsById.put(id, p);
        String fallbackName = String.valueOf(dir.getFileName());
        if (!Files.isRegularFile(toml)) {
            forget(id);
            return J.obj(
                    "name", J.str(p, "name", fallbackName),
                    "diagnostics",
                            J.list(J.obj(
                                    "severity",
                                    "error",
                                    "message",
                                    "no jk.toml in " + dir,
                                    "location",
                                    J.obj("file", toml.toString()))));
        }
        Map<String, Object> pack = packTable(p, "tables");
        JkBuild build;
        JkBuild local;
        Set<String> catalog;
        try {
            // A member declaring third-party plugins reads twice when a plugin's manifest was just
            // extracted from its verified jar (ThirdPartyPlugins): the first parse validated that
            // plugin's table softly, the second sees the plugin.
            for (int pass = 0; ; pass++) {
                // A short name the catalog here lacks fetches the library registry, then reads again.
                JkBuild[] read = registry.reading(J.bool(p, "offline"), () -> {
                    JkBuild root = RootInheritance.of(id, dir);
                    JkBuild l = JkBuildParser.parseLocal(toml);
                    Project shared = root == null ? l.project() : root.project();
                    String version = J.str(p, "version");
                    if (!blank(version)) shared = shared.withVersion(version);
                    return new JkBuild[] {
                        l,
                        // The root's profiles, suites, [publish], image registry and env scope.
                        RootInheritance.apply(
                                JkBuildParser.parseMember(toml, shared, RootInheritance.PROJECT), root, dir)
                    };
                });
                local = read[0];
                build = read[1];
                JkBuild root = RootInheritance.shared(id, dir);
                catalog = root == null
                        ? Set.of()
                        : root.workspace().dependencies().keySet();
                JkBuild declaring = build;
                if (pass > 0
                        || build.plugins().isEmpty()
                        || !ThirdPartyPlugins.materialize(
                                dir, build, () -> Resolutions.whileReading(this, id, dir, declaring))) break;
            }
        } catch (JkBuildParseException | IOException | IllegalStateException e) {
            forget(id);
            // A battery's table jk's model refuses for want of the plugin (none is installed in
            // the pack): say that the pack does not build it, not that a plugin is missing.
            Unsupported.Finding battery = Unsupported.refusedTable(String.valueOf(e.getMessage()));
            return J.obj(
                    "name", J.str(p, "name", fallbackName),
                    "diagnostics",
                            J.list(J.obj(
                                    "severity",
                                    "error",
                                    "code",
                                    battery == null ? null : "java:unsupported",
                                    "message",
                                    battery == null
                                            ? String.valueOf(e.getMessage())
                                            : J.str(p, "name", fallbackName) + ": not built: " + battery.message(),
                                    "location",
                                    location(e, toml))));
        }
        frontEndDirs.addAll(frontEndDirs(p));
        // Dependencies built from source (path, git, [java.includes]): an included member's become
        // workspace edges onto it; the others are asked for (includes) or refused.
        SourceDeps.Read sources = SourceDeps.apply(id, p, dir, local, build);
        if (sources.reads().isEmpty()) withSources.remove(id);
        else withSources.add(id);
        if (sources.provides().isEmpty()) providers.remove(id);
        else providers.put(id, Map.copyOf(sources.provides()));
        local = sources.local();
        build = sources.build();
        Edges edges = edges(id, p, local, catalog);
        List<Object> diags = edges.diags();
        diags.addAll(sources.diags());
        Set<String> assetSiblings = edges.assetSiblings();
        frontEndDir(id, p, dir, pack, assetSiblings, diags);
        // A front end is no package to resolve: its files ride in the classes (assetSiblings).
        if (!edges.frontEndNames().isEmpty()) build = withoutWorkspaceDeps(build, edges.frontEndNames());
        String name = J.str(p, "name");
        if (blank(name))
            name = blank(build.project().name())
                    ? fallbackName
                    : build.project().name();
        String version =
                absent(build.project().version()) ? "0.0.0" : build.project().version();
        String rootGroup = packTable(p, "rootTables").get("group") instanceof String g ? g : null;
        Member m = new Member(
                id,
                dir,
                build,
                SourceLayout.isSimpleLayout(build.project(), dir),
                name,
                version,
                listed(edges.siblings()),
                List.copyOf(assetSiblings),
                List.copyOf(edges.testOutputSiblings()),
                List.copyOf(edges.fixtureSiblings()),
                rootGroup);
        byId.put(id, m);
        List<Object> dependsOn = new ArrayList<>(m.dependsOn());
        for (String a : assetSiblings) if (!dependsOn.contains(a)) dependsOn.add(a);
        String release = Integer.toString(m.release());
        List<Object> toolchains =
                J.list(J.obj("kind", JdkToolchain.KIND, "request", release, "level", release), TestJdk.request(m));
        Map<String, Object> compile = CompilePools.request(m);
        if (compile != null) toolchains.add(compile);
        return J.obj(
                "name", m.name(),
                "version", m.declaredVersion(),
                "dependsOn", dependsOn,
                // The member's JDK (a floor: any JDK at its level builds it), the one its tests run
                // on (TestJdk: the line they were written for, fetched when absent), and one for
                // what it compiles above its own level (CompilePools).
                "toolchains", toolchains,
                "sourceRoots", sourceRoots(m),
                "sourceFilters", sourceFilters(m),
                "includes", sources.includes(),
                "reads", sources.reads().isEmpty() ? null : J.obj("files", sources.reads()),
                "section",
                        J.obj(
                                "group", m.project().group(),
                                "release", m.release(),
                                "layout", m.simpleLayout() ? "simple" : "traditional"),
                "diagnostics", diags);
    }

    /**
     * The member-relative directories its compiles read sources from: every language's main and
     * test roots and the test fixtures' ({@link Langs#roots}; a build that compiles tests compiles
     * the fixtures, used or not), the {@code extra-src} entries and the {@code
     * [java.multi-release]} entries' roots. A {@code .java} file under none of them (one under
     * {@code src/test/resources}) is never compiled, and jkd's graph stops waiting for exact facts
     * of it.
     */
    static List<Object> sourceRoots(Member m) {
        Set<String> out = new LinkedHashSet<>();
        out.addAll(Langs.roots(m, Part.MAIN));
        out.addAll(Langs.roots(m, Part.TESTS));
        out.addAll(Langs.roots(m, Part.FIXTURES));
        for (String extra : m.build().build().extraSrc()) out.add(slashed(extra));
        for (String extra : m.build().build().testExtraSrc()) out.add(slashed(extra));
        for (ReleaseSources e : m.build().build().multiRelease()) for (String src : e.src()) out.add(slashed(src));
        return new ArrayList<>(out);
    }

    /**
     * The source and resource roots {@code m}'s manifest and plugins name beside its layout's, there
     * or not, each a directory or one file: the {@code extra-src} entries, the fixtures and what
     * plugins add.
     */
    static Set<String> declaredRoots(Member m) {
        Set<String> out = new LinkedHashSet<>(m.build().build().extraSrc());
        out.addAll(m.build().build().testExtraSrc());
        FixtureRoots fixtures = FixtureRoots.of(m.build().build(), m.simpleLayout());
        if (fixtures != null && fixtures.declared()) {
            out.addAll(fixtures.languages());
            out.add(fixtures.resources());
        }
        out.addAll(PluginRoots.of(m, false));
        out.addAll(PluginRoots.of(m, true));
        return out;
    }

    /**
     * The filters over {@link #sourceRoots}: the declared source includes and excludes ({@link
     * SourceFilter}) of the main roots and their {@code extra-src}, and of the test roots
     * and theirs, as globs under each root over its {@code .java} files. A Java file a root's
     * filter leaves out (guava-gwt's {@code ForceGuavaCompilationEntryPoint}, the only files of its
     * main root) is one no build compiles, whoever builds the member and whenever: jkd's graph
     * names it as read by a parser only and does not wait for exact facts of it. A root both main
     * and test with one side unfiltered gets no filter.
     */
    static List<Object> sourceFilters(Member m) {
        Map<String, @Nullable SourceFilter> byRoot = new LinkedHashMap<>();
        for (boolean test : new boolean[] {false, true}) {
            SourceFilter f = SourceFilter.of(m.build().build(), test);
            Set<String> roots = new LinkedHashSet<>(Langs.roots(m, Part.of(test)));
            for (String extra :
                    test ? m.build().build().testExtraSrc() : m.build().build().extraSrc()) {
                roots.add(slashed(extra));
            }
            for (String r : roots) {
                @Nullable SourceFilter own = f.isAll() ? null : f;
                if (!byRoot.containsKey(r)) {
                    byRoot.put(r, own);
                } else {
                    @Nullable SourceFilter prev = byRoot.get(r);
                    byRoot.put(r, prev != null && prev.equals(own) ? own : null);
                }
            }
        }
        List<Object> out = new ArrayList<>();
        // A [java.multi-release] entry takes its includes of its root beside what the main compile
        // takes there: a filter of its own, any of a root's filters taking a file.
        for (ReleaseSources e : m.build().build().multiRelease()) {
            for (String src : e.src()) {
                String root = slashed(src);
                if (byRoot.containsKey(root) && byRoot.get(root) == null) continue;
                out.add(J.obj(
                        "root",
                        root,
                        "ext",
                        List.of(".java"),
                        "include",
                        new ArrayList<Object>(e.include()),
                        "exclude",
                        List.of()));
            }
        }
        // The Java in a root of another language's whose Java no compile takes (Kotlin's).
        Set<String> java = javaRoots(m);
        for (Part part : Part.values()) {
            for (String root : Langs.roots(m, part)) {
                if (java.contains(root)) continue;
                byRoot.remove(root);
                out.add(J.obj("root", root, "ext", List.of(".java"), "include", List.of(), "exclude", List.of("**")));
            }
        }
        byRoot.forEach((root, f) -> {
            if (f == null) return;
            List<Object> include = new ArrayList<>();
            for (String g : f.include()) include.add(SourceFilter.includeGlob(g));
            List<Object> exclude = new ArrayList<>();
            for (String g : f.exclude()) exclude.add(SourceFilter.excludeGlob(g));
            out.add(J.obj("root", root, "ext", List.of(".java"), "include", include, "exclude", exclude));
        });
        return out;
    }

    /** The member-relative roots whose {@code .java} files a compile of {@code m} takes. */
    static Set<String> javaRoots(Member m) {
        BuildBlock build = m.build().build();
        Planner.Layout l = Planner.Layout.of(m);
        Set<String> out = new LinkedHashSet<>(l.mainJava());
        out.addAll(l.testJava());
        FixtureRoots fixtures = FixtureRoots.of(build, m.simpleLayout());
        if (fixtures != null) out.addAll(fixtures.java());
        for (String extra : build.extraSrc()) out.add(slashed(extra));
        for (String extra : build.testExtraSrc()) out.add(slashed(extra));
        for (ReleaseSources e : build.multiRelease()) for (String src : e.src()) out.add(slashed(src));
        out.addAll(PluginRoots.of(m, false));
        return out;
    }

    private static String slashed(String rel) {
        String s = rel.replace('\\', '/');
        while (s.startsWith("./")) s = s.substring(2);
        while (s.endsWith("/") && s.length() > 1) s = s.substring(0, s.length() - 1);
        return s.isEmpty() ? "." : s;
    }

    /** {@code siblings} as a member holds them, in scope order: the same in every host. */
    private static Map<Scope, List<Sibling>> listed(Map<Scope, List<Sibling>> siblings) {
        Map<Scope, List<Sibling>> out = new EnumMap<>(Scope.class);
        siblings.forEach((scope, edges) -> out.put(scope, List.copyOf(edges)));
        return Collections.unmodifiableMap(out);
    }

    /** A member's edges as its own manifest states them: siblings and refusals. */
    private record Edges(
            List<Object> diags,
            Map<Scope, List<Sibling>> siblings,
            Set<String> assetSiblings,
            Set<String> frontEndNames,
            Set<String> testOutputSiblings,
            Set<String> fixtureSiblings) {}

    /**
     * The member's dependencies from its own text ({@code local}, where a sibling is still a
     * workspace reference): the Java members it reaches, by the
     * scope that names each, and a diagnostic for each edge the pack does not follow. {@code catalog} is the
     * names of the workspace root's version catalog.
     */
    private static Edges edges(String id, Map<String, Object> p, JkBuild local, Set<String> catalog) {
        Map<String, String> siblingByName = new LinkedHashMap<>();
        Map<String, String> frontEndByName = new LinkedHashMap<>();
        for (Map<String, Object> w : J.maps(p, "workspace")) {
            String wid = J.str(w, "member", "");
            String wname = J.str(w, "name");
            if (wname == null || wid.equals(id)) continue;
            List<String> packs = J.strs(w, "packs");
            if (packs.contains("java")) siblingByName.put(wname, wid);
            else if (!packs.isEmpty() && packs.getFirst().equals(FRONT_END_PACK)) frontEndByName.put(wname, wid);
        }
        Set<String> assetSiblings = new LinkedHashSet<>();
        Set<String> frontEndNames = new LinkedHashSet<>();
        List<Object> diags = new ArrayList<>();
        Map<Scope, List<Sibling>> siblings = new EnumMap<>(Scope.class);
        // kind = "tests": the siblings whose test classes the member's tests read (a Maven
        // test-jar, Mill's testModuleDeps), beside their main classes.
        Set<String> testOutputSiblings = new LinkedHashSet<>();
        // fixtures = true: the siblings whose test fixtures the member's tests read (Gradle's
        // testFixtures(project(...))), a direct edge only, as jk's WorkspaceClasspath reads it.
        Set<String> fixtureSiblings = new LinkedHashSet<>();
        // In scope order: the model's map is an immutable copy, whose order differs from one JVM to
        // the next, and jkd replays a cached answer to a restarted host and compares the two.
        List<Map.Entry<Scope, List<Dependency>>> scopes =
                new ArrayList<>(local.dependencies().byScope().entrySet());
        scopes.sort(Map.Entry.comparingByKey());
        for (Map.Entry<Scope, List<Dependency>> e : scopes) {
            boolean test = e.getKey().canonical().startsWith("test");
            for (Dependency d : e.getValue()) {
                if (d.isWorkspace()) {
                    // The name it refers to: the key, or its own name = (guava-gwt's
                    // guava-testlib-tests = { workspace = true, name = "guava-testlib" }), as jk's
                    // model (WorkspaceMerge) reads it.
                    String ref = d.workspaceName() != null ? d.workspaceName() : d.library();
                    String sibling = siblingByName.get(ref);
                    if (sibling != null) {
                        siblings.computeIfAbsent(e.getKey(), k -> new ArrayList<>())
                                .add(new Sibling(sibling, d));
                        if (test && d.kind() == DependencyKind.TESTS) testOutputSiblings.add(sibling);
                        if (test && d.fixtures()) fixtureSiblings.add(sibling);
                        continue;
                    }
                    // A Node member: its build's static files ride in this member's classes.
                    String frontEnd = frontEndByName.get(d.library());
                    if (frontEnd != null) {
                        assetSiblings.add(frontEnd);
                        frontEndNames.add(d.library());
                        continue;
                    }
                    // The root's [workspace.java.dependencies] is that catalog
                    // (what jk import writes for a parent POM's pins): its coordinate.
                    if (catalog.contains(ref)) continue;
                    diags.add(J.obj(
                            "severity", "error",
                            "message",
                                    d.library() + ".workspace = true names no Java member of this workspace"
                                            + (siblingByName.isEmpty()
                                                    ? ""
                                                    : " (members: " + String.join(", ", siblingByName.keySet()) + ")"),
                            "manifestKey", e.getKey().tomlTable() + "." + d.library()));
                    continue;
                }
                if (d.isFile()) {
                    diags.add(J.obj(
                            "severity", "warning",
                            "message",
                                    d.library()
                                            + ": only Maven coordinates and workspace members are supported by this pack yet",
                            "manifestKey", e.getKey().tomlTable() + "." + d.library()));
                }
            }
        }
        return new Edges(diags, siblings, assetSiblings, frontEndNames, testOutputSiblings, fixtureSiblings);
    }

    /** {@code b} without the workspace dependencies named {@code names}. */
    private static JkBuild withoutWorkspaceDeps(JkBuild b, Set<String> names) {
        Map<Scope, List<Dependency>> kept = new LinkedHashMap<>();
        for (Map.Entry<Scope, List<Dependency>> e : b.dependencies().byScope().entrySet()) {
            List<Dependency> ds = new ArrayList<>();
            for (Dependency d : e.getValue()) if (!(d.isWorkspace() && names.contains(d.library()))) ds.add(d);
            kept.put(e.getKey(), ds);
        }
        return b.withDependencyScopes(kept);
    }

    /** The pack whose members are front ends a JVM member serves (packs/node). */
    static final String FRONT_END_PACK = "node";

    /**
     * {@code [java.node] dir}: the front end beside the module's JVM sources, which is a member of
     * its own (the Node pack's) that this one carries under {@code static/}. A directory that is
     * no such member is an error saying how to make it one: building the module without it would
     * be a jar without its front end.
     */
    private static void frontEndDir(
            String id,
            Map<String, Object> p,
            Path dir,
            Map<String, Object> pack,
            Set<String> assets,
            List<Object> diags) {
        if (!(pack.get("node") instanceof Map<?, ?> node) || !(node.get("dir") instanceof String rel) || rel.isBlank())
            return;
        Path want = dir.resolve(rel).toAbsolutePath().normalize();
        for (Map<String, Object> w : J.maps(p, "workspace")) {
            String wdir = J.str(w, "dir");
            if (wdir == null || J.str(w, "member", "").equals(id)) continue;
            if (Path.of(wdir).toAbsolutePath().normalize().equals(want)) {
                List<String> packs = J.strs(w, "packs");
                if (!packs.isEmpty() && packs.getFirst().equals(FRONT_END_PACK)) {
                    assets.add(J.str(w, "member", ""));
                    return;
                }
            }
        }
        diags.add(J.obj(
                "severity", "error",
                "code", "java:unsupported",
                "message",
                        "[java.node] dir = \"" + rel
                                + "\": the front end there is built by the node pack as a member of"
                                + " its own, and " + rel
                                + " is none: list it in the workspace root's [workspace] members"
                                + " (with \".\" for this module) and give it a jk.toml with pack = \"node\" and [node] version",
                "manifestKey", "java.node.dir"));
    }

    private static boolean blank(@Nullable String s) {
        return s == null || s.isBlank();
    }

    /** Not written: blank, or the model's placeholder for a field the workspace root supplies. */
    private static boolean absent(@Nullable String s) {
        return blank(s) || Project.VERSION_FROM_WORKSPACE.equals(s);
    }
}
