// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.JkBuildEditor;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.FeatureSelection;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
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
import java.util.ArrayList;
import java.util.HashSet;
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
 * [dependencies]} in a jk workspace's), with jk's library catalog and {@link StableVersions} for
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
        Object text = J.map(J.map(p, "lock"), "members").get(m.id());
        return resolutions.resolveMember(
                m,
                text instanceof String s ? s : null,
                text instanceof String ? "frozen" : "lock",
                J.bool(p, "offline"));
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
            LockGraph g = LockGraph.of(resolutions.effective(m), r.lock(), m.dir(), features(p));
            List<Object> roots = new ArrayList<>();
            Set<String> seen = new HashSet<>();
            for (String root : new TreeSet<>(g.declaredRoots()))
                roots.add(node(g, root, g.rootSelector(root), seen, 0));
            out.add(J.obj("member", id, "pack", "java", "tree", roots));
        }
        return J.obj("members", out);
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
        if (!seen.add(LockGraph.stripVersion(module)) || depth > 64) {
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
            LockGraph g = LockGraph.of(eff, r.lock(), m.dir(), features(p));
            EdgeSelectors edges = null;
            List<Object> paths = new ArrayList<>();
            for (Lockfile.Artifact a : r.lock().artifacts()) {
                if (!matches(a, query)) continue;
                for (Provenance.Path path : Provenance.pathsTo(g, a.name())) {
                    List<Object> chain = new ArrayList<>();
                    for (Provenance.Task t : path.steps()) chain.add(pkg(t.module()) + "@" + t.version());
                    if (edges == null)
                        edges = new EdgeSelectors(resolutions.repositories(eff, JkStores.storeCas()), r.lock());
                    paths.add(J.obj("chain", chain, "scope", scopes(a), "rule", rule(g, edges, path, a)));
                }
            }
            if (!paths.isEmpty()) out.add(J.obj("member", id, "pack", "java", "paths", paths));
        }
        return J.obj("members", out);
    }

    /** Whether lock row {@code a} is what {@code query} names: maven:g:a, g:a, or the artifact alone. */
    static boolean matches(Lockfile.Artifact a, String query) {
        String q = query.startsWith("maven:") ? query.substring("maven:".length()) : query;
        int at = q.indexOf('@');
        if (at >= 0) q = q.substring(0, at);
        String ga = a.moduleGroup() + ":" + a.moduleArtifact();
        return q.equals(ga) || (q.indexOf(':') < 0 && q.equals(a.moduleArtifact()));
    }

    /**
     * Why {@code a} has its version on {@code path}, as {@code jk why} says it: pinned by a
     * platform; declared by the manifest; else the selector its parent's POM declares, and the
     * version the resolution picked when the selector named another.
     */
    private static String rule(LockGraph g, EdgeSelectors edges, Provenance.Path path, Lockfile.Artifact a) {
        if (a.pinnedBy() != null && !a.pinnedBy().isBlank()) return "pinned by " + a.pinnedBy();
        List<Provenance.Task> steps = path.steps();
        if (steps.size() <= 1) {
            String sel = g.rootSelector(a.name());
            String reason = g.addedReason(a.name());
            if (sel == null && reason != null) return reason;
            return "declared " + (sel == null ? a.version() : sel) + " in jk.toml";
        }
        Provenance.Task parent = steps.get(steps.size() - 2);
        Lockfile.Artifact pa = g.artifact(parent.module());
        String sel = pa == null ? null : edges.declared(pa, a);
        String by = LockGraph.ga(parent.module()) + "@" + parent.version();
        if (sel == null || sel.isBlank()) return "a dependency of " + by;
        if (sel.equals(a.version())) return "declared " + sel + " by " + by;
        return "declared " + sel + " by " + by + "; resolved to " + a.version()
                + ", the version the whole graph agrees on";
    }

    // ---- deps/outdated -----------------------------------------------------------------------

    Map<String, Object> outdated(Map<String, Object> p) throws Exception {
        List<Object> out = new ArrayList<>();
        for (String id : J.strs(p, "members")) {
            Members.Member m = member(id);
            Resolutions.Resolved r = resolved(m, p);
            JkBuild eff = resolutions.effective(m);
            LockGraph g = LockGraph.of(eff, r.lock(), m.dir(), features(p));
            RepoGroup repos = resolutions.repositories(eff, JkStores.storeCas());
            List<Object> updates = new ArrayList<>();
            for (String root : new TreeSet<>(g.declaredRoots())) {
                Lockfile.Artifact a = g.artifact(root);
                if (a == null || a.git() != null) continue;
                List<String> versions;
                try {
                    versions = repos.availableVersions(Coordinate.of(a.moduleGroup(), a.moduleArtifact(), a.version()));
                } catch (IOException e) {
                    continue; // a repository that cannot list it: nothing to say about it
                }
                String latest = newest(versions, null);
                String compatible = newest(versions, major(a.version()));
                if (latest == null || Versions.compare(latest, a.version()) <= 0) continue;
                updates.add(J.obj(
                        "package", pkg(root),
                        "current", a.version(),
                        "latest", latest,
                        "compatible",
                                compatible != null && Versions.compare(compatible, a.version()) > 0 ? compatible : null,
                        "scope", scopes(a),
                        "direct", true,
                        "selector", g.rootSelector(root)));
            }
            out.add(J.obj("member", id, "pack", "java", "updates", updates));
        }
        return J.obj("members", out);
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

    /** The table a member's manifest keeps {@code scope}'s dependencies in. */
    static String table(Members.Member m, Scope scope) {
        // A jk workspace member's manifest is jk's own flat format; jkd's puts them under [java].
        return m.javaWorkspace() ? scope.tomlSection() : ManifestTranslation.PACK + "." + scope.tomlSection();
    }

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

    Map<String, Object> edit(Map<String, Object> p) throws Exception {
        Members.Member m = member(J.str(p, "member", "."));
        Path toml = m.dir().resolve(ManifestNames.MANIFEST);
        String content = Files.readString(toml, StandardCharsets.UTF_8);
        LibraryCatalog catalog = LibraryCatalog.forProject(m.dir());
        List<Object> declared = new ArrayList<>();
        RepoGroup repos = null;
        for (Map<String, Object> add : J.maps(p, "add")) {
            Named n;
            try {
                n = named(J.str(add, "package", ""), catalog);
            } catch (Rpc.Failure unknown) {
                // A short name the catalog here lacks: fetch the library registry, then ask again.
                if (!LibraryRegistry.fetch(J.bool(p, "offline"))) throw unknown;
                catalog = LibraryCatalog.forProject(m.dir());
                n = named(J.str(add, "package", ""), catalog);
            }
            Scope scope = scope(J.str(add, "scope"));
            String version = J.str(add, "version");
            if (version == null || version.isBlank()) version = n.version();
            if (version == null || version.isBlank() || version.equals("latest")) {
                if (repos == null) repos = resolutions.repositories(resolutions.effective(m), JkStores.storeCas());
                version = StableVersions.newest(repos, n.group(), n.artifact());
            }
            String table = table(m, scope);
            try {
                content = JkBuildEditor.addDependency(
                        content, scope, table, n.name(), n.group(), n.artifact(), version, null, catalog);
            } catch (IllegalStateException present) {
                // Declared already: the version is what changes.
                content = JkBuildEditor.setDependencyVersion(content, table, n.name(), version);
            }
            declared.add(n.name() + " = " + version + " (" + n.group() + ":" + n.artifact() + ") in [" + table + "]");
        }
        for (String rm : J.strs(p, "remove")) {
            Named n = rm.indexOf(':') >= 0 ? named(rm, catalog) : new Named(rm, "", "", null);
            String done = null;
            for (Scope scope : Scope.values()) {
                if (scope == Scope.PLUGIN) continue;
                String table = table(m, scope);
                try {
                    content = JkBuildEditor.removeDependency(content, scope, table, n.name());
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
        JkBuildParser.parseLocal(m.javaWorkspace() ? content : ManifestTranslation.toFlat(content, false), toml);
        return J.obj("edits", J.list(J.obj("file", toml.toString(), "text", content)), "declared", declared);
    }
}
