// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;

/** Source roots a manifest declares beyond the fixed layout. Engine-only — pulls {@code JkBuildParser}. */
public final class ModuleLayoutPlugins {

    private ModuleLayoutPlugins() {}

    public static List<ModuleLayout.Root> pluginContributedRoots(Path moduleDir) {
        Path toml = ManifestPaths.manifestIn(moduleDir);
        if (!Files.isRegularFile(toml)) return List.of();
        try {
            JkBuild build = JkBuildParser.parse(toml);
            List<ModuleLayout.Root> out = new ArrayList<>();
            for (PluginContributions.SourceRoot root : PluginContributions.sourceRoots(build, moduleDir)) {
                out.add(new ModuleLayout.Root(
                        root.dir(), root.resource() ? ModuleLayout.Kind.RESOURCE : ModuleLayout.Kind.SOURCE));
            }
            return List.copyOf(out);
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (Exception ignored) {
            return List.of();
        }
    }

    /**
     * Every input the manifest declares beside the layout's fixed trees, resolved against the module
     * dir, whether it is there or not: {@code [java.build] extra-src}, the roots plugins add (not
     * those a plugin generates), {@code [java.test] extra-src} and the {@code [java.test] fixtures}
     * root, each a directory or a single source file. Absolute and normalized, declaration order.
     */
    public static List<Path> declaredRoots(Path moduleDir, JkBuild build) {
        LinkedHashSet<String> rels = new LinkedHashSet<>(build.build().extraSrc());
        for (PluginContributions.SourceRoot root : PluginContributions.sourceRoots(build, moduleDir)) {
            if (!root.generated()) rels.add(root.dir());
        }
        rels.addAll(build.build().testExtraSrc());
        FixtureRoots fixtures = FixtureRoots.of(build.build(), ModuleLayout.isCompact(moduleDir));
        if (fixtures != null && fixtures.declared()) {
            rels.add(fixtures.sources());
            rels.add(fixtures.resources());
        }
        return rels.stream()
                .map(rel -> moduleDir.resolve(rel).toAbsolutePath().normalize())
                .distinct()
                .toList();
    }

    /**
     * Every root a module's inputs live under, each once and there or not: the layout's trees
     * ({@link ModuleLayout#fingerprintDirs}) plus the declared roots outside them ({@link
     * #declaredRoots}). A build-logic task's cache key reads this list, so an edit under any of these
     * roots moves it.
     */
    public static List<Path> fingerprintRoots(Path moduleDir) throws IOException {
        List<Path> roots = new ArrayList<>(ModuleLayout.fingerprintDirs(moduleDir));
        Path toml = ManifestPaths.manifestIn(moduleDir);
        if (!Files.isRegularFile(toml)) return List.copyOf(roots);
        for (Path declared : declaredRoots(moduleDir, JkBuildParser.parse(toml))) {
            if (roots.stream().noneMatch(declared::startsWith)) roots.add(declared);
        }
        return List.copyOf(roots);
    }
}
