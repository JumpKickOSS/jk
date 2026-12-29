// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildEditor;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace.WorkspaceDependency;
import cc.jumpkick.plugin.manifest.PluginContributions;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * Where the versions one member declares are written: its own dependency tables, the workspace's
 * shared versions ({@code [workspace.java.dependencies]}) and platforms in the root's manifest, and
 * the plugin tables whose version is a platform's ({@code [java.quarkus] version}). An update
 * rewrites a version there and nowhere else.
 */
final class DeclaredPlaces {

    private static final String SHARED = "workspace.java.dependencies";

    /**
     * One version written in a manifest.
     *
     * @param module {@code group:artifact}
     * @param scope the member's scope that reads it
     * @param plugin the plugin table whose key holds it, null in a dependency table
     */
    record Place(
            Path file,
            String table,
            String key,
            String module,
            VersionSelector selector,
            Scope scope,
            @Nullable String plugin) {}

    private final Path own;
    private final Path root;
    private final Map<Path, String> texts = new LinkedHashMap<>();

    DeclaredPlaces(Members.Member m) {
        this.own = m.dir().resolve(ManifestNames.MANIFEST);
        this.root = RootInheritance.rootDir(m.id(), m.dir()).resolve(ManifestNames.MANIFEST);
    }

    /** The manifests' texts, as edited so far. */
    Map<Path, String> texts() {
        return texts;
    }

    String text(Path file) throws IOException {
        String text = texts.get(file);
        if (text == null) {
            text = Files.readString(file, StandardCharsets.UTF_8);
            texts.put(file, text);
        }
        return text;
    }

    /** Whether {@code place} is the whole workspace's rather than the member's own. */
    boolean shared(Place place) {
        return !place.file().equals(own) || place.table().equals(SHARED);
    }

    /** Every place that writes a version for the member. */
    List<Place> all() throws IOException {
        List<Place> out = new ArrayList<>();
        JkBuild mine = JkBuildParser.parseLocal(text(own), own);
        boolean apart = !root.equals(own) && Files.isRegularFile(root);
        JkBuild top = apart ? JkBuildParser.parseShared(root) : mine;
        for (Map.Entry<Scope, List<Dependency>> e :
                mine.dependencies().byScope().entrySet()) {
            for (Dependency d : e.getValue()) {
                if (d.isWorkspace()) shared(top, d.library(), e.getKey(), out);
                else own(mine, e.getKey(), d, out);
            }
        }
        if (apart) {
            for (Scope scope : List.of(Scope.PLATFORM, Scope.MANAGED)) {
                for (Dependency d : top.dependencies().of(scope)) {
                    if (d.impliedBy() == null && !d.isPlatformManaged())
                        add(root, scope.tomlTable(), d.library(), d.module(), d.version(), scope, out);
                }
            }
        }
        return out;
    }

    private void own(JkBuild mine, Scope scope, Dependency d, List<Place> out) throws IOException {
        String table = d.impliedBy();
        if (table == null) {
            if (d.isGit() || d.isPath() || d.isFile() || d.isPlatformManaged()) return;
            // {@code x.workspace = true} of a shared coordinate is read as that coordinate.
            if (JkBuildEditor.versionWritten(text(own), scope.tomlTable(), d.library()))
                add(own, scope.tomlTable(), d.library(), d.module(), d.version(), scope, out);
            else if (mine.workspace() != null) shared(mine, d.library(), scope, out);
            return;
        }
        String key = PluginContributions.platformVersionKey(mine, own.getParent(), table, d.module());
        if (key == null || !JkBuildEditor.versionWritten(text(own), "java." + table, key)) return;
        out.add(new Place(own, "java." + table, key, d.module(), d.version(), scope, table));
    }

    private void shared(JkBuild top, String name, Scope scope, List<Place> out) {
        if (top.workspace() == null) return;
        WorkspaceDependency d = top.workspace().dependencies().get(name);
        VersionSelector version = d == null ? null : d.version();
        if (version != null) add(root, SHARED, name, d.module(), version, scope, out);
    }

    private static void add(
            Path file,
            String table,
            String key,
            String module,
            VersionSelector selector,
            Scope scope,
            List<Place> out) {
        out.add(new Place(file, table, key, module, selector, scope, null));
    }
}
