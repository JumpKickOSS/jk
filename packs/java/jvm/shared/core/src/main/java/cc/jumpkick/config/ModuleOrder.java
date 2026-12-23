// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.Variants;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Dependency-first (Kahn) ordering of a workspace's modules. Shared by client and engine so both
 * compute identical edges and sort order.
 */
public final class ModuleOrder {

    private ModuleOrder() {}

    /**
     * The canonical workspace-sibling match for a declared dependency: its {@code group:artifact}
     * coordinate, or — for unresolved {@code workspace = true} placeholders only — its bare sibling
     * name, or the {@code group:name} pair a group-qualified placeholder spells. Deliberately no fallback on the TOML table key ({@code Dependency.library()}): a table
     * key that happens to equal a module's name (e.g. an external, published release of a
     * first-party artifact) must stay an external artifact, not become a module edge.
     * Shared by build ordering and the dependency graph so both draw identical module edges.
     */
    public static <T> @Nullable T resolveSibling(Dependency d, Map<String, T> byCoord, Map<String, T> byName) {
        T hit = byCoord.get(d.module());
        if (hit == null && d.isWorkspace()) {
            String coordinate = Dependency.workspaceCoordinate(d.module());
            hit = coordinate != null ? byCoord.get(coordinate) : byName.get(d.workspaceName());
        }
        return hit;
    }

    /**
     * Scopes that contribute to a packaged / native-image classpath (not test or dev-only).
     * Used by {@code jk native} to expand the dependency cone without pulling
     * {@code [java.test-dependencies]} siblings (e.g. a CLI's test harness engine).
     */
    public static final List<Scope> PRODUCTION_SCOPES =
            List.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.RUNTIME, Scope.PROCESSOR, Scope.PLATFORM);

    /**
     * Sibling-dep + {@code [java.build].order-after} prereqs (self-refs dropped) in every scope: each
     * sibling the module reads at any point, test edges included. A {@code [java.variants]} value's
     * dependencies count whichever value a build selects.
     */
    public static Set<Path> modulePrereqs(
            Path moduleDir, JkBuild m, Map<String, Path> dirByCoord, Map<String, Path> dirByName) {
        return modulePrereqs(moduleDir, m, dirByCoord, dirByName, List.of(Scope.values()));
    }

    /**
     * As {@link #modulePrereqs(Path, JkBuild, Map, Map)} restricted to {@code scopes} (e.g.
     * {@link #PRODUCTION_SCOPES} for native-image closure).
     */
    public static Set<Path> modulePrereqs(
            Path moduleDir,
            JkBuild m,
            Map<String, Path> dirByCoord,
            Map<String, Path> dirByName,
            Collection<Scope> scopes) {
        Set<Path> prereqs = siblingsIn(moduleDir, m, dirByCoord, dirByName, scopes);
        // [java.build].order-after: build-order-only edges (no classpath/lock), each naming a sibling by
        // project name or group:artifact coord.
        for (String ref : m.build().orderAfter()) {
            Path depDir = dirByCoord.get(ref);
            if (depDir == null) depDir = dirByName.get(ref);
            if (depDir != null && !depDir.equals(moduleDir)) prereqs.add(depDir);
        }
        // [java.build].test-plugin-jars: the worker (or rule pack) whose jar the tests load builds first.
        for (String ref : m.build().testPluginJars()) {
            Path depDir = testPluginJarSibling(ref, dirByCoord, dirByName);
            if (depDir != null && !depDir.equals(moduleDir)) prereqs.add(depDir);
        }
        return prereqs;
    }

    /**
     * The sibling a {@code [java.build] test-plugin-jars} entry names, read the way the test JVM's jar
     * property is: a coordinate names exactly that module, and a short name is the first-party
     * worker {@code jk-<short>} before any sibling that merely carries the short name. A rule pack
     * is often named for the framework its worker serves ({@code cc.jumpkick.guards:helidon} beside
     * {@code jk-helidon}), so a name-first lookup ordered the tests after the pack and left the
     * worker whose jar they load unbuilt.
     */
    public static <T> @Nullable T testPluginJarSibling(String ref, Map<String, T> byCoord, Map<String, T> byName) {
        if (ref.contains(":")) return byCoord.get(ref);
        T worker = ref.startsWith("jk-") ? null : byName.get("jk-" + ref);
        return worker != null ? worker : byName.get(ref);
    }

    /** The sibling dirs {@code m} declares in {@code scopes} (self-refs dropped). */
    private static Set<Path> siblingsIn(
            Path moduleDir,
            JkBuild m,
            Map<String, Path> dirByCoord,
            Map<String, Path> dirByName,
            Collection<Scope> scopes) {
        Set<Path> siblings = new LinkedHashSet<>();
        for (Scope scope : scopes) {
            for (Dependency d : declared(m, scope)) {
                Path depDir = resolveSibling(d, dirByCoord, dirByName);
                if (depDir != null && !depDir.equals(moduleDir)) siblings.add(depDir);
            }
        }
        return siblings;
    }

    /** {@code m}'s dependencies in {@code scope}: its own table's, then every variant value's. */
    public static List<Dependency> declared(JkBuild m, Scope scope) {
        List<Dependency> out = new ArrayList<>(m.dependencies().of(scope));
        for (Variants.Dimension dimension : m.variants().dimensions()) {
            for (Variants.Value value : dimension.values().values()) {
                out.addAll(value.dependencies().getOrDefault(scope, List.of()));
            }
        }
        return out;
    }
}
