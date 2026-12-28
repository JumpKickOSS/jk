// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.resolver.VersionSelectors;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * What {@code jk update} of some members leaves behind: a member it does not move runs its own version
 * of a package with the classes of a member it uses, now compiled against a newer one.
 *
 * @param testsOnly whether {@code member}'s tests alone run it
 * @param heldBy what keeps {@code member} at its version whatever an update of it moves, or null
 */
record Behind(
        String member,
        String pkg,
        String version,
        String uses,
        String moved,
        boolean testsOnly,
        @Nullable String heldBy) {

    /**
     * Each package a member of {@code hold} runs, or its tests do, older than a member running with it
     * now compiles against: one per member and package, the newest such version, of the nearest member.
     *
     * @param solved what this request resolved, by member
     * @param before the lock it began with, by member: only a version the request moved counts
     */
    static List<Behind> of(
            Set<String> hold, Members members, Map<String, Resolutions.Resolved> solved, Map<String, Lockfile> before) {
        List<Behind> out = new ArrayList<>();
        solved.forEach((id, r) -> {
            Members.Member m = members.get(id);
            if (m == null || !hold.contains(id)) return;
            Map<String, Behind> found = new LinkedHashMap<>();
            for (boolean tests : new boolean[] {false, true}) {
                Map<String, String> runs = new HashMap<>();
                for (Resolutions.Pkg k : tests ? r.testRuntime() : r.runtime()) runs.putIfAbsent(k.id(), k.version());
                for (Members.Member used :
                        beside(members, m, tests ? ClasspathResolver.TEST : ClasspathResolver.RUNTIME)) {
                    Resolutions.Resolved u = solved.get(used.id());
                    if (u == null || hold.contains(used.id())) continue;
                    for (Resolutions.Pkg k : u.compileMain()) {
                        String own = runs.get(k.id());
                        if (own == null || Versions.compare(own, k.version()) >= 0) continue;
                        if (rows(before.get(used.id()), k.id(), k.version())
                                .findAny()
                                .isPresent()) continue;
                        Behind other = found.get(k.id());
                        if (other == null || Versions.compare(other.moved(), k.version()) < 0) {
                            boolean testsOnly = tests && (other == null || other.testsOnly());
                            String by = heldBy(members, m, r.lock(), k.id(), own, k.version());
                            found.put(k.id(), new Behind(id, k.id(), own, used.id(), k.version(), testsOnly, by));
                        }
                    }
                }
            }
            out.addAll(found.values());
        });
        return out;
    }

    /**
     * The members on {@code m}'s classpath of {@code scopes}, nearest first: those it takes in one of
     * them, and what these run with. One it takes for its annotation processors alone is not.
     */
    private static List<Members.Member> beside(Members members, Members.Member m, Set<Scope> scopes) {
        Set<Members.Member> out = new LinkedHashSet<>();
        List<Members.Member> queue = new ArrayList<>(taken(members, m, scopes));
        while (!queue.isEmpty()) {
            Members.Member next = queue.removeFirst();
            if (next.id().equals(m.id()) || !out.add(next)) continue;
            queue.addAll(taken(members, next, ClasspathResolver.RUNTIME));
        }
        return List.copyOf(out);
    }

    /** The members {@code m} takes in one of {@code scopes}. */
    private static List<Members.Member> taken(Members members, Members.Member m, Set<Scope> scopes) {
        List<Members.Member> out = new ArrayList<>();
        for (List<String> ids : List.of(m.mainSiblings(), m.providedSiblings(), m.testSiblings())) {
            for (String id : ids) {
                Members.Member s = members.get(id);
                if (s == null) continue;
                Set<Scope> in = new LinkedHashSet<>();
                m.build().dependencies().byScope().forEach((scope, deps) -> {
                    if (deps.stream().anyMatch(d -> d.isWorkspace() && s.name().equals(name(d)))) in.add(scope);
                });
                // One the graph reaches through a published artifact is declared in no scope.
                if (in.isEmpty())
                    in.add(
                            ids == m.mainSiblings()
                                    ? Scope.MAIN
                                    : ids == m.providedSiblings() ? Scope.PROVIDED : Scope.TEST);
                if (in.stream().anyMatch(scopes::contains)) out.add(s);
            }
        }
        return out;
    }

    private static String name(Dependency d) {
        String written = d.workspaceName();
        return written != null ? written : d.library();
    }

    /**
     * What keeps {@code m} at {@code version} of {@code pkg} though it is updated: a selector of its own
     * that does not take {@code moved}, a managed version or a BOM; null when nothing does. {@code jk
     * update} rewrites a pin of the member's own on its major.
     */
    private static @Nullable String heldBy(
            Members members, Members.Member m, Lockfile lock, String pkg, String version, String moved) {
        for (Map.Entry<Scope, List<Dependency>> e :
                m.build().dependencies().byScope().entrySet()) {
            if (e.getKey() == Scope.MANAGED || e.getKey() == Scope.PLATFORM) continue;
            for (Dependency d : e.getValue()) {
                if (d.isWorkspace()) {
                    Workspace.WorkspaceDependency shared =
                            members.root(m).workspaceDependencies().get(name(d));
                    if (shared == null || shared.version() == null) continue;
                    if (names(pkg, shared.group() + ":" + shared.artifact()) && !takes(shared.version(), moved))
                        return "the workspace's [workspace.java.dependencies] ("
                                + shared.version().raw() + ")";
                    continue;
                }
                if (d.isPlatformManaged() || !names(pkg, d.module())) continue;
                boolean rewritten = d.version() instanceof VersionSelector.Exact
                        && !m.id().startsWith("@")
                        && Objects.equals(Deps.major(version), Deps.major(moved));
                if (rewritten) return null;
                if (!takes(d.version(), moved))
                    return m.id() + "'s own jk.toml (" + d.version().raw() + ")";
            }
        }
        String by = rows(lock, pkg, version)
                .map(Lockfile.Artifact::pinnedBy)
                .filter(Objects::nonNull)
                .findFirst()
                .orElse(null);
        if (by == null || by.startsWith("features:") || by.startsWith("[")) return null;
        return by.startsWith("jk.toml:")
                ? "[java.managed-dependencies] " + by.substring("jk.toml:".length())
                : "the BOM " + by;
    }

    private static boolean takes(VersionSelector selector, String version) {
        return VersionSelectors.toVersionSet(selector).contains(version);
    }

    /** Whether {@code pkg}, as a resolution spells it, is of {@code ga}. */
    private static boolean names(String pkg, String ga) {
        return (pkg + ":").startsWith("maven:" + ga + ":");
    }

    private static Stream<Lockfile.Artifact> rows(@Nullable Lockfile lock, String pkg, String version) {
        if (lock == null) return Stream.empty();
        return lock.artifacts().stream()
                .filter(a -> a.version().equals(version) && names(pkg, a.moduleGroup() + ":" + a.moduleArtifact()));
    }

    /** The one warning of {@code all}, naming a few (its data has every one), or null for none. */
    static @Nullable Map<String, Object> warning(List<Behind> all) {
        if (all.isEmpty()) return null;
        Set<String> named = new TreeSet<>();
        Set<String> included = new TreeSet<>();
        Set<String> held = new LinkedHashSet<>();
        List<String> said = new ArrayList<>();
        List<Object> data = new ArrayList<>();
        for (Behind b : all) {
            String pkg = b.pkg().substring("maven:".length());
            if (b.heldBy() != null) held.add(pkg + " of " + b.member() + " is held by " + b.heldBy());
            else (b.member().startsWith("@") ? included : named).add(b.member());
            said.add(b.member() + " keeps " + pkg + " " + b.version() + " but uses " + b.uses()
                    + " as now compiled against " + b.moved());
            data.add(J.obj(
                    "member",
                    b.member(),
                    "package",
                    b.pkg(),
                    "version",
                    b.version(),
                    "uses",
                    b.uses(),
                    "moved",
                    b.moved(),
                    "testsOnly",
                    b.testsOnly(),
                    "heldBy",
                    b.heldBy()));
        }
        List<String> remedies = new ArrayList<>();
        if (!named.isEmpty()) remedies.add("`jk update -m " + String.join(",", named) + "` moves it too");
        // A project built from source is no member -m names.
        if (!included.isEmpty())
            remedies.add("`jk update` moves the projects built from source (" + String.join(", ", included) + ")");
        if (!held.isEmpty()) remedies.add(Resolutions.some(List.copyOf(held), 3) + ": raise it there");
        return J.obj(
                "severity",
                "warning",
                "code",
                "java:lock",
                "message",
                Resolutions.some(said, 3) + ": it, or its tests, can fail when run; " + String.join("; ", remedies),
                "data",
                J.obj("behind", data));
    }
}
