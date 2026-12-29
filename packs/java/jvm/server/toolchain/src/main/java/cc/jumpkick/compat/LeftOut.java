// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Feature;
import cc.jumpkick.model.Features;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Predicate;

/** An imported build less the dependencies that a manifest cannot say. */
public final class LeftOut {

    private LeftOut() {}

    /** What a row calls {@code d}: a member by its name, a library by its module. */
    static String named(Dependency d) {
        String coordinate = Dependency.workspaceCoordinate(d.module());
        if (coordinate != null) return coordinate;
        return d.isWorkspace() ? String.valueOf(d.workspaceName()) : d.module();
    }

    /**
     * {@code build} less the dependencies that are {@code refused}, whose names go to {@code left},
     * and less their handles in the features no other dependency has.
     */
    public static JkBuild dependencies(JkBuild build, Predicate<Dependency> refused, List<String> left) {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        Set<String> gone = new HashSet<>();
        Set<String> kept = new HashSet<>();
        build.dependencies().byScope().forEach((scope, deps) -> {
            List<Dependency> stays = new ArrayList<>();
            for (Dependency d : deps) {
                if (!refused.test(d)) {
                    stays.add(d);
                    kept.add(d.library());
                    continue;
                }
                gone.add(d.library());
                String name = named(d);
                if (!left.contains(name)) left.add(name);
            }
            byScope.put(scope, stays);
        });
        if (gone.isEmpty()) return build;
        gone.removeAll(kept);
        JkBuild without = build.withDependencyScopes(byScope);
        return gone.isEmpty() ? without : without.withFeatures(handles(build.features(), gone));
    }

    /** {@code features} with no list naming one of {@code dropped}, which nothing declares now. */
    public static Features handles(Features features, Set<String> dropped) {
        Map<String, Feature> byName = new LinkedHashMap<>();
        for (var e : features.byName().entrySet()) {
            Feature f = e.getValue();
            List<String> deps =
                    f.deps().stream().filter(n -> !dropped.contains(n)).toList();
            byName.put(e.getKey(), new Feature(f.name(), deps, f.features()));
        }
        return new Features(byName, features.defaults());
    }
}
