// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.JkBuildEditor;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import cc.jumpkick.resolver.EdgeSelectors;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What an imported Maven module ships that Maven does not, as Maven reads what is nearest the
 * project. A jar the POM declares for the tests is on no other class path there, even one that a
 * dependency of the program brings; jk's test table takes nothing away, so the import excludes the
 * library from what brings it. The jar alone: a library's test-jar or a classified one is another
 * artifact to Maven, and says nothing of its main jar. A library no POM of the project gives a version has the version its nearest
 * dependent asks for there, and the highest any asks for in jk, which the import says.
 */
final class ImportNearest {

    /** What ships, of the tables that say so. */
    private static final List<Scope> SHIPS = List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME);

    /** The libraries a line names before it counts the rest. */
    private static final int NAMED = 6;

    private ImportNearest() {}

    /** Writes {@code m}'s exclusions, a line for each; {@code lock} is what its manifest solves to. */
    static List<String> exclusions(Members.Member m, Lockfile lock) throws IOException {
        Path file = m.dir().resolve(ManifestNames.MANIFEST);
        JkBuild build = JkBuildParser.parse(file);
        List<String> out = new ArrayList<>();
        Set<String> tests = testsAlone(build);
        if (tests.isEmpty()) return out;
        // What the module's own language brings no exclusion takes out.
        Set<String> own = rows(build, m.dir(), lock, Map.of());
        List<String> runtime = tests.stream()
                .filter(own::contains)
                .map(k -> PackageId.parse(k).ga())
                .distinct()
                .toList();
        if (!runtime.isEmpty()) {
            out.add(m.name() + ": jk ships " + String.join(", ", runtime)
                    + ", which the module's language runs on, where the POM declares it for the tests");
        }
        for (Scope scope : SHIPS) {
            for (Dependency d : build.dependencies().of(scope)) {
                if (d.impliedBy() != null) continue;
                Set<String> brought = rows(build, m.dir(), lock, Map.of(scope, List.of(d)));
                brought.removeAll(own);
                List<String> excluded = new ArrayList<>();
                List<String> kept = new ArrayList<>();
                for (String jar : brought) {
                    if (!tests.contains(jar)) continue;
                    String module = PackageId.parse(jar).ga();
                    if (excluded.contains(module) || kept.contains(module)) continue;
                    // An exclusion takes every jar of the library.
                    boolean alone = brought.stream()
                            .filter(other -> PackageId.parse(other).ga().equals(module))
                            .allMatch(tests::contains);
                    (alone ? excluded : kept).add(module);
                }
                if (!excluded.isEmpty()) {
                    exclude(m, scope, d, excluded);
                    out.add(
                            m.name() + ": " + d.library() + " excludes " + String.join(", ", excluded)
                                    + ", which the POM declares for the tests: Maven then ships none of it, whatever brings it");
                }
                if (!kept.isEmpty()) {
                    out.add(m.name() + ": " + d.library() + " brings " + String.join(", ", kept)
                            + " in more than one jar, and the POM declares not all of them for the tests: jk ships them"
                            + " all, Maven only the others");
                }
            }
        }
        return out;
    }

    /** The jars ({@link PackageId#key}) {@code build} declares for its tests and in no table that ships. */
    private static Set<String> testsAlone(JkBuild build) {
        Set<String> out = new LinkedHashSet<>();
        for (Dependency d : build.dependencies().of(Scope.TEST)) {
            if (!d.isWorkspace() && d.impliedBy() == null && PackageId.isMavenPackageKey(d.packageKey()))
                out.add(d.packageKey());
        }
        for (Scope scope : SHIPS) {
            for (Dependency d : build.dependencies().of(scope)) out.remove(d.packageKey());
        }
        for (Dependency d : build.dependencies().of(Scope.PROVIDED)) out.remove(d.packageKey());
        return out;
    }

    /** The jars ({@link PackageId#key}) the module would ship if {@code deps} were its dependencies. */
    private static Set<String> rows(JkBuild build, Path dir, Lockfile lock, Map<Scope, List<Dependency>> deps) {
        Set<String> out = new LinkedHashSet<>();
        for (Lockfile.Artifact row :
                ClasspathResolver.moduleRows(lock, ClasspathResolver.RUNTIME, build.withDependencyScopes(deps), dir)) {
            if (PackageId.isMavenPackageKey(row.name()))
                out.add(PackageId.parse(row.name()).key());
        }
        return out;
    }

    /** Adds {@code modules} to what {@code d} of {@code m}'s table of {@code scope} excludes. */
    static void exclude(Members.Member m, Scope scope, Dependency d, List<String> modules) throws IOException {
        Path file = m.dir().resolve(ManifestNames.MANIFEST);
        // As it is written: a member's edge is read as the coordinate the member would publish.
        Dependency written = JkBuildParser.parseLocal(file).dependencies().of(scope).stream()
                .filter(e -> e.library().equals(d.library()))
                .findFirst()
                .orElse(d);
        Set<String> exclusions = new LinkedHashSet<>(written.exclusions());
        exclusions.addAll(modules);
        Files.writeString(
                file,
                JkBuildEditor.setDependencyEntry(
                        Files.readString(file),
                        scope.tomlTable(),
                        d.library(),
                        JkBuildRenderer.entry(written.withExclusions(List.copyOf(exclusions)))));
    }

    /**
     * The libraries {@code m} ships whose nearest dependent asks for a lower version than {@code lock}
     * holds, as one line; null for none. One the project's own tables or platforms pin has their version in both.
     */
    static @Nullable String newer(Members.Member m, Lockfile lock, EdgeSelectors edges) throws IOException {
        Path dir = m.dir();
        JkBuild build = JkBuildParser.parse(dir.resolve(ManifestNames.MANIFEST));
        List<Lockfile.Artifact> rows = ClasspathResolver.moduleRows(lock, ClasspathResolver.RUNTIME, build, dir);
        Set<String> declared = new HashSet<>();
        for (List<Dependency> of : build.dependencies().byScope().values()) {
            for (Dependency d : of) declared.add(d.packageKey());
        }
        Map<String, Lockfile.Artifact> byKey = new LinkedHashMap<>();
        for (Lockfile.Artifact row : rows) byKey.put(row.name() + "@" + row.version(), row);
        List<Lockfile.Artifact> level = new ArrayList<>();
        Set<Lockfile.Artifact> seen = new HashSet<>();
        for (Lockfile.Artifact row : rows) {
            if (!PackageId.isMavenPackageKey(row.name())) continue;
            if (declared.contains(PackageId.parse(row.name()).key()) && seen.add(row)) level.add(row);
        }
        List<String> out = new ArrayList<>();
        while (!level.isEmpty()) {
            Map<Lockfile.Artifact, String> asked = new LinkedHashMap<>();
            for (Lockfile.Artifact from : level) {
                for (String dep : from.deps()) {
                    Lockfile.Artifact to = byKey.get(dep);
                    if (to == null || seen.contains(to) || asked.containsKey(to)) continue;
                    String version = to.pinnedBy() == null ? edges.declared(from, to) : null;
                    boolean lower = version != null
                            && Character.isDigit(version.charAt(0))
                            && Versions.compare(version, to.version()) < 0;
                    asked.put(to, lower ? version : "");
                }
            }
            asked.forEach((row, version) -> {
                if (!version.isEmpty())
                    out.add(row.moduleGroup() + ":" + row.moduleArtifact() + " " + row.version() + " (" + version
                            + ")");
            });
            level = new ArrayList<>(asked.keySet());
            seen.addAll(level);
        }
        if (out.isEmpty()) return null;
        return m.name()
                + ": newer than with Maven, which takes the version asked for nearest the project where jk takes the highest"
                + " (Maven's in brackets): "
                + String.join(", ", out.subList(0, Math.min(NAMED, out.size())))
                + (out.size() > NAMED ? " and " + (out.size() - NAMED) + " more" : "")
                + ". Pin one in [java.managed-dependencies] to hold it";
    }
}
