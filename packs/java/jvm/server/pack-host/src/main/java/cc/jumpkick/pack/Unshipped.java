// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.MemberPaths.Shape;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumSet;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.jar.JarFile;
import java.util.jar.Manifest;
import org.jspecify.annotations.Nullable;

/**
 * What a member's program runs with and ships, for every kind of member: the one place that decides
 * it, by the packager of its framework ({@code [packaging]} of the plugin's manifest).
 *
 * <ul>
 *   <li>What the member declares {@code provided} is brought by who runs the program: a container, for
 *       a war; nobody, for a plain application, so neither {@code jk run} nor anything it ships has it.
 *       A framework that runs its own program ({@code runs-provided}: Spring Boot, Grails) has it
 *       wherever that program starts by itself: {@link #launches} and {@link #ships}. Its war has it
 *       apart, where a container does not look: {@link #warLib} is what is not apart.
 *   <li>What is {@code optional} is in what ships unless the framework's own packager leaves it out
 *       ({@code ships-optional}), in no {@code WEB-INF/lib} of a plain war, as Maven's war plugin has
 *       it, and always in what {@code jk run} starts. A provided entry that is optional is for the
 *       compiler and the tests alone.
 *   <li>What the framework keeps out though the runtime class path has it: {@code development-only} by
 *       module, which a plan leaves out; {@code run-only} likewise, but for the packager's artifact,
 *       which {@code jk run} starts; {@code unshipped-jars} by what a jar's own manifest says, which
 *       only the worker can read ({@link #SPEC} of its spec); and what the user excludes ({@code exclude-key}).
 * </ul>
 */
record Unshipped(
        Set<String> developmentOnly,
        Set<String> runOnly,
        Map<String, List<String>> jars,
        Shape ships,
        Shape launches,
        Shape warLib,
        boolean runsProvided) {

    /** The key of a worker's spec that holds {@link #jars}. */
    static final String SPEC = "unshipped";

    private static final Unshipped NONE = new Unshipped(
            Set.of(),
            Set.of(),
            Map.of(),
            Shape.of(ClasspathResolver.RUNTIME),
            Shape.of(ClasspathResolver.RUN),
            new Shape(ClasspathResolver.RUNTIME, Set.of()),
            false);

    /** What the packager active on {@code b} at {@code dir} says, its framework at the version {@code lock} holds. */
    static Unshipped of(JkBuild b, Path dir, Lockfile lock) {
        Plugins.bundled();
        ActivePlugin a = ActivePlugins.packager(b, dir).orElse(null);
        var shape = a == null ? null : a.packaging();
        if (shape == null) return NONE;
        Set<String> left = new HashSet<>(shape.developmentOnly());
        if (a.config().values().get(shape.excludeKey()) instanceof List<?> own) {
            for (Object module : own) left.add(String.valueOf(module));
        }
        boolean runs = shape.runsProvided();
        Set<Scope> optional = shipsOptional(shape.shipsOptional(), lock) ? ClasspathResolver.RUNTIME : Set.of();
        return new Unshipped(
                Set.copyOf(left),
                Set.copyOf(shape.runOnly()),
                shape.unshippedJars(),
                new Shape(with(ClasspathResolver.RUNTIME, runs), optional),
                new Shape(with(ClasspathResolver.RUN, runs), ClasspathResolver.RUN),
                new Shape(ClasspathResolver.RUNTIME, runs ? optional : Set.of()),
                runs);
    }

    private static Set<Scope> with(Set<Scope> scopes, boolean provided) {
        if (!provided) return scopes;
        Set<Scope> out = EnumSet.copyOf(scopes);
        out.add(Scope.PROVIDED);
        return out;
    }

    private static boolean shipsOptional(PluginDescriptor.Packaging.@Nullable ShipsOptional rule, Lockfile lock) {
        if (rule == null) return true;
        for (Lockfile.Artifact row : lock.artifacts()) {
            if (!rule.module().equals(row.moduleGroup() + ":" + row.moduleArtifact())) continue;
            return Versions.compare(row.version(), rule.below()) < 0;
        }
        return true;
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
