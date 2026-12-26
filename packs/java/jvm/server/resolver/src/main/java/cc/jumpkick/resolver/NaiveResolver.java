// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.EffectivePom;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * Breadth-first highest-version-wins resolver over compile/runtime scopes. Prefer {@link
 * PubGrubResolver} for ranges, exclusions, and conflict prose.
 */
public final class NaiveResolver implements Resolver {

    private static final Set<String> FOLLOWED_SCOPES = Set.of("compile", "runtime");

    private static boolean shouldFollow(@Nullable String scope) {
        return scope == null || scope.isEmpty() || FOLLOWED_SCOPES.contains(scope);
    }

    private final EffectivePomBuilder pomBuilder;

    public NaiveResolver(EffectivePomBuilder pomBuilder) {
        this.pomBuilder = Objects.requireNonNull(pomBuilder, "pomBuilder");
    }

    @Override
    public Resolution resolve(List<Dependency> roots) throws IOException, InterruptedException {
        Map<String, Pick> picked = new HashMap<>();
        List<WorkItem> work = new ArrayList<>();
        for (Dependency root : roots) {
            work.add(new WorkItem(root.module(), extractVersion(root.version())));
        }

        while (!work.isEmpty()) {
            // One depth of the walk: the POMs a one-at-a-time walk would read of it, read at once
            // and taken in the order asked.
            List<WorkItem> depth = new ArrayList<>();
            Map<String, String> highest = new HashMap<>();
            for (WorkItem item : work) {
                String at = highest.get(item.module);
                Pick existing = picked.get(item.module);
                if (at == null && existing != null) at = existing.version;
                if (at != null && Versions.compare(at, item.version) >= 0) continue; // nothing to do
                highest.put(item.module, item.version);
                depth.add(item);
            }
            work.clear();
            List<ArtifactFanOut.Fetch<EffectivePom>> reads = new ArrayList<>(depth.size());
            for (WorkItem item : depth) reads.add(() -> pomBuilder.build(toCoord(item)));
            List<EffectivePom> poms = ArtifactFanOut.concurrently(reads);
            for (int i = 0; i < depth.size(); i++) {
                WorkItem item = depth.get(i);
                EffectivePom pom = poms.get(i);
                List<String> transitiveCoords = new ArrayList<>();
                Map<String, String> declared = new LinkedHashMap<>();
                for (Pom.Dep dep : pom.dependencies()) {
                    if (dep.optional()) continue;
                    if (!shouldFollow(dep.scope())) continue;
                    if (dep.version() == null || dep.version().isBlank()) continue;
                    String ref = dep.module() + "@" + dep.version();
                    transitiveCoords.add(ref);
                    declared.put(ref, dep.version());
                    work.add(new WorkItem(dep.module(), dep.version()));
                }
                picked.put(item.module, new Pick(item.version, transitiveCoords, declared));
            }
        }

        Map<String, Resolution.ResolvedModule> out = new TreeMap<>();
        for (Map.Entry<String, Pick> e : picked.entrySet()) {
            out.put(
                    e.getKey(),
                    new Resolution.ResolvedModule(
                            e.getKey(), e.getValue().version, e.getValue().deps, e.getValue().declared));
        }
        return new Resolution(out);
    }

    private static String extractVersion(VersionSelector selector) {
        return switch (selector) {
            case VersionSelector.Caret c -> c.version();
            case VersionSelector.Exact e -> e.version();
            case VersionSelector.Tilde t -> t.version();
            case VersionSelector.Range r ->
                throw new IllegalArgumentException(
                        "naive resolver cannot resolve ranges yet (use PubGrub): " + r.raw());
            case VersionSelector.Latest l ->
                throw new IllegalArgumentException("naive resolver cannot resolve 'latest' yet (use PubGrub)");
            case VersionSelector.Snapshot s ->
                throw new IllegalArgumentException("naive resolver cannot resolve 'snapshot' yet (use PubGrub)");
        };
    }

    private static Coordinate toCoord(WorkItem item) {
        return Coordinate.ofModule(item.module, item.version);
    }

    private record WorkItem(String module, String version) {}

    private record Pick(String version, List<String> deps, Map<String, String> declared) {}
}
