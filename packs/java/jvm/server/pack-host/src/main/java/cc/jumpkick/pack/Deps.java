// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildEditor;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.OfflineException;
import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.FeatureSelection;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.EdgeSelectors;
import cc.jumpkick.resolver.LockGraph;
import cc.jumpkick.resolver.Provenance;
import cc.jumpkick.runtime.StableVersions;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The deps/* family (protocol/deps.go in the jkd repository) for Java members, through jk's own
 * library code: the tree is jk's {@link LockGraph} of the member's model and lock (what {@code jk
 * tree} renders), why is {@link Provenance#pathsTo} with each edge's declared selector from the
 * parents' POMs ({@link EdgeSelectors}, as {@code jk why} reads them), outdated asks the member's
 * repositories (jk's {@code RepoGroupBuilder}, through jkd) for each declared dependency's versions,
 * and an edit is {@link JkBuildEditor}'s comment-keeping line edit of the member's {@code jk.toml},
 * in the table its format keeps dependencies in ({@code [java.dependencies]} in jkd's, {@code
 * [java.dependencies]} in a jk workspace's), with jk's library catalog and {@link StableVersions} for
 * a name or a version not given.
 */
final class Deps {

    private final Members members;
    private final Resolutions resolutions;

    Deps(Members members, Resolutions resolutions) {
        this.members = members;
        this.resolutions = resolutions;
    }

    /** The resolution of {@code id}: the one deps/resolve made, else read from the lock section given. */
    private Resolutions.Resolved resolved(Members.Member m, Map<String, Object> p) throws Exception {
        Resolutions.Resolved r = resolutions.get(m.id());
        if (r != null) return r;
        Lockfile locked = Resolutions.locks(p).get(m.id());
        return resolutions.resolveMember(m, locked, locked == null ? "lock" : "frozen", J.bool(p, "offline"));
    }

