// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.jar.JarFile;
import java.util.jar.Manifest;
import org.jspecify.annotations.Nullable;

/**
 * What of a member's runtime class path its framework keeps out of what ships: the boot jar, a war,
 * an image, a native executable, and the class path a step ahead of one reads. The plugin's
 * manifest says it, once for all of them: {@code [packaging] development-only} by module, which a
 * plan leaves out; {@code run-only} likewise, but for the packager's artifact, which {@code jk run}
 * starts; and {@code unshipped-jars} by what a jar's own manifest says, which only the worker can
 * read ({@link #SPEC} of its spec).
 */
record Unshipped(Set<String> developmentOnly, Set<String> runOnly, Map<String, List<String>> jars) {

    /** The key of a worker's spec that holds {@link #jars}. */
    static final String SPEC = "unshipped";

    private static final Unshipped NONE = new Unshipped(Set.of(), Set.of(), Map.of());

    /** What the packager active on {@code b} at {@code dir} leaves out; nothing without one. */
    static Unshipped of(JkBuild b, Path dir) {
        Plugins.bundled();
        ActivePlugin a = ActivePlugins.packager(b, dir).orElse(null);
        var shape = a == null ? null : a.manifest().packaging();
        return shape == null
                ? NONE
                : new Unshipped(
                        Set.copyOf(shape.developmentOnly()), Set.copyOf(shape.runOnly()), shape.unshippedJars());
    }

    /** What of {@code packages} ships beside or without the packager's artifact. */
    List<Resolutions.Pkg> packages(List<Resolutions.Pkg> packages) {
        return without(runOnly, packaged(packages));
    }

    /** What of {@code packages} the packager's artifact holds. */
    List<Resolutions.Pkg> packaged(List<Resolutions.Pkg> packages) {
        return without(developmentOnly, packages);
    }

    private static List<Resolutions.Pkg> without(Set<String> modules, List<Resolutions.Pkg> packages) {
        if (modules.isEmpty()) return packages;
        return packages.stream().filter(p -> !modules.contains(module(p.id()))).toList();
    }

    /** {@code maven:group:artifact[:classifier]} as {@code group:artifact}. */
    private static String module(String id) {
        String[] parts = id.split(":");
        return parts.length < 3 ? id : parts[1] + ":" + parts[2];
    }

    /** The jars left out by their manifest, as a spec carries them; null when there are none. */
    @Nullable
    Map<String, Object> spec() {
        return jars.isEmpty() ? null : new LinkedHashMap<>(jars);
    }

    /** {@code paths} without the jars {@code spec} leaves out. */
    static List<Path> shipped(List<Path> paths, Map<String, Object> spec) throws IOException {
        List<Path> out = new ArrayList<>();
        for (Path p : paths) if (ships(p, spec)) out.add(p);
        return out;
    }

    /** Whether {@code path} ships: a directory does, and a jar whose manifest says nothing {@code spec} leaves out. */
    static boolean ships(Path path, Map<String, Object> spec) throws IOException {
        Map<String, Object> left = J.map(spec, SPEC);
        if (left.isEmpty() || !Files.isRegularFile(path)) return true;
        try (JarFile jar = new JarFile(path.toFile(), false)) {
            Manifest manifest = jar.getManifest();
            if (manifest == null) return true;
            for (String attribute : left.keySet()) {
                String value = manifest.getMainAttributes().getValue(attribute);
                if (value != null && J.strs(left, attribute).contains(value)) return false;
            }
            return true;
        }
    }
}
