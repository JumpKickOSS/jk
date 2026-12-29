// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ManagedOverride;
import cc.jumpkick.compat.ProjectImport;
import cc.jumpkick.config.JkBuildEditor;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.config.WorkspaceScan;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.EdgeSelectors;
import cc.jumpkick.resolver.pubgrub.UnsatisfiableException;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Function;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * Makes an imported Maven project lock. Maven runs on the version written nearest the project, so
 * a POM may pin a library below what its other dependencies need, however deep the need is; to
 * jk a dependency's version is a floor, and {@code jk lock} refuses such a pin. Each member is
 * solved as {@code jk lock} solves it. Where that finds no versions, it is solved again with its
 * pins read as floors, and every pin the graph needs higher is raised where it is written, to the version the
 * graph holds: one line each. A project that locks is left as it was imported, and nothing is locked
 * here. What a module that locks ships otherwise than with Maven is {@link ImportNearest}'s and
 * {@link MavenMediation}'s.
 */
final class ImportPins implements ProjectImport.PinRaise {

    /** Solves before the raise stops: a raised pin is what the members that depend on its member carry. */
    private static final int MAX_ROUNDS = 4;

    /** The dependencies a line names before it counts the rest. */
    private static final int NAMED = 2;

    /** Whether a manifest holds the Java pack's table; a front end's holds the node pack's. */
    private static final Pattern JAVA_TABLE = Pattern.compile("(?m)^\\[java[.\\]]");

    private static final Pattern NAME = Pattern.compile("(?m)^name\\s*=\\s*\"([^\"]+)\"");

    /** A managed table that lost its last row. */
    private static final Pattern EMPTY_TABLE =
            Pattern.compile("(?m)^\\[java\\.managed-dependencies]\\n(?:\\s*\\n)*(?=\\[|\\z)");

    /** The solves of one import's members. */
    interface Solves {
        /** {@code m}'s lock, its exact pins read as floors with {@code floors}. */
        Lockfile solve(Members.Member m, boolean floors) throws Exception;

        /** The repositories {@code m}'s solve asks. */
        RepoGroup repositories(Members.Member m);
    }

    /** One pin raised: where it is written, both versions, and what needs the higher one. */
    private record Raise(DeclaredPlaces.Place at, String from, String to, List<String> by) {}

    private final Members members = new Members(() -> "");
    private final Solves solves;

    /** The names of the front ends the import wrote, by their members. */
    private final Map<String, String> frontEnds = new LinkedHashMap<>();

    ImportPins(Function<Members, Solves> solves) {
        this.solves = solves.apply(members);
    }

    /** The import's own: each member's solve is {@link Resolutions#probe}, fetching {@code through} jkd. */
    static ImportPins through(JkdFetch.@Nullable Caller through) {
        return new ImportPins(members -> {
            Resolutions resolutions = new Resolutions(members);
            resolutions.fetchThrough(through);
            return new Solves() {
                @Override
                public Lockfile solve(Members.Member m, boolean floors) throws Exception {
                    return resolutions.probe(m, floors);
                }

                @Override
                public RepoGroup repositories(Members.Member m) {
                    return resolutions.repositories(m);
                }
            };
        });
    }

    @Override
    public List<String> raise(
            Path lockDir, List<ManagedOverride> overrides, Map<String, List<String>> declared, ImportProgress progress)
            throws Exception {
        Map<String, Path> dirs = memberDirs(lockDir);
        List<String> lines = new ArrayList<>();
        for (int round = 0; round < MAX_ROUNDS; round++) {
            read(dirs);
            Map<List<Object>, Raise> raises = new LinkedHashMap<>();
            Map<String, Lockfile> solved = new LinkedHashMap<>();
            List<String> refused = new ArrayList<>();
            for (String id : dirs.keySet()) {
                Members.Member m = members.get(id);
                if (m == null) throw new IOException(id + ": its jk.toml could not be read back");
                progress.detail("resolving " + m.name());
                try {
                    solved.put(id, solves.solve(m, false));
                } catch (IllegalStateException whatever) {
                    // Of what the lock refuses for another reason than versions, no pin is raised.
                    refused.add(m.name() + ": jk lock refuses it as imported: "
                            + String.valueOf(whatever.getMessage())
                                    .lines()
                                    .findFirst()
                                    .orElse(""));
                } catch (UnsatisfiableException conflict) {
                    List<Raise> found;
                    try {
                        found = raises(m, solves.solve(m, true));
                    } catch (UnsatisfiableException whateverTheFloors) {
                        found = List.of();
                    }
                    if (found.isEmpty()) refused.add(refusal(m, conflict));
                    for (Raise r : found)
                        raises.merge(
                                List.of(r.at().file(), r.at().table(), r.at().key()),
                                r,
                                (a, b) -> Versions.compare(a.to(), b.to()) < 0 ? b : a);
                }
            }
            if (raises.isEmpty()) {
                lines.addAll(refused);
                lines.addAll(overridden(dirs, solved, overrides));
                lines.addAll(nearest(dirs, solved, declared));
                break;
            }
            write(raises.values());
            for (Raise r : raises.values()) lines.add(line(lockDir, r));
        }
        return lines;
    }

