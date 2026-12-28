// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.WorkspaceClasspath;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.WorkspaceMerge;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumSet;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Random;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Small random workspaces, from a fixed seed, read by the pack and by a model that lists every path
 * of edges and applies the rules of {@code docs/user/java/dependencies.md} to each literally. For
 * every member and class path the two must agree on the members it holds ({@link Members#closure} and
 * the walk a lock's readers make, {@link WorkspaceClasspath#siblings}), on the packages the member's
 * lock is solved for ({@link Resolutions#applied}), their one version, and what is left out below
 * them. The model shares no code with either.
 */
class MemberPathsModelTest {

    private static final long SEED = 20261228L;
    private static final int WORKSPACES = 250;

    private static final List<Scope> TABLES = List.of(
            Scope.MAIN,
            Scope.MAIN,
            Scope.MAIN,
            Scope.EXPORT,
            Scope.RUNTIME,
            Scope.PROVIDED,
            Scope.TEST,
            Scope.DEV,
            Scope.TEST_DEV);

    /** The tables that say what a package of the member itself is, the first that has it first. */
    private static final List<Scope> OWN =
            List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.DEV, Scope.TEST_DEV, Scope.TEST);

    private static final Map<String, Set<Scope>> CLASS_PATHS = new LinkedHashMap<>(Map.of(
            "compile", ClasspathResolver.COMPILE_MAIN,
            "runtime", ClasspathResolver.RUNTIME,
            "run", ClasspathResolver.RUN,
            "test compile", ClasspathResolver.COMPILE_TEST,
            "test run", ClasspathResolver.TEST));

    private static final List<String> PACKAGES = List.of("p:a", "p:b", "q:c");

    /** What an exclusion may name below a package: the packages, and two only a repository's graph would hold. */
    private static final List<String> NAMED = List.of("p:a", "p:b", "q:c", "p:z", "r:z");

    private static final List<String> PATTERNS = List.of("p:a", "p:b", "q:c", "p:*", "*:z", "p:z", "*:c", "r:*");

    /** An entry of a table: a member's name, or a package's {@code group:artifact} and version. */
    private record Entry(Scope scope, String to, @Nullable String version, boolean optional, List<String> exclude) {
        boolean member() {
            return version == null;
        }

        /** What an exclusion names it by. */
        String module() {
            return member() ? "g:" + to : to;
        }

        String toml() {
            String target = member()
                    ? "workspace = true"
                    : "group = \"" + to.split(":")[0] + "\", name = \"" + to.split(":")[1] + "\", version = \""
                            + version + "\"";
            return (member() ? to : to.split(":")[1]) + " = { " + target + (optional ? ", optional = true" : "")
                    + (exclude.isEmpty()
                            ? ""
                            : ", exclude = ["
                                    + exclude.stream().map(e -> '"' + e + '"').collect(Collectors.joining(", ")) + "]")
                    + " }";
        }
    }

    /** A path from a member to {@code end}, whose edges between them exclude {@code excluded}. */
    private record Step(Entry end, int length, List<String> excluded) {}

    @Test
    void everyClassPathIsWhatItsPathsMakeIt(@TempDir Path dir) throws Exception {
        Random random = new Random(SEED);
        List<String> wrong = new ArrayList<>();
        for (int i = 0; i < WORKSPACES && wrong.size() < 3; i++) {
            Map<String, List<Entry>> workspace = workspace(random);
            List<String> at = check(Files.createDirectory(dir.resolve("w" + i)), workspace);
            if (!at.isEmpty()) wrong.add("workspace " + i + "\n" + written(workspace) + String.join("\n", at));
        }
        assertThat(wrong).isEmpty();
    }

    private static Map<String, List<Entry>> workspace(Random random) {
        Map<String, List<Entry>> out = new LinkedHashMap<>();
        int members = 2 + random.nextInt(5);
        for (int i = 0; i < members; i++) {
            Map<String, Entry> entries = new LinkedHashMap<>();
            for (int j = 0; j < i; j++) {
                if (random.nextInt(100) < 55) entry(random, "m" + j, null, entries);
                if (random.nextInt(100) < 10) entry(random, "m" + j, null, entries);
            }
            for (String p : PACKAGES) {
                if (random.nextInt(100) < 35) entry(random, p, random.nextBoolean() ? "1.0" : "2.0", entries);
                if (random.nextInt(100) < 5) entry(random, p, random.nextBoolean() ? "1.0" : "2.0", entries);
                if (random.nextInt(100) < 10)
                    entries.put("managed " + p, new Entry(Scope.MANAGED, p, "3.0", false, List.of()));
            }
            out.put("m" + i, List.copyOf(entries.values()));
        }
        return out;
    }

    private static void entry(Random random, String to, @Nullable String version, Map<String, Entry> entries) {
        Scope scope = TABLES.get(random.nextInt(TABLES.size()));
        Set<String> exclude = new TreeSet<>();
        if (random.nextInt(100) < 35) {
            for (int n = 1 + random.nextInt(2); n > 0; n--) {
                exclude.add(
                        random.nextInt(3) == 0
                                ? "g:m" + random.nextInt(5)
                                : PATTERNS.get(random.nextInt(PATTERNS.size())));
            }
        }
        entries.putIfAbsent(
                scope + " " + to, new Entry(scope, to, version, random.nextInt(100) < 15, List.copyOf(exclude)));
    }

    private static List<String> check(Path dir, Map<String, List<Entry>> workspace) throws Exception {
        Members members = read(dir, workspace);
        Resolutions resolutions = new Resolutions(members);
        List<String> wrong = new ArrayList<>();
        for (String id : workspace.keySet()) {
            Members.Member m = requireNonNull(members.get(id));
            WorkspaceMerge.Applied applied = resolutions.applied(m);
            JkBuild solved = applied.manifest();
            differ(
                    id + " versions that are no pin of its own",
                    unpinned(workspace.get(id), solved),
                    applied.carried(),
                    wrong);
            CLASS_PATHS.forEach((name, scopes) -> {
                String at = id + " " + name + " ";
                List<Step> paths = paths(workspace, id, scopes);
                differ(
                        at + "members",
                        members(paths),
                        names(members.closure(id, scopes).stream().map(Members.Member::id)),
                        wrong);
                WorkspaceClasspath.Siblings read = siblings(m, scopes);
                differ(
                        at + "members read from disk",
                        members(paths),
                        names(read.members().keySet().stream()
                                .map(d -> d.getFileName().toString())),
                        wrong);
                Set<String> brought = packages(paths(workspace, id, scopes));
                Set<String> own = new TreeSet<>();
                for (Entry e : workspace.get(id)) if (scopes.contains(e.scope())) own.add(e.to());
                brought.removeAll(own);
                differ(
                        at + "packages read from disk",
                        brought,
                        names(read.packages().stream().map(h -> h.declared().module())),
                        wrong);
                differ(at + "packages", expected(workspace, id, name, scopes), packages(solved, scopes), wrong);
            });
            for (String p : PACKAGES) versionAndExclusions(workspace, id, p, solved, wrong);
        }
        return wrong;
    }

    /** One that only the tests' run reaches is in the test table, so on the path the tests are compiled with. */
    private static Set<String> expected(
            Map<String, List<Entry>> workspace, String id, String classPath, Set<Scope> scopes) {
        Set<String> out = packages(paths(workspace, id, scopes));
        if (classPath.equals("test compile")) {
            Set<String> tests = packages(paths(workspace, id, ClasspathResolver.TEST));
            tests.removeAll(packages(paths(workspace, id, ClasspathResolver.RUNTIME)));
            for (Entry e : workspace.get(id)) if (e.scope() == Scope.RUNTIME) tests.remove(e.to());
            out.addAll(tests);
        }
        return out;
    }

    /**
     * The packages {@code solved} has that no table of the member but its tests' declares: a third
     * package may need a newer one than the sibling, or the tests, ask for.
     */
    private static Set<String> unpinned(List<Entry> entries, JkBuild solved) {
        Set<String> out = packages(solved, EnumSet.copyOf(OWN));
        for (Entry e : entries) if (OWN.contains(e.scope()) && e.scope() != Scope.TEST) out.remove(e.to());
        Set<Scope> main = EnumSet.copyOf(OWN);
        main.remove(Scope.TEST);
        Set<String> inMain = packages(solved, main);
        for (Entry e : entries) if (e.scope() == Scope.TEST && !inMain.contains(e.to())) out.remove(e.to());
        return out;
    }

    private static void versionAndExclusions(
            Map<String, List<Entry>> workspace, String id, String p, JkBuild solved, List<String> wrong) {
        Entry own = null;
        for (Scope scope : OWN) {
            for (Entry e : workspace.get(id)) if (own == null && e.scope() == scope && e.to().equals(p)) own = e;
        }
        Set<String> versions = new TreeSet<>();
        for (Scope scope : OWN) {
            for (Dependency d : solved.dependencies().of(scope)) {
                if (d.module().equals(p)) versions.add(((VersionSelector.Exact) d.version()).version());
            }
        }
        if (versions.isEmpty()) return;
        boolean managed = workspace.get(id).stream().anyMatch(e -> e.scope() == Scope.MANAGED && e.to().equals(p));
        List<Step> main = to(p, paths(workspace, id, ClasspathResolver.COMPILE_MAIN));
        main.addAll(to(p, paths(workspace, id, ClasspathResolver.RUN)));
        List<Step> tests = to(p, paths(workspace, id, ClasspathResolver.TEST));
        String at = id + " " + p + " ";
        if (own == null && managed) {
            differ(at + "version", Set.of("3.0"), versions, wrong);
        } else if (own == null) {
            // The nearest on the first of the class paths that has it, main's own before the rest.
            for (Set<Scope> scopes : List.of(
                    Set.of(Scope.EXPORT, Scope.MAIN),
                    ClasspathResolver.RUNTIME,
                    ClasspathResolver.COMPILE_MAIN,
                    ClasspathResolver.RUN,
                    ClasspathResolver.TEST)) {
                List<Step> found = to(p, paths(workspace, id, scopes));
                if (found.isEmpty()) continue;
                int nearest = found.stream().mapToInt(Step::length).min().orElseThrow();
                Set<String> near = names(found.stream()
                        .filter(s -> s.length() == nearest)
                        .map(s -> requireNonNull(s.end().version())));
                if (versions.size() != 1 || !near.containsAll(versions))
                    wrong.add(at + "version: " + versions + ", nearest " + near);
                break;
            }
        } else {
            differ(
                    at + "version",
                    Set.of(requireNonNull(own.version())),
                    ownVersions(own, versions, workspace, id),
                    wrong);
        }
        for (String z : NAMED) {
            Set<Scope> graph = EnumSet.copyOf(OWN);
            graph.remove(Scope.TEST);
            Boolean inMain = excludes(solved, graph, p, z);
            Boolean inTests = excludes(solved, ClasspathResolver.TEST, p, z);
            if (own != null && own.scope() != Scope.TEST) {
                // As the member itself declares it, on every class path: the lock's root is the first entry.
                boolean said = excluded(own.exclude(), z);
                if (excluded(first(solved, p).exclusions(), z) != said) wrong.add(at + "excludes " + z + ": " + !said);
                continue;
            }
            boolean all = main.stream().allMatch(s -> excluded(s.excluded(), z));
            if (inMain != null && inMain != all) wrong.add(at + "excludes " + z + " in the main graph: " + inMain);
            if (own != null) {
                // As the tests declare it, and as the main graph has it where their class path has that too.
                boolean said = excluded(own.exclude(), z);
                if (inTests == null || inTests && !said || !inTests && said && all)
                    wrong.add(at + "excludes " + z + " in the tests: " + inTests);
                continue;
            }
            boolean everyTest = tests.stream().allMatch(s -> excluded(s.excluded(), z));
            if (Boolean.TRUE.equals(inTests) && !everyTest) wrong.add(at + "lacks " + z + " in the tests");
            if (Boolean.FALSE.equals(inTests) && everyTest && all)
                wrong.add(at + "has " + z + " in the tests, which every path excludes");
        }
    }

    /** {@code versions}, less what other tables of the member itself say of the package {@code own} is. */
    private static Set<String> ownVersions(
            Entry own, Set<String> versions, Map<String, List<Entry>> workspace, String id) {
        Set<String> out = new TreeSet<>(versions);
        for (Entry e : workspace.get(id)) {
            if (e.to().equals(own.to()) && !own.version().equals(e.version())) out.remove(e.version());
        }
        return out;
    }

    private static Dependency first(JkBuild build, String p) {
        return OWN.stream()
                .flatMap(scope -> build.dependencies().of(scope).stream())
                .filter(d -> d.module().equals(p))
                .findFirst()
                .orElseThrow();
    }

    /** Whether every entry of {@code p} in {@code scopes} of {@code build} excludes {@code z}; null with no entry. */
    private static @Nullable Boolean excludes(JkBuild build, Set<Scope> scopes, String p, String z) {
        Boolean out = null;
        for (Scope scope : OWN) {
            if (!scopes.contains(scope)) continue;
            for (Dependency d : build.dependencies().of(scope)) {
                if (d.module().equals(p)) out = (out == null || out) && excluded(d.exclusions(), z);
            }
        }
        return out;
    }

    // The model.

    /** Every path from {@code id} to a member or package of its class path of {@code scopes}. */
    private static List<Step> paths(Map<String, List<Entry>> workspace, String id, Set<Scope> scopes) {
        Set<String> left = new HashSet<>();
        if (!scopes.contains(Scope.PROVIDED)) {
            for (Entry e : workspace.get(id)) if (e.scope() == Scope.PROVIDED) left.add(e.to());
            for (Entry e : workspace.get(id)) if (scopes.contains(e.scope())) left.remove(e.to());
        }
        List<Step> out = new ArrayList<>();
        for (Entry e : workspace.get(id)) {
            if (!scopes.contains(e.scope())) continue;
            boolean compiled = e.scope() == Scope.MAIN || e.scope() == Scope.EXPORT;
            follow(workspace, e, 1, List.of(), !compiled || scopes.contains(Scope.RUNTIME), left, out);
        }
        return out;
    }

    private static void follow(
            Map<String, List<Entry>> workspace,
            Entry e,
            int length,
            List<String> above,
            boolean runs,
            Set<String> left,
            List<Step> out) {
        if (left.contains(e.to()) || excluded(above, e.module())) return;
        List<String> excluded = new ArrayList<>(above);
        excluded.addAll(e.exclude());
        out.add(new Step(e, length, excluded));
        if (!e.member()) return;
        for (Entry below : workspace.get(e.to())) {
            boolean passed = switch (below.scope()) {
                case EXPORT, MAIN -> true;
                case RUNTIME -> runs;
                default -> false;
            };
            if (passed && !below.optional()) follow(workspace, below, length + 1, excluded, runs, left, out);
        }
    }

    private static boolean excluded(Collection<String> patterns, String module) {
        String[] m = module.split(":");
        return patterns.stream()
                .map(p -> p.split(":"))
                .anyMatch(p -> (p[0].equals("*") || p[0].equals(m[0])) && (p[1].equals("*") || p[1].equals(m[1])));
    }

    private static Set<String> members(List<Step> paths) {
        return names(paths.stream().map(Step::end).filter(Entry::member).map(Entry::to));
    }

    private static Set<String> packages(List<Step> paths) {
        return names(paths.stream().map(Step::end).filter(e -> !e.member()).map(Entry::to));
    }

    private static List<Step> to(String p, List<Step> paths) {
        return new ArrayList<>(
                paths.stream().filter(s -> s.end().to().equals(p)).toList());
    }

    // What the pack reads.

    private static Members read(Path dir, Map<String, List<Entry>> workspace) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"ws\"\nversion = \"1.0\"\n[java]\ngroup = \"g\"\nversion = 21\n[workspace]\nmembers = [\""
                        + String.join("\", \"", workspace.keySet()) + "\"]\n");
        for (Map.Entry<String, List<Entry>> e : workspace.entrySet()) {
            Files.writeString(
                    Files.createDirectory(dir.resolve(e.getKey())).resolve("jk.toml"), toml(e.getKey(), e.getValue()));
        }
        List<Object> listed = new ArrayList<>();
        for (String n : workspace.keySet()) listed.add(J.obj("member", n, "name", n, "packs", List.of("java")));
        Members members = new Members(() -> "s");
        for (String n : workspace.keySet()) {
            Map<String, Object> r = members.read(
                    J.obj("member", n, "dir", dir.resolve(n).toString(), "version", "1.0", "workspace", listed));
            assertThat(J.maps(r, "diagnostics")).as(toml(n, workspace.get(n))).isEmpty();
        }
        return members;
    }

    private static String toml(String name, List<Entry> entries) {
        Map<Scope, List<String>> tables = new TreeMap<>();
        for (Entry e : entries)
            tables.computeIfAbsent(e.scope(), k -> new ArrayList<>()).add(e.toml());
        StringBuilder out =
                new StringBuilder("name = \"" + name + "\"\nversion = \"1.0\"\n[java]\ngroup = \"g\"\nversion = 21\n");
        tables.forEach((scope, rows) ->
                out.append("[").append(scope.tomlTable()).append("]\n").append(String.join("\n", rows) + "\n"));
        return out.toString();
    }

    private static String written(Map<String, List<Entry>> workspace) {
        StringBuilder out = new StringBuilder();
        workspace.forEach((name, entries) -> {
            out.append("  ").append(name).append('\n');
            for (Entry e : entries)
                out.append("    ")
                        .append(e.scope())
                        .append(": ")
                        .append(e.toml())
                        .append('\n');
        });
        return out.toString();
    }

    private static WorkspaceClasspath.Siblings siblings(Members.Member m, Set<Scope> scopes) {
        try {
            return WorkspaceClasspath.siblings(m.dir(), m.build(), scopes);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    private static Set<String> packages(JkBuild build, Set<Scope> scopes) {
        Set<String> out = new TreeSet<>();
        for (Scope scope : scopes) for (Dependency d : build.dependencies().of(scope)) out.add(d.module());
        return out;
    }

    private static Set<String> names(Stream<String> names) {
        return names.collect(Collectors.toCollection(TreeSet::new));
    }

    private static void differ(String what, Set<String> expected, Set<String> found, List<String> wrong) {
        if (!expected.equals(found)) wrong.add("  " + what + ": " + found + ", by its paths " + expected);
    }
}
