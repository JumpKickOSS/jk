// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.compile.PackagedTree;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.lock.ManifestPaths;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;

/**
 * What a module's packagers write over its main classes, for the build and the forecast alike: the
 * plugin-contributed and multi-release trees laid over the classes, their content token, the
 * merged service registrations, the sibling classes trees a plugin worker vendors, and the
 * dependency jars an assembly embeds.
 */
public final class PackagedClasses {

    private PackagedClasses() {}

    /**
     * Main classes plus the plugin-contributed dirs, as the one tree the packagers write: each
     * contribution laid over the classes in order, its plugin-templates root left out, the plugin
     * descriptor only ever the module's own, and every source's service registrations merged. Read
     * where the files lie; nothing is copied. Just the classes when nothing is contributed.
     */
    public static PackagedTree packagedClasses(Path classes, List<Path> extra) throws IOException {
        if (extra.isEmpty()) return PackagedTree.of(classes);
        PackagedTree.Builder tree = PackagedTree.builder(classes);
        String descriptor = ManifestPaths.PLUGIN_MANIFEST;
        for (Path contrib : extra) {
            if (!Files.isDirectory(contrib)) continue;
            tree.layer(contrib, dir -> isPluginTemplatesRoot(contrib, dir));
            if (!Files.isRegularFile(contrib.resolve(descriptor))) continue;
            Path own = classes.resolve(descriptor);
            if (Files.isRegularFile(own)) tree.put(descriptor, own);
            else tree.remove(descriptor);
        }
        mergeServiceRegistrations(tree, classes, extra);
        return tree.build();
    }

    /**
     * {@code META-INF/services/*} is the one path a contribution must add to rather than replace.
     * Laying the trees over each other lets the last source win, and for a plugin worker whose
     * contribution is a workspace sibling that is itself a plugin — grails over spring-boot — that
     * left the jar registering the sibling's plugin and not its own; the worker then reported "no
     * plugin with protocol prefix" for the very jar it was launched from. Every source's
     * registrations are kept, the module's own first, each provider once.
     */
    static void mergeServiceRegistrations(PackagedTree.Builder tree, Path classes, List<Path> extra)
            throws IOException {
        Path servicesRel = Path.of("META-INF", "services");
        Map<String, LinkedHashSet<String>> merged = new LinkedHashMap<>();
        List<Path> sources = new ArrayList<>();
        sources.add(classes);
        sources.addAll(extra);
        for (Path source : sources) {
            Path services = source.resolve(servicesRel);
            List<Path> files = new ArrayList<>();
            PathUtil.forEachRegularFile(services, (file, attrs) -> files.add(file));
            files.sort(Comparator.comparing(f -> f.getFileName().toString()));
            for (Path file : files) {
                var providers = merged.computeIfAbsent(file.getFileName().toString(), k -> new LinkedHashSet<>());
                for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                    String provider = line.strip();
                    if (!provider.isEmpty() && !provider.startsWith("#")) providers.add(provider);
                }
            }
        }
        for (var e : merged.entrySet()) {
            if (e.getValue().size() < 2) continue; // one source, or one provider: the overlay is right
            tree.put(
                    "META-INF/services/" + e.getKey(),
                    (String.join("\n", e.getValue()) + "\n").getBytes(StandardCharsets.UTF_8));
        }
    }

    /** True when {@code dir} is {@code <root>/templates}: the Giter8 trees the registry reads from the owning plugin's jar. */
    static boolean isPluginTemplatesRoot(Path root, Path dir) {
        return root.equals(dir.getParent()) && PLUGIN_TEMPLATES_ROOT.equals(String.valueOf(dir.getFileName()));
    }

    /** Root directory of a plugin jar's Giter8 templates ({@code templates/<lang>/<framework>/<name>.g8/}). */
    static final String PLUGIN_TEMPLATES_ROOT = "templates";
}