    /**
     * Keeps the rows of {@code overrides} that decide a version in some member's lock and takes the
     * others out of the manifests: a line for the kept, and one for each library that jk has at another
     * version all the same, unless the member itself writes that. A row of a member that does not lock stays.
     */
    static List<String> overridden(
            Map<String, Path> dirs, Map<String, Lockfile> solved, List<ManagedOverride> overrides) throws IOException {
        List<ManagedOverride> met = new ArrayList<>();
        Set<String> lines = new LinkedHashSet<>();
        for (Map.Entry<String, Path> e : dirs.entrySet()) {
            // The root's tables are every member's.
            Set<String> readers = e.getKey().equals(".") ? dirs.keySet() : Set.of(e.getKey());
            Path file = e.getValue().resolve(ManifestNames.MANIFEST);
            String text = Files.readString(file);
            String kept = text;
            for (Scope scope : List.of(Scope.PLATFORM, Scope.MANAGED)) {
                for (Dependency d :
                        JkBuildParser.parseLocal(file).dependencies().of(scope)) {
                    List<ManagedOverride> of =
                            overrides.stream().filter(o -> o.wrote(scope, d)).toList();
                    if (of.isEmpty()) continue;
                    boolean decides = readers.stream()
                            .map(solved::get)
                            .anyMatch(lock -> lock == null
                                    || lock.artifacts().stream().anyMatch(row -> decides(scope, d, row.pinnedBy())));
                    if (decides) {
                        met.addAll(of);
                        continue;
                    }
                    // What it excludes holds without a version of its own, and stays.
                    if (!d.exclusions().isEmpty()) continue;
                    kept = JkBuildEditor.removeDependency(kept, scope, d.library());
                    for (String id : readers) {
                        if (scope != Scope.MANAGED || writes(dirs.get(id), d.module())) continue;
                        for (Lockfile.Artifact row : solved.get(id).artifacts()) {
                            if (!d.module().equals(row.moduleGroup() + ":" + row.moduleArtifact())
                                    || row.version().equals(of.getFirst().version())) continue;
                            lines.add(d.module() + " " + of.getFirst().version()
                                    + ", which the build sets, cannot be kept: jk has " + row.version());
                        }
                    }
                }
            }
            if (!kept.equals(text))
                Files.writeString(file, EMPTY_TABLE.matcher(kept).replaceAll(""));
        }
        List<String> out = new ArrayList<>(lines);
        if (!met.isEmpty()) out.addFirst(ManagedOverride.line(met));
        return out;
    }

    /** Whether the member at {@code dir} declares {@code module} at a version of its own. */
    private static boolean writes(Path dir, String module) throws IOException {
        for (List<Dependency> of :
                JkBuildParser.parseLocal(dir.resolve(ManifestNames.MANIFEST))
                        .dependencies()
                        .byScope()
                        .entrySet()
                        .stream()
                        .filter(e -> e.getKey() != Scope.MANAGED && e.getKey() != Scope.PLATFORM)
                        .map(Map.Entry::getValue)
                        .toList()) {
            for (Dependency d : of) if (d.module().equals(module) && !d.isPlatformManaged()) return true;
        }
        return false;
    }

    /** Whether the row {@code pinnedBy} names is {@code d} of {@code scope}. */
    private static boolean decides(Scope scope, Dependency d, @Nullable String pinnedBy) {
        return pinnedBy != null
                && (scope == Scope.MANAGED
                        ? pinnedBy.equals("jk.toml:" + d.library())
                        : pinnedBy.startsWith(d.module() + ":"));
    }