    private Members.Member member(String id) {
        Members.Member m = members.get(id);
        if (m == null) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "member " + id + " was not read");
        return m;
    }

    static String pkg(String module) {
        return "maven:" + LockGraph.ga(module);
    }

    private static String scopes(Lockfile.@Nullable Artifact a) {
        if (a == null || a.scopes().isEmpty()) return "";
        List<String> out = new ArrayList<>();
        for (Scope s : a.scopes()) out.add(s.canonical());
        return String.join(",", out);
    }

    /**
     * The request's feature selection ({@code features}, {@code noDefaultFeatures}): the declared
     * roots the tree and why read are the ones a build under it would have, as jk's {@code tree} and
     * {@code why} read them.
     */
    static FeatureSelection features(Map<String, Object> p) {
        return new FeatureSelection(J.strs(p, "features"), !J.bool(p, "noDefaultFeatures"));
    }

    // ---- deps/tree ---------------------------------------------------------------------------

    Map<String, Object> tree(Map<String, Object> p) throws Exception {
        List<Object> out = new ArrayList<>();
        for (String id : J.strs(p, "members")) {
            Members.Member m = member(id);
            Resolutions.Resolved r = resolved(m, p);
            List<LockGraph> paths = LockGraph.classPaths(resolutions.effective(m), r.lock(), m.dir(), features(p));
            out.add(J.obj("member", id, "pack", "java", "tree", tree(paths)));
        }
        return J.obj("members", out);
    }

    /**
     * Every declared root with what it brings on its own class path: one that main and the processors
     * have at two versions is there twice, each with its scope.
     */
    static List<Object> tree(List<LockGraph> paths) {
        List<Object> roots = new ArrayList<>();
        // The test class path has main's rows; the processors' path may bring others under the same package.
        Set<String> seen = new HashSet<>();
        Set<String> seenByProcessors = new HashSet<>();
        eachRoot(paths, (g, root) -> {
            Set<String> above = g.rootedIn(Scope.PROCESSOR) ? seenByProcessors : seen;
            roots.add(node(g, root, g.rootSelector(root), above, 0));
        });
        return roots;
    }

    /** What is done with one declared root on the class path {@code graph} is of. */
    private interface RootReader<E extends Exception> {
        void read(LockGraph graph, String root) throws E;
    }

    /** Each declared root by name, once for every version its class paths have it at, main's first. */
    private static <E extends Exception> void eachRoot(List<LockGraph> paths, RootReader<E> reader) throws E {
        Set<String> names = new TreeSet<>();
        for (LockGraph g : paths) names.addAll(g.declaredRoots());
        for (String root : names) {
            Set<Lockfile.@Nullable Artifact> read = new HashSet<>();
            for (LockGraph g : paths) {
                if (g.declaredRoots().contains(root) && read.add(g.artifact(root))) reader.read(g, root);
            }
        }
    }

    private static Map<String, Object> node(
            LockGraph g, String module, @Nullable String asked, Set<String> seen, int depth) {
        Lockfile.Artifact a = g.artifact(module);
        String version = a == null ? null : a.version();
        Map<String, Object> n = J.obj(
                "package",
                pkg(module),
                "version",
                version,
                "requested",
                asked != null && version != null && !asked.equals(version) ? asked : null,
                "scope",
                scopes(a));
        List<String> kids = g.forwardSorted(module);
        if (kids.isEmpty()) return n;
        if (!seen.add(module + "@" + version) || depth > 64) {
            n.put("note", "seen above");
            return n;
        }
        List<Object> deps = new ArrayList<>();
        for (String k : kids) deps.add(node(g, k, null, seen, depth + 1));
        n.put("deps", deps);
        return n;
    }

    // ---- deps/why ----------------------------------------------------------------------------

    Map<String, Object> why(Map<String, Object> p) throws Exception {
        String query = J.str(p, "package", "");
        if (query.isBlank()) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "deps/why: name a package");
        List<Object> out = new ArrayList<>();
        for (String id : J.strs(p, "members")) {
            Members.Member m = member(id);
            Resolutions.Resolved r = resolved(m, p);
            JkBuild eff = resolutions.effective(m);
            EdgeSelectors edges = null;
            List<Object> paths = new ArrayList<>();
            for (Reached reached : reached(LockGraph.classPaths(eff, r.lock(), m.dir(), features(p)), query)) {
                if (edges == null) edges = new EdgeSelectors(resolutions.repositories(m), r.lock());
                String rule = rule(reached, r.lock(), edges);
                paths.add(J.obj("chain", reached.chain(), "scope", scopes(reached.row()), "rule", rule));
            }
            if (!paths.isEmpty()) out.add(J.obj("member", id, "pack", "java", "paths", paths));
        }
        return J.obj("members", out);
    }

    /** One way a class path comes to {@code row}. */
    record Reached(LockGraph graph, Lockfile.Artifact row, Provenance.Path path) {
        List<Object> chain() {
            List<Object> chain = new ArrayList<>();
            for (Provenance.Task t : path.steps()) chain.add(pkg(t.module()) + "@" + t.version());
            return chain;
        }
    }

    /** Every way the class paths come to what {@code query} names, one they share told once. */
    static List<Reached> reached(List<LockGraph> paths, String query) {
        List<Reached> out = new ArrayList<>();
        Set<List<Object>> told = new HashSet<>();
        for (LockGraph g : paths) {
            for (Lockfile.Artifact a : g.rows()) {
                if (!matches(a, query)) continue;
                for (Provenance.Path path : Provenance.pathsTo(g, a.name())) {
                    Reached reached = new Reached(g, a, path);
                    if (told.add(reached.chain())) out.add(reached);
                }
            }
        }
        return out;
    }

    /** Whether lock row {@code a} is what {@code query} names: maven:g:a, g:a, or the artifact alone. */
    static boolean matches(Lockfile.Artifact a, String query) {
        return matches(a.moduleGroup(), a.moduleArtifact(), query);
    }

    private static boolean matches(String group, String artifact, String query) {
        String q = query.startsWith("maven:") ? query.substring("maven:".length()) : query;
        int at = q.indexOf('@');
        if (at >= 0) q = q.substring(0, at);
        return q.equals(group + ":" + artifact) || (q.indexOf(':') < 0 && q.equals(artifact));
    }

    /**
     * Why {@code a} has its version on {@code path}, as {@code jk why} says it: pinned by a
     * platform; declared by the manifest; else the selector its parent's POM declares, and the
     * version the resolution picked when the selector named another.
     */
    private static String rule(Reached reached, Lockfile lock, EdgeSelectors edges) {
        LockGraph g = reached.graph();
        Lockfile.Artifact a = reached.row();
        if (a.pinnedBy() != null && !a.pinnedBy().isBlank()) return "pinned by " + a.pinnedBy();
        List<Provenance.Task> steps = reached.path().steps();
        if (steps.size() <= 1) {
            String sel = g.rootSelector(a.name());
            return "declared " + (sel == null ? a.version() : sel) + " in jk.toml";
        }
        Provenance.Task parent = steps.get(steps.size() - 2);
        Lockfile.Artifact pa = g.artifact(parent.module());
        String sel = pa == null ? null : edges.declared(pa, a);
        String by = LockGraph.ga(parent.module()) + "@" + parent.version();
        if (sel == null || sel.isBlank()) return "a dependency of " + by;
        if (sel.equals(a.version())) return "declared " + sel + " by " + by;
        return "declared " + sel + " by " + by + "; resolved to " + a.version() + ", " + pickedAs(reached, lock);
    }

    /**
     * Whose version a class path has: its own resolution's, or main's where the tests' own resolution
     * came to another, since the tests run against what main was built with ({@link LockView}).
     */
    static String pickedAs(Reached reached, Lockfile lock) {
        Lockfile.Artifact row = reached.row();
        boolean mains = reached.graph().rootedIn(Scope.TEST) && row.inAnyScope(LockView.MAIN);
        String own = !mains
                ? null
                : lock.artifacts().stream()
                        .filter(other -> other.name().equals(row.name())
                                && !other.version().equals(row.version())
                                && other.inAnyScope(TESTS))
                        .map(Lockfile.Artifact::version)
                        .findFirst()
                        .orElse(null);
        return own == null
                ? "the version the whole graph agrees on"
                : "the version main has; the tests' own dependencies alone come to " + own;
    }

    private static final Set<Scope> TESTS = Set.of(Scope.TEST, Scope.TEST_DEV);

    // ---- deps/outdated -----------------------------------------------------------------------

    /** Asks for each version list kept from before now again: the verb's answer is what is published now. */
    Map<String, Object> outdated(Map<String, Object> p) throws Exception {
        return MavenMetadataCache.withRevalidation(Clock.SYSTEM.instant(), () -> published(p));
    }

    private Map<String, Object> published(Map<String, Object> p) throws Exception {
        List<Object> out = new ArrayList<>();
        List<String> only = J.strs(p, "packages");
        List<String> unknown = new ArrayList<>(only);
        Unasked unasked = new Unasked(J.bool(p, "offline"));
        for (String id : J.strs(p, "members")) {
            Members.Member m = member(id);
            Resolutions.Resolved r = resolved(m, p);
            JkBuild eff = resolutions.effective(m);
            List<LockGraph> paths = LockGraph.classPaths(eff, r.lock(), m.dir(), features(p));
            Map<String, IOException> stale = Collections.synchronizedMap(new LinkedHashMap<>());
            RepoGroup repos = resolutions.repositories(
                    m, (realm, refused, kept) -> stale.putIfAbsent(realm, new IOException(older(refused, kept))));
            List<Object> updates = updates(m, paths, repos, only, stale, unasked);
            out.add(J.obj("member", id, "pack", "java", "updates", updates));
            if (!unknown.isEmpty()) {
                List<DeclaredPlaces.Place> places = new DeclaredPlaces(m).all();
                unknown.removeIf(q -> known(q, eff, r.lock(), places));
            }
        }
        return J.obj(
                "members",
                out,
                "diagnostics",
                unasked.diagnostics(),
                "unknown",
                unknown.isEmpty() ? null : new ArrayList<Object>(unknown));
    }

    /**
     * Whether {@code jk update}'s {@code query} names anything of a member's: a row of its lock, a
     * version written in its manifests or the plugin table that holds one, a plugin, or a dependency
     * with no version to move (a git repository, a directory, a member of the workspace), by its key.
     */
    static boolean known(String query, JkBuild eff, Lockfile lock, List<DeclaredPlaces.Place> places) {
        if (lock.artifacts().stream().anyMatch(a -> matches(a, query))) return true;
        for (DeclaredPlaces.Place q : places) {
            Coordinate at = Coordinate.ofModule(q.module(), "0");
            if (query.equals(q.plugin()) || matches(at.group(), at.artifact(), query)) return true;
        }
        if (eff.plugins().stream().anyMatch(d -> Resolutions.names(d, query))) return true;
        return eff.dependencies().byScope().values().stream()
                .flatMap(List::stream)
                .anyMatch(d -> (d.isGit() || d.isPath() || d.isWorkspace()) && query.equals(d.library()));
    }

    /**
     * What {@code m} declares that has a newer release, {@code only} those named (none: all). One that
     * the processors have at a version of their own is judged by that too, in a row of its own scope.
     */
    static List<Object> updates(
            Members.Member m,
            List<LockGraph> paths,
            RepoGroup repos,
            List<String> only,
            Map<String, IOException> stale,
            Unasked unasked)
            throws IOException, InterruptedException {
        List<Object> updates = new ArrayList<>();
        List<DeclaredPlaces.Place> places = new DeclaredPlaces(m).all();
        Set<String> asked = new HashSet<>();
        RootReader<InterruptedException> judge = (g, root) -> {
            Lockfile.Artifact a = g.artifact(root);
            if (a == null || !only.isEmpty() && only.stream().noneMatch(q -> matches(a, q))) return;
            asked.add(LockGraph.ga(root));
            Coordinate at = Coordinate.of(a.moduleGroup(), a.moduleArtifact(), a.version());
            Newer newer = newer(repos, at, stale, unasked);
            // What the manifests write no version for (a git source, a BOM's own) has none to move.
            boolean written = places.stream()
                    .anyMatch(q -> q.module().equals(LockGraph.ga(root))
                            && (q.scope() == Scope.MANAGED || g.rootedIn(q.scope())));
            if (newer != null) updates.add(update(at, newer, scopes(a), written ? g.rootSelector(root) : null, null));
        };
        eachRoot(paths, judge);
        // A platform is no row of the lock: its version is the one written, where it is exact.
        for (DeclaredPlaces.Place q : places) {
            if (!(q.selector() instanceof VersionSelector.Exact exact) || !asked.add(q.module())) continue;
            Coordinate at = Coordinate.ofModule(q.module(), exact.version());
            boolean named = only.isEmpty()
                    || only.stream().anyMatch(o -> o.equals(q.plugin()) || matches(at.group(), at.artifact(), o));
            Newer newer = named ? newer(repos, at, stale, unasked) : null;
            if (newer != null) updates.add(update(at, newer, "platform", exact.version(), q.plugin()));
        }
        return updates;
    }

    /** The newest release after a version, and the newest on its major, null when that is none. */
    private record Newer(String latest, @Nullable String compatible) {}

    /** What the repositories list after {@code at}; null when it is the newest. */
    private static @Nullable Newer newer(
            RepoGroup repos, Coordinate at, Map<String, IOException> stale, Unasked unasked)
            throws InterruptedException {
        String pkg = "maven:" + at.group() + ":" + at.artifact();
        stale.clear();
        RepoGroup.Listing listing = repos.listing(at);
        List<String> versions = listing.versions();
        boolean none = versions.isEmpty();
        listing.silent().forEach((repo, s) -> unasked.add(repo.name(), s.why(), pkg, none && !s.dispensable()));
        stale.forEach((repo, why) -> unasked.add(repo, why, pkg, false));
        String latest = newest(versions, null);
        if (latest == null || Versions.compare(latest, at.version()) <= 0) return null;
        String compatible = newest(versions, major(at.version()));
        return new Newer(
                latest, compatible != null && Versions.compare(compatible, at.version()) > 0 ? compatible : null);
    }

    private static Map<String, Object> update(
            Coordinate at, Newer newer, String scope, @Nullable String selector, @Nullable String table) {
        return J.obj(
                "package",
                "maven:" + at.group() + ":" + at.artifact(),
                "current",
                at.version(),
                "latest",
                newer.latest(),
                "compatible",
                newer.compatible(),
                "scope",
                scope,
                "direct",
                true,
                "selector",
                selector,
                "table",
                table);
    }

    /** Why a list asked for now was answered from the one kept at {@code kept}. */
    private static String older(IOException refused, Instant kept) {
        return refused.getMessage() + "; its list of " + kept.truncatedTo(ChronoUnit.MINUTES) + " answered";
    }

    /**
     * The repositories {@code deps/outdated} could not ask, one diagnostic each: an error when that
     * left a package with no version list at all, a warning when another repository or an older copy
     * of the list answered, when the package can do without the repository, or when the asker is
     * offline and so asked for none.
     */
    static final class Unasked {

        /** How many packages a message names before it counts them; its data lists every one. */
        private static final int NAMED = 3;

        private record Silence(IOException why, Set<String> packages, Set<String> unlisted) {}

        private final boolean offline;
        private final Map<String, Silence> silences = new LinkedHashMap<>();

        Unasked(boolean offline) {
            this.offline = offline;
        }

        void add(String repository, IOException why, String pkg, boolean unlisted) {
            Silence s = silences.computeIfAbsent(repository, r -> new Silence(why, new TreeSet<>(), new TreeSet<>()));
            s.packages().add(pkg);
            if (unlisted && !offline && Errors.inChain(why, OfflineException.class) == null) {
                s.unlisted().add(pkg);
            }
        }

        List<Object> diagnostics() {
            List<Object> out = new ArrayList<>();
            silences.forEach((repository, s) -> {
                List<String> all = List.copyOf(s.packages());
                String named = all.size() <= NAMED
                        ? String.join(", ", all)
                        : String.join(", ", all.subList(0, NAMED)) + " and " + (all.size() - NAMED) + " more";
                out.add(J.obj(
                        "severity",
                        s.unlisted().isEmpty() ? "warning" : "error",
                        "code",
                        "java:unanswered",
                        "message",
                        "repository " + repository + " could not be asked for newer versions of " + named + ": "
                                + s.why().getMessage(),
                        "data",
                        J.obj("repository", repository, "packages", all)));
            });
            return out;
        }
    }

    /** The first numeric segment of a Maven version, or null when it has none. */
    static @Nullable String major(String version) {
        String core = Versions.numericCore(version);
        int dot = core.indexOf('.');
        String m = dot < 0 ? core : core.substring(0, dot);
        return m.isEmpty() ? null : m;
    }

    /** The newest stable version of {@code versions} (on {@code major} when given), or null. */
    static @Nullable String newest(List<String> versions, @Nullable String major) {
        String best = null;
        for (String v : versions) {
            if (!Versions.isStable(v)) continue;
            if (major != null && !major.equals(major(v))) continue;
            if (best == null || Versions.compare(v, best) > 0) best = v;
        }
        return best;
    }

    // ---- deps/edit ---------------------------------------------------------------------------

    /** A neutral or jk scope word as jk's scope ("main" when none). */
    static Scope scope(@Nullable String word) {
        if (word == null || word.isBlank()) return Scope.MAIN;
        try {
            return Scope.fromCanonical(word.toLowerCase(Locale.ROOT));
        } catch (IllegalArgumentException e) {
            throw new Rpc.Failure(
                    Rpc.INVALID_PARAMS,
                    "no dependency scope " + word
                            + " (main, test, runtime, provided, processor, test-processor, platform, dev, test-dev, export)");
        }
    }

    /** A package as the manifest spells it: the catalog name, group and artifact; the version when the spelling has one. */
    record Named(
            String name,
            String group,
            String artifact,
            @Nullable String version) {}

    static Named named(String spelled, LibraryCatalog catalog) {
        String s = spelled.startsWith("maven:") ? spelled.substring("maven:".length()) : spelled;
        String version = null;
        int at = s.indexOf('@');
        if (at >= 0) {
            version = s.substring(at + 1);
            s = s.substring(0, at);
        }
        String[] parts = s.split(":");
        if (parts.length >= 2) {
            if (parts.length >= 3 && version == null) version = parts[2];
            String group = parts[0];
            String artifact = parts[1];
            // The catalog's name when it maps one to this group:artifact, as jk add writes it.
            for (String candidate : List.of(artifact, JkBuildEditor.handleFor(artifact))) {
                var hit = catalog.lookup(candidate);
                if (hit.isPresent()
                        && hit.get().group().equals(group)
                        && hit.get().artifact().equals(artifact)) {
                    return new Named(candidate, group, artifact, version);
                }
            }
            return new Named(JkBuildEditor.handleFor(artifact), group, artifact, version);
        }
        var hit = catalog.lookup(s);
        if (hit.isEmpty()) {
            throw new Rpc.Failure(
                    Rpc.INVALID_PARAMS, "no library named " + s + " in jk's catalog: write it as group:artifact");
        }
        return new Named(s, hit.get().group(), hit.get().artifact(), version);
    }

    /** Refuses a member of this workspace: it is declared by its name, not by a version. */
    private void refuseSibling(Members.Member m, String spelled) {
        String s = spelled.startsWith("maven:") ? spelled.substring("maven:".length()) : spelled;
        if (s.indexOf('@') >= 0) s = s.substring(0, s.indexOf('@'));
        for (Members.Member other : members.all().values()) {
            Project p = other.build().project();
            if (other.id().equals(m.id())) continue;
            if (!s.equals(p.name()) && !s.equals(p.group() + ":" + p.name())) continue;
            throw new Rpc.Failure(
                    Rpc.INVALID_PARAMS,
                    p.name() + " is a member of this workspace: write " + p.name() + ".workspace = true under"
                            + " [java.dependencies] in " + m.dir().resolve(ManifestNames.MANIFEST));
        }
    }

    /** The manifest's new text; refused over a lock the relock after it would refuse. */
    Map<String, Object> edit(Map<String, Object> p) throws Exception {
        Resolutions.locks(p);
        Members.Member m = member(J.str(p, "member", "."));
        if (J.bool(p, "update")) return move(m, J.maps(p, "add"));
        Path toml = m.dir().resolve(ManifestNames.MANIFEST);
        String content = Files.readString(toml, StandardCharsets.UTF_8);
        LibraryCatalog catalog = LibraryCatalog.forProject(m.dir());
        List<Object> declared = new ArrayList<>();
        RepoGroup repos = null;
        for (Map<String, Object> add : J.maps(p, "add")) {
            refuseSibling(m, J.str(add, "package", ""));
            Named n;
            try {
                n = named(J.str(add, "package", ""), catalog);
            } catch (Rpc.Failure unknown) {
                // A short name the catalog here lacks: fetch the library registry, then ask again.
                if (!LibraryRegistry.ensure(J.bool(p, "offline"))) throw unknown;
                catalog = LibraryCatalog.forProject(m.dir());
                n = named(J.str(add, "package", ""), catalog);
            }
            Scope scope = scope(J.str(add, "scope"));
            String version = J.str(add, "version");
            if (version == null || version.isBlank()) version = n.version();
            if (version == null || version.isBlank() || version.equals("latest")) {
                if (repos == null) repos = resolutions.repositories(m);
                try {
                    version = StableVersions.newest(repos, n.group(), n.artifact());
                } catch (IOException e) {
                    throw new Rpc.Failure(Rpc.INVALID_PARAMS, Errors.text(e));
                }
            }
            String table = scope.tomlTable();
            try {
                content = JkBuildEditor.addDependency(
                        content, scope, n.name(), n.group(), n.artifact(), version, null, catalog);
            } catch (IllegalStateException present) {
                // Declared already: the version is what changes.
                if (!JkBuildEditor.versionWritten(content, table, n.name())) {
                    throw new Rpc.Failure(
                            Rpc.INVALID_PARAMS,
                            n.name() + " in [" + table + "] of " + toml + " writes no version of its own: change it"
                                    + " where it is written (the workspace's jk.toml, a BOM, a git source)");
                }
                content = JkBuildEditor.setDependencyVersion(content, scope, n.name(), version);
            }
            declared.add(n.name() + " = " + version + " (" + n.group() + ":" + n.artifact() + ") in [" + table + "]");
        }
        for (String rm : J.strs(p, "remove")) {
            Named n = rm.indexOf(':') >= 0 ? named(rm, catalog) : new Named(rm, "", "", null);
            String done = null;
            for (Scope scope : Scope.values()) {
                if (scope == Scope.PLUGIN) continue;
                String table = scope.tomlTable();
                try {
                    content = JkBuildEditor.removeDependency(content, scope, n.name());
                    done = table;
                    break;
                } catch (IllegalStateException absent) {
                    // not in this table
                }
            }
            if (done == null) throw new Rpc.Failure(Rpc.INVALID_PARAMS, m.name() + " declares no dependency " + rm);
            declared.add("removed " + n.name() + " from [" + done + "]");
        }
        // The result must still read as the member's model, as jk's editor checks its own writes.
        JkBuildParser.parseLocal(content, toml);
        return J.obj("edits", J.list(J.obj("file", toml.toString(), "text", content)), "declared", declared);
    }

    static boolean processors(Scope scope) {
        return LockView.PROCESSOR.contains(scope);
    }

    /**
     * An update's edits: each package's version where it is written for {@code m}, its own manifest,
     * the workspace's or a plugin's table. An exact version alone is a pin; a range moves on the relock.
     * A version already there changes nothing and is not said to have moved. A change names the scopes of
     * the row it is about ({@code processor}, {@code main,test}): the processors' version of a package
     * and that of the other class paths move apart.
     */
    private static Map<String, Object> move(Members.Member m, List<Map<String, Object>> moves) throws IOException {
        DeclaredPlaces places = new DeclaredPlaces(m);
        List<DeclaredPlaces.Place> all = places.all();
        Map<Path, String> changed = new LinkedHashMap<>();
        List<Object> declared = new ArrayList<>();
        Set<String> moved = new TreeSet<>();
        for (Map<String, Object> move : moves) {
            String pkg = J.str(move, "package", "");
            String version = J.str(move, "version", "");
            Set<Boolean> sides = new HashSet<>();
            for (String scope : J.str(move, "scope", "").split(",")) sides.add(processors(scope(scope)));
            for (DeclaredPlaces.Place at : all) {
                if (!pkg.equals("maven:" + at.module()) || !(at.selector() instanceof VersionSelector.Exact)) continue;
                if (at.scope() != Scope.MANAGED && !sides.contains(processors(at.scope()))) continue;
                String before = places.text(at.file());
                String after = JkBuildEditor.setDependencyVersion(before, at.table(), at.key(), version);
                if (after.equals(before)) continue;
                places.texts().put(at.file(), after);
                changed.put(at.file(), after);
                moved.add(pkg);
                declared.add(at.key() + " = " + version + " (" + at.module() + ") in [" + at.table() + "]"
                        + (places.shared(at) ? ", for every member that uses it" : ""));
            }
        }
        List<Object> edits = new ArrayList<>();
        changed.forEach((file, text) -> edits.add(J.obj("file", file.toString(), "text", text)));
        return J.obj("edits", edits, "declared", declared, "changed", List.copyOf(moved));
    }
}
