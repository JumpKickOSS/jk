// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.PackageId;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;

/** Resolution result: package key → picked version (and direct deps). */
public record Resolution(Map<String, ResolvedModule> modules) {

    public Resolution {
        Objects.requireNonNull(modules, "modules");
        // Sorted and unmodifiable, and the sort must survive: {@code Map.copyOf} would keep the
        // entries but iterate them in a per-JVM random order, and every walk of {@code values()}
        // that becomes an ordered artifact (a worker classpath, a cache key) would move per process.
        modules = Collections.unmodifiableSortedMap(new TreeMap<>(modules));
    }

    /**
     * A dependency whose classifier the POM spells with a platform property that has no value on
     * {@code platforms}: {@code name} is its package key with the expression for a classifier.
     */
    public record Valueless(String name, String version, List<String> platforms) {}

    /**
     * @param deps direct edges as {@code packageKey@pickedVersion}
     * @param declared the version selector each edge's POM declared, keyed by the edge ref; an edge
     *     absent here declared nothing the resolver saw
     * @param excluded the edges an exclusion pruned from this module's expansion, one
     *     {@code group:artifact <- origin} line each; what the lock row's {@code excluded-by} carries
     * @param valueless its dependencies whose classifier has no value on some platform of the lock,
     *     which have no edge for those
     */
    public record ResolvedModule(
            String module,
            String version,
            List<String> deps,
            Map<String, String> declared,
            List<String> excluded,
            List<Valueless> valueless) {
        public ResolvedModule {
            Objects.requireNonNull(module, "module");
            Objects.requireNonNull(version, "version");
            Objects.requireNonNull(deps, "deps");
            Objects.requireNonNull(declared, "declared");
            Objects.requireNonNull(excluded, "excluded");
            deps = List.copyOf(deps);
            declared = Map.copyOf(declared);
            excluded = List.copyOf(excluded);
            valueless = List.copyOf(valueless);
        }

        /** Edges a classifier of which has a value on every platform. */
        public ResolvedModule(
                String module, String version, List<String> deps, Map<String, String> declared, List<String> excluded) {
            this(module, version, deps, declared, excluded, List.of());
        }

        /** This module with {@code deps} in place of its edges. */
        public ResolvedModule withDeps(List<String> deps) {
            return new ResolvedModule(module, version, deps, declared, excluded, valueless);
        }

        /** Edges with their declared selectors and nothing pruned. */
        public ResolvedModule(String module, String version, List<String> deps, Map<String, String> declared) {
            this(module, version, deps, declared, List.of());
        }

        /** Edges without their declared selectors. */
        public ResolvedModule(String module, String version, List<String> deps) {
            this(module, version, deps, Map.of(), List.of());
        }

        /** Lockfile-style key: {@code packageId@version}. */
        public String coord() {
            return module + "@" + version;
        }

        /** This package's identity plus its picked version as a {@link Coordinate}. */
        public Coordinate coordinate() {
            return PackageId.parse(module).withVersion(version);
        }
    }
}