    /**
     * What {@link ImportNearest} and {@link MavenMediation} find in the members that lock. A member
     * comes after those it uses, and is solved again where one of them or it has a new exclusion. One
     * that others use keeps what it declares for its own tests: its exclusions are theirs too, and
     * Maven has the library on their class paths.
     */
    private List<String> nearest(
            Map<String, Path> dirs, Map<String, Lockfile> solved, Map<String, List<String>> declared) throws Exception {
        List<String> lines = new ArrayList<>();
        List<String> newer = new ArrayList<>();
        Set<String> changed = new HashSet<>();
        Map<String, MavenMediation.Module> imported = new HashMap<>();
        Set<String> used = new HashSet<>();
        for (String id : dirs.keySet()) {
            Members.Member m = members.require(id, dirs.get(id));
            imported.put(id, MavenMediation.Module.of(m));
            used.addAll(m.dependsOn());
        }
        for (String id : usedFirst(solved.keySet())) {
            Members.Member m = members.require(id, dirs.get(id));
            Lockfile lock = solved.get(id);
            if (m.dependsOn().stream().anyMatch(changed::contains)) {
                changed.add(id);
                lock = solves.solve(m, false);
            }
            List<String> excluded = used.contains(id) ? List.of() : ImportNearest.exclusions(m, lock);
            if (!excluded.isEmpty()) {
                read(dirs);
                m = members.require(id, dirs.get(id));
                lock = solves.solve(m, false);
            }
            EdgeSelectors edges = new EdgeSelectors(solves.repositories(m), lock);
            List<String> settled = new MavenMediation(m, lock, edges, imported, declared).settle();
            if (!settled.isEmpty()) {
                read(dirs);
                m = members.require(id, dirs.get(id));
                lock = solves.solve(m, false);
            }
            if (!excluded.isEmpty() || !settled.isEmpty()) changed.add(id);
            lines.addAll(excluded);
            lines.addAll(settled);
            String vintage = ImportedTests.junit4(m, dirs.get(id).resolve(ManifestNames.MANIFEST), lock);
            if (vintage != null) {
                read(dirs);
                m = members.require(id, dirs.get(id));
                lock = solves.solve(m, false);
                changed.add(id);
                lines.add(vintage);
            }
            String lombok = ImportedTests.lombok(m, lock);
            if (lombok != null && !lines.contains(lombok)) lines.add(lombok);
            String junit = JUnitFloor.imported(m, lock);
            if (junit != null) lines.addFirst(junit);
            String line = ImportNearest.newer(m, lock, edges);
            if (line != null) newer.add(line);
        }
        lines.addAll(newer);
        return lines;
    }

    /** {@code ids}, each after the members it depends on. */
    private Set<String> usedFirst(Set<String> ids) {
        Set<String> out = new LinkedHashSet<>();
        for (String id : ids) usedFirst(id, ids, new HashSet<>(), out);
        return out;
    }

    private void usedFirst(String id, Set<String> ids, Set<String> open, Set<String> out) {
        Members.Member m = members.get(id);
        if (m == null || out.contains(id) || !open.add(id)) return;
        for (String used : m.dependsOn()) usedFirst(used, ids, open, out);
        if (ids.contains(id)) out.add(id);
    }

    /** The Java members of the project at {@code lockDir} by id, a lone project's {@code .} included. */
    private Map<String, Path> memberDirs(Path lockDir) throws IOException {
        Path root = lockDir.toAbsolutePath().normalize();
        List<String> ids = new ArrayList<>(List.of("."));
        ids.addAll(WorkspaceModules.expand(root, WorkspaceScan.membersListed(root.resolve(ManifestNames.MANIFEST))));
        Map<String, Path> out = new LinkedHashMap<>();
        for (String id : ids) {
            Path dir = root.resolve(id).normalize();
            Path manifest = dir.resolve(ManifestNames.MANIFEST);
            if (!Files.isRegularFile(manifest)) continue;
            String text = Files.readString(manifest);
            Matcher name = NAME.matcher(text);
            if (JAVA_TABLE.matcher(text).find()) out.put(id, dir);
            else if (name.find()) frontEnds.put(id, name.group(1));
        }
        return out;
    }

