// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.LeftOut;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.resolver.EdgeSelectors;
import java.io.IOException;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Where an exclusion of an imported Maven module leaves something out in Maven and not in jk, or
 * the reverse. Maven takes each library once, where it is nearest the project (the one declared first
 * at the same depth), and what is excluded on the way there is out, whatever other path brings it. In
 * jk, as in Gradle, a library is out only when every path to it excludes it. So Maven's choice is
 * made again here over the module's lock, and what it leaves out is excluded from every dependency
 * that brings it.
 */
final class MavenMediation {

    /** The tables whose dependencies Maven puts in the one graph of a module. */
    private static final List<Scope> GRAPH =
            List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.TEST);

    /** Those a module passes on. */
    private static final List<Scope> PASSED = List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME);

    /** Those of the tests' class path that do not ship. */
    private static final List<Scope> BESIDE = List.of(Scope.TEST, Scope.PROVIDED);

    private final Members.Member m;
    private final Module now;
    private final Module imported;
    private final Lockfile lock;
    private final EdgeSelectors edges;
    private final Map<String, Module> modules;
    private final Map<String, List<String>> declared;

    private final Map<String, Lockfile.Artifact> rows = new LinkedHashMap<>();
    private final Set<String> locked = new HashSet<>();
    private final Map<String, List<String>> managed = new LinkedHashMap<>();

    /** The libraries Maven has, and those an exclusion took off the way it went. */
    private final Set<String> reached = new LinkedHashSet<>();

    private final Set<String> left = new LinkedHashSet<>();

    /** What Maven has and {@link #lock} has not. */
    private final Set<String> absent = new LinkedHashSet<>();

    /**
     * {@code modules} are the members by id as they were imported, before any exclusion was added:
     * Maven sees none of those. {@code declared} is the {@code group:artifact} of what each member's
     * POM declares, in its order: the manifest has its tables sorted.
     */
    MavenMediation(
            Members.Member m,
            Lockfile lock,
            EdgeSelectors edges,
            Map<String, Module> modules,
            Map<String, List<String>> declared)
            throws IOException {
        this.m = m;
        this.now = Module.of(m);
        this.imported = modules.getOrDefault(m.id(), now);
        this.lock = lock;
        this.edges = edges;
        this.modules = modules;
        this.declared = declared;
    }

    /** A member with its tables read as {@code jk lock} reads them, and the ids of the siblings they name by handle. */
    record Module(Members.Member member, JkBuild build, Map<String, String> siblings) {

        static Module of(Members.Member m) throws IOException {
            Map<String, String> siblings = new LinkedHashMap<>();
            m.siblings()
                    .values()
                    .forEach(of -> of.forEach(s -> siblings.put(s.declared().library(), s.id())));
            JkBuild build = JkBuildParser.parse(m.dir().resolve(ManifestNames.MANIFEST));
            if (!m.assetSiblings().isEmpty()) {
                // A front end is on no class path to compare: the member's model has none.
                Set<String> held = new HashSet<>();
                m.build().dependencies().byScope().values().forEach(of -> of.forEach(d -> held.add(d.library())));
                build = LeftOut.dependencies(build, d -> !held.contains(d.library()), new ArrayList<>());
            }
            return new Module(m, build, siblings);
        }

        String name() {
            return member.group() + ":" + member.name();
        }
    }

    /** A library or member on Maven's way: its {@code key} there, and one of the two it is. */
    private record Node(
            String key,
            String module,
            Lockfile.@Nullable Artifact row,
            @Nullable Module member,
            List<String> exclusions) {}

    /** Writes the exclusions {@code m} needs to have what Maven has, a line for each, and one for what jk leaves out. */
    List<String> settle() throws IOException {
        walk();
        List<String> out = new ArrayList<>();
        left.removeAll(reached);
        Set<String> written = new LinkedHashSet<>();
        for (List<Scope> tables : List.of(PASSED, BESIDE)) {
            left.removeAll(written);
            for (Scope scope : tables) {
                for (Dependency d : now.build().dependencies().of(scope)) {
                    if (left.isEmpty() || d.impliedBy() != null) continue;
                    List<String> brings = brings(scope, d);
                    if (brings.isEmpty()) continue;
                    ImportNearest.exclude(m, scope, d, brings);
                    written.addAll(brings);
                    out.add(m.name() + ": " + d.library() + " excludes " + String.join(", ", brings)
                            + ", which the POM excludes from what Maven takes first: Maven then has none of it,"
                            + " whatever else brings it");
                }
            }
        }
        absent.removeAll(left);
        if (!absent.isEmpty())
            out.add(m.name() + ": Maven has " + String.join(", ", absent)
                    + ", which it meets before the exclusion that leaves it out of jk's. Declare it to have it");
        return out;
    }

    /** Maven's way through the graph: breadth first, in the order declared, each library once. */
    private void walk() throws IOException {
        for (Lockfile.Artifact row : lock.artifacts()) {
            rows.putIfAbsent(EdgeSelectors.key(row), row);
            locked.add(row.moduleGroup() + ":" + row.moduleArtifact());
        }
        List<Module> tables = new ArrayList<>(List.of(imported));
        Module root = modules.get(".");
        if (root != null && root != imported) tables.add(root);
        for (Module t : tables) {
            for (Dependency d : t.build().dependencies().of(Scope.MANAGED)) manage(d.module(), d.exclusions());
            for (Dependency d : t.build().dependencies().of(Scope.PLATFORM)) {
                if (d.version() instanceof VersionSelector.Exact at)
                    edges.managedExclusions(d.module(), at.version()).forEach(this::manage);
            }
        }
        Set<String> taken = new LinkedHashSet<>();
        ArrayDeque<Node> queue = new ArrayDeque<>();
        for (Node n : below(imported, GRAPH, d -> true, List.of())) if (taken.add(n.key())) queue.add(n);
        while (!queue.isEmpty()) {
            Node at = queue.remove();
            reached.add(at.module());
            for (Node n : below(at)) {
                if (EdgeSelectors.excludes(at.exclusions(), n.module())) left.add(n.module());
                else if (taken.add(n.key())) queue.add(n);
            }
        }
    }

    /** What of {@link #left} some path of {@code d} brings: jk has each that one does. */
    private List<String> brings(Scope scope, Dependency d) {
        Set<String> out = new LinkedHashSet<>();
        Set<List<Object>> seen = new HashSet<>();
        ArrayDeque<Node> queue = new ArrayDeque<>(below(now, List.of(scope), d::equals, List.of()));
        while (!queue.isEmpty()) {
            Node at = queue.remove();
            if (at.row() != null && left.contains(at.module())) out.add(at.module());
            for (Node n : below(at)) {
                if (EdgeSelectors.excludes(at.exclusions(), n.module())) continue;
                // Two ways to a library differ in nothing but what of the libraries asked about each lets through.
                List<String> shut = left.stream()
                        .filter(l -> EdgeSelectors.excludes(n.exclusions(), l))
                        .toList();
                if (seen.add(List.of(n.key(), shut))) queue.add(n);
            }
        }
        return List.copyOf(out);
    }

    private List<Node> below(Node at) {
        if (at.member() != null) return below(at.member(), PASSED, d -> !d.optional(), at.exclusions());
        return at.row() != null ? below(at.row(), at.exclusions()) : List.of();
    }

    private void manage(String module, List<String> exclusions) {
        if (!exclusions.isEmpty()) managed.putIfAbsent(module, exclusions);
    }

    /** What the entries {@code taken} of {@code of}'s tables bring under {@code above}, in the order its POM declares them. */
    private List<Node> below(Module of, List<Scope> tables, Predicate<Dependency> taken, List<String> above) {
        List<Node> out = new ArrayList<>();
        for (Scope scope : tables) {
            for (Dependency d : of.build().dependencies().of(scope)) {
                if (d.impliedBy() != null || !taken.test(d)) continue;
                List<String> exclusions = with(d.exclusions(), above, of == now || of == imported ? "" : d.module());
                Module sibling = modules.get(of.siblings().getOrDefault(d.library(), ""));
                if (sibling != null) {
                    String module = sibling.name();
                    out.add(new Node(module + " " + d.kind(), module, null, sibling, exclusions));
                } else {
                    Lockfile.Artifact row = rows.get(d.packageKey());
                    if (row != null) out.add(new Node(d.packageKey(), d.module(), row, null, exclusions));
                    else if (!EdgeSelectors.excludes(above, d.module()) && !locked.contains(d.module()))
                        absent.add(d.module());
                }
            }
        }
        List<String> order = declared.getOrDefault(of.member().id(), List.of());
        out.sort(Comparator.comparingInt(n -> {
            int at = order.indexOf(n.module());
            return at < 0 ? order.size() : at;
        }));
        return out;
    }

    /** What the POM of {@code of} brings under {@code above}, in its order. */
    private List<Node> below(Lockfile.Artifact of, List<String> above) {
        List<Node> out = new ArrayList<>();
        for (Pom.Dep d : edges.brought(of)) {
            String key = EdgeSelectors.key(d);
            Lockfile.Artifact row = rows.get(key);
            boolean excluded = EdgeSelectors.excludes(above, d.module());
            if (row == null && !excluded && EdgeSelectors.prunes(of, d.module())) absent.add(d.module());
            if (row == null && !excluded) continue;
            List<String> own = d.exclusions().stream()
                    .map(e -> e.groupId() + ":" + e.artifactId())
                    .toList();
            out.add(new Node(key, d.module(), row, null, with(own, above, d.module())));
        }
        return out;
    }

    private List<String> with(List<String> own, List<String> above, String module) {
        Set<String> out = new LinkedHashSet<>(above);
        out.addAll(own);
        out.addAll(managed.getOrDefault(module, List.of()));
        return List.copyOf(out);
    }
}
