// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.MemberPaths;
import cc.jumpkick.model.Scope;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/** What a module's workspace siblings put on its class paths, read from the manifests on disk. */
public final class WorkspaceClasspath {

    private WorkspaceClasspath() {}

    /**
     * What reaches one class path of a module: its siblings, each as its directory and manifest,
     * nearest first, and the packages those declare, each with the directory of the one that does.
     */
    public record Siblings(Map<Path, JkBuild> members, List<MemberPaths.Held<Path>> packages) {}

    /**
     * The siblings on the class path of {@code projectDir} that its tables of {@code scopes} make,
     * and the packages they bring ({@link MemberPaths}). Nothing for a module outside a workspace.
     */
    public static Siblings siblings(Path projectDir, JkBuild project, Set<Scope> scopes) throws IOException {
        return siblings(projectDir, project, MemberPaths.Shape.of(scopes));
    }

    /** As above, of the class path of {@code shape}. */
    public static Siblings siblings(Path projectDir, JkBuild project, MemberPaths.Shape shape) throws IOException {
        Root workspace = locateRoot(projectDir, project);
        if (workspace == null) return new Siblings(Map.of(), List.of());
        Index index = index(workspace.dir(), workspace.manifest());
        Path self = index.dirs().getOrDefault(projectDir.toAbsolutePath().normalize(), projectDir);
        MemberPaths.Reached<Path> reached = MemberPaths.reach(self, shape, (dir, scope) -> {
            JkBuild build = dir.equals(self)
                    ? project
                    : Objects.requireNonNull(index.manifests().get(dir));
            List<MemberPaths.Edge<Path>> out = new ArrayList<>();
            for (Dependency d : build.dependencies().of(scope)) {
                String module = index.coordinate(d.module());
                Path sibling = index.byCoordinate().get(module);
                // A reference no member answers is the shared table's, resolved before a lock is read.
                if (sibling != null || !d.isWorkspace()) out.add(new MemberPaths.Edge<>(sibling, module, d));
            }
            return out;
        });
        Map<Path, JkBuild> members = new LinkedHashMap<>();
        for (Path dir : reached.members())
            members.put(dir, Objects.requireNonNull(index.manifests().get(dir)));
        return new Siblings(
                members,
                reached.packages().values().stream()
                        .filter(held -> !held.by().equals(self))
                        .toList());
    }

    /** The workspace root and its manifest. */
    private record Root(Path dir, JkBuild manifest) {}

    /** The workspace {@code projectDir} belongs to — itself when it is the root — or null outside one. */
    private static @Nullable Root locateRoot(Path projectDir, JkBuild project) throws IOException {
        if (project.isWorkspaceRoot()) return new Root(projectDir, project);
        var rootOpt = WorkspaceLocator.findRoot(projectDir);
        if (rootOpt.isEmpty()) return null;
        JkBuild rootManifest = JkBuildParser.parse(ManifestPaths.manifestIn(rootOpt.get()));
        return rootManifest.isWorkspaceRoot() ? new Root(rootOpt.get(), rootManifest) : null;
    }

    /**
     * Every build unit of the workspace, the members and the buildable root: each is a sibling an
     * edge may name, in any acyclic direction (member→member, member→root, root→member; no implicit
     * "root depends on all members"). {@code dirs} are the units' directories by their normal form.
     */
    private record Index(
            Map<Path, JkBuild> manifests,
            Map<Path, Path> dirs,
            Map<String, Path> byCoordinate,
            Map<String, String> coordinateByName) {

        /** The {@code group:name} a {@code workspace:<name>} or group-qualified reference stands for. */
        String coordinate(String module) {
            if (!Dependency.isWorkspaceRef(module)) return module;
            String qualified = Dependency.workspaceCoordinate(module);
            return qualified != null
                    ? qualified
                    : coordinateByName.getOrDefault(Objects.requireNonNull(Dependency.workspaceName(module)), module);
        }
    }

    /** The members' key ({@link WorkspaceLoader#requestKey}): the index is a function of it. */
    private record IndexKey(Object members) {}

    /**
     * The workspace's units indexed once per request: every module's resolve asks, and indexing every
     * unit per call made a wide workspace's resolves quadratic. Keyed by value, as the member list
     * is: a member's parse hands in a fresh root object each time.
     */
    private static Index index(Path root, JkBuild rootManifest) throws IOException {
        Object members = WorkspaceLoader.requestKey(root, rootManifest);
        if (members == null) return computeIndex(root, rootManifest);
        try {
            return RequestScope.current()
                    .getOnce(
                            new IndexKey(members),
                            k -> {
                                try {
                                    return computeIndex(root, rootManifest);
                                } catch (IOException e) {
                                    throw new UncheckedIOException(e);
                                }
                            },
                            ix -> 512L * ix.dirs().size());
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    private static Index computeIndex(Path root, JkBuild rootManifest) throws IOException {
        // One load for the whole workspace, not one parse per sibling, with the root's inheritance
        // applied. It throws for a member with no manifest; WorkspaceClasspathTest pins that.
        Map<Path, JkBuild> manifests = new LinkedHashMap<>(WorkspaceLoader.loadModules(root, rootManifest));
        manifests.put(root, rootManifest);
        Map<Path, Path> dirs = new HashMap<>();
        Map<String, Path> byCoordinate = new HashMap<>();
        Map<String, String> coordinateByName = new HashMap<>();
        manifests.forEach((dir, unit) -> {
            String coordinate = unit.project().group() + ":" + unit.project().name();
            dirs.put(dir.toAbsolutePath().normalize(), dir);
            // Last is the root, which has a member's name only where it builds nothing.
            byCoordinate.putIfAbsent(coordinate, dir);
            coordinateByName.put(unit.project().name(), coordinate);
        });
        return new Index(
                Map.copyOf(manifests), Map.copyOf(dirs), Map.copyOf(byCoordinate), Map.copyOf(coordinateByName));
    }
}