    private void read(Map<String, Path> dirs) throws IOException {
        List<Object> workspace = new ArrayList<>();
        for (Map.Entry<String, Path> e : dirs.entrySet()) {
            String name = JkBuildParser.parseLocal(e.getValue().resolve(ManifestNames.MANIFEST))
                    .project()
                    .name();
            workspace.add(J.obj("member", e.getKey(), "name", name, "packs", List.of("java")));
        }
        // A module's dependency on one is on its files, which no solve looks for.
        frontEnds.forEach((id, name) ->
                workspace.add(J.obj("member", id, "name", name, "packs", List.of(Members.FRONT_END_PACK))));
        dirs.forEach((id, dir) -> members.read(J.obj("member", id, "dir", dir.toString(), "workspace", workspace)));
    }

    /** The exact pins of {@code m} that {@code probe}, a solve that read them as floors, holds higher. */
    private List<Raise> raises(Members.Member m, Lockfile probe) throws IOException {
        EdgeSelectors edges = new EdgeSelectors(solves.repositories(m), probe);
        List<Raise> out = new ArrayList<>();
        for (DeclaredPlaces.Place at : new DeclaredPlaces(m).all()) {
            if (!(at.selector() instanceof VersionSelector.Exact pin)) continue;
            Lockfile.Artifact row = null;
            for (Lockfile.Artifact a : probe.artifacts()) {
                if (!at.module().equals(a.moduleGroup() + ":" + a.moduleArtifact())) continue;
                if (a.scopes().stream().noneMatch(s -> Deps.processors(s) == Deps.processors(at.scope()))) continue;
                if (row == null || Versions.compare(row.version(), a.version()) < 0) row = a;
            }
            if (row == null || Versions.compare(row.version(), pin.version()) <= 0) continue;
            out.add(new Raise(at, pin.version(), row.version(), needing(edges, probe, row, pin.version())));
        }
        return out;
    }

    /** The rows of {@code probe} whose POM asks for {@code row} above {@code pin}, as {@code module version}. */
    private static List<String> needing(EdgeSelectors edges, Lockfile probe, Lockfile.Artifact row, String pin) {
        List<String> out = new ArrayList<>();
        String to = row.name() + "@" + row.version();
        for (Lockfile.Artifact a : probe.artifacts()) {
            if (!a.deps().contains(to)) continue;
            String asked = edges.declared(a, row);
            if (asked == null || Versions.compare(asked, pin) > 0)
                out.add(a.moduleGroup() + ":" + a.moduleArtifact() + " " + a.version());
        }
        return out;
    }

    private static void write(Iterable<Raise> raises) throws IOException {
        for (Raise r : raises) {
            Path file = r.at().file();
            Files.writeString(
                    file,
                    JkBuildEditor.setDependencyVersion(Files.readString(file), r.at().table(), r.at().key(), r.to()));
        }
    }

    private static String line(Path root, Raise r) {
        Path dir = r.at().file().getParent();
        Path base = root.toAbsolutePath().normalize();
        String in = dir == null || dir.equals(base)
                ? ""
                : " in " + base.relativize(dir).toString().replace('\\', '/');
        List<String> by = r.by();
        String needs = by.isEmpty()
                ? "the other dependencies need it"
                : String.join(" and ", by.subList(0, Math.min(NAMED, by.size())))
                        + (by.size() > NAMED ? " and " + (by.size() - NAMED) + " more" : "")
                        + (by.size() == 1 ? " needs it" : " need it");
        return r.at().module() + " " + r.from() + " raised to " + r.to() + in + ": " + needs
                + ". Maven runs on the older one, jk on the highest that is asked for";
    }

    /** That no raise makes {@code m} lock, with the facts {@code jk lock} would say. */
    private static String refusal(Members.Member m, UnsatisfiableException conflict) {
        List<String> facts = new ArrayList<>();
        for (String line : String.valueOf(conflict.getMessage()).split("\n")) {
            // The facts of a refusal are its lines behind a bar; its last says that they cannot all hold.
            String bare = line.strip();
            if (!bare.startsWith("\u2502")) continue;
            String fact = bare.substring(1).strip();
            if (!fact.startsWith("Therefore")) facts.add(fact);
        }
        return m.name() + ": jk lock will find no versions that fit, change them in " + ManifestNames.MANIFEST + ": "
                + String.join("; ", facts);
    }
}
