// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.lock.Lockfile;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Deque;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * What a build on each platform of a lock needs and the lock has no row for. An artifact nobody
 * publishes is a gap only where a build would take it: on a platform whose own walk of the graph,
 * over the rows it takes, reaches it.
 */
final class PlatformGaps {

    /** The modules by {@code <package key>@<version>}, as an edge names them. */
    private final Map<String, Resolution.ResolvedModule> modules;

    private final Function<String, @Nullable List<String>> platformsOf;
    private final List<String> roots;

    /**
     * @param declared the package keys the manifest declares, which every platform takes
     * @param platformsOf the platforms that take a package, null for every one
     */
    PlatformGaps(
            Map<String, Resolution.ResolvedModule> modules,
            Set<String> declared,
            Function<String, @Nullable List<String>> platformsOf) {
        this.modules = modules;
        this.platformsOf = platformsOf;
        this.roots = roots(declared);
    }

    /** The declared modules, those no other depends on, and one of any cycle neither reaches. */
    private List<String> roots(Set<String> declared) {
        Set<String> targets = new HashSet<>();
        modules.forEach((key, mod) -> {
            for (String dep : mod.deps()) if (!dep.equals(key)) targets.add(dep);
        });
        List<String> out = new ArrayList<>();
        for (var e : modules.entrySet()) {
            if (declared.contains(e.getValue().module()) || !targets.contains(e.getKey())) out.add(e.getKey());
        }
        Set<String> reached = new HashSet<>();
        for (String root : out) walk(List.of(root), null, Set.of(), reached);
        for (String key : new TreeSet<>(modules.keySet())) {
            if (reached.contains(key)) continue;
            out.add(key);
            walk(List.of(key), null, Set.of(), reached);
        }
        return out;
    }

    /** Adds to {@code reached} what {@code from} leads to over the rows {@code platform} takes, null for any. */
    private void walk(Collection<String> from, @Nullable String platform, Set<String> without, Set<String> reached) {
        Deque<String> queue = new ArrayDeque<>(from);
        while (!queue.isEmpty()) {
            String key = queue.poll();
            Resolution.ResolvedModule mod = modules.get(key);
            if (mod == null || reached.contains(key) || !takenOn(mod, platform)) continue;
            reached.add(key);
            if (!without.contains(key)) queue.addAll(mod.deps());
        }
    }

    private boolean takenOn(Resolution.ResolvedModule mod, @Nullable String platform) {
        if (platform == null) return true;
        List<String> platforms = platformsOf.apply(mod.module());
        return platforms == null || platforms.contains(platform);
    }

    /**
     * The gaps on {@code platforms}, by the key an edge names each by: those of {@code without} (such
     * keys) a platform reaches, and each reached module's dependencies whose classifier has no value
     * there. One nothing but the project itself asks for is needed by no module.
     */
    Map<String, Lockfile.Unpublished> on(Collection<String> platforms, Set<String> without) {
        boolean valueless =
                modules.values().stream().anyMatch(m -> !m.valueless().isEmpty());
        if (without.isEmpty() && !valueless) return Map.of();
        Map<String, Gap> found = new TreeMap<>();
        for (String platform : platforms) {
            Set<String> reached = new HashSet<>();
            walk(roots, platform, without, reached);
            for (String key : reached) {
                Resolution.ResolvedModule mod = modules.get(key);
                if (mod == null) continue;
                if (without.contains(key)) {
                    if (roots.contains(key)) add(found, mod.module(), mod.version(), platform, null);
                    continue;
                }
                for (String dep : mod.deps()) {
                    if (!without.contains(dep) || !reached.contains(dep)) continue;
                    Resolution.ResolvedModule lacked = modules.get(dep);
                    if (lacked != null) add(found, lacked.module(), lacked.version(), platform, mod);
                }
                for (Resolution.Valueless none : mod.valueless()) {
                    if (none.platforms().contains(platform)) add(found, none.name(), none.version(), platform, mod);
                }
            }
        }
        Map<String, Lockfile.Unpublished> out = new TreeMap<>();
        found.forEach((key, gap) -> out.put(
                key,
                new Lockfile.Unpublished(
                        gap.name(), gap.version(), List.copyOf(gap.platforms()), List.copyOf(gap.neededBy()))));
        return out;
    }

    private record Gap(String name, String version, Set<String> platforms, Set<String> neededBy) {}

    private static void add(
            Map<String, Gap> found,
            String name,
            String version,
            String platform,
            Resolution.@Nullable ResolvedModule by) {
        Gap gap = found.computeIfAbsent(
                name + "@" + version, k -> new Gap(name, version, new TreeSet<>(), new TreeSet<>()));
        gap.platforms().add(platform);
        if (by != null) gap.neededBy().add(by.module());
    }
}
