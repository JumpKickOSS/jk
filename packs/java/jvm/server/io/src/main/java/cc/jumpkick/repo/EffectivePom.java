// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.repo.Pom.Relocation;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * A POM with its parent chain merged, BOM imports flattened, and {@code <dependencyManagement>}
 * applied to fill versions of bare deps. The thing the resolver actually wants to look at.
 *
 * <p>The {@link Pom.Dep} entries here may still carry classifier/type/scope variations; the dedup
 * key is {@code groupId:artifactId} (Maven's rule — a module appears at most once per scope).
 *
 * <p>{@code importedManagedKeys} names the {@link #managedDependencies} entries (by {@link
 * EffectivePomBuilder#depKey Maven dependency key}) that an {@code import}-scoped BOM supplied
 * rather than this POM or a parent declaring them. A POM importing this one treats those as
 * imports again, so a declaration anywhere in its own chain still beats them.
 *
 * <p>{@code inheritedManaged} is the managed table as a child of this POM inherits it: the entries
 * the chain declares with their properties as written, which Maven values in the child's context
 * (its own properties over the chain's), and the entries its BOMs supplied, already valued. A
 * child that sets a property the parent manages a version with gets its own value, and a {@code
 * ${project.parent.version}} a pom-packaged intermediate manages is the intermediate's own version
 * for its children and its parent's for its own dependencies. Empty for a jar POM, which nothing
 * inherits from; the same list as {@link #managedDependencies} when no entry spells a property.
 *
 * <p>{@code platformClassified} maps a dependency's {@link #platformClassifier key} to its classifier as a
 * {@link HostClassifiers platform property} spells it, for every dependency whose classifier one
 * filled: the classifier in {@link #dependencies} is the host's, and a lock takes every platform's.
 *
 * <p>{@code repositories} are the {@code <repositories>} this POM and its parents declare, nearest
 * first, for the resolver to consult for this POM's dependencies and theirs.
 */
public record EffectivePom(
        String groupId,
        String artifactId,
        String version,
        String packaging,
        Map<String, String> properties,
        List<Pom.Dep> dependencies,
        List<Pom.Dep> managedDependencies,
        Set<String> importedManagedKeys,
        @Nullable Relocation relocation,
        Map<String, PlatformClassifier> platformClassified,
        List<Pom.Repository> repositories,
        List<Pom.Dep> inheritedManaged,
        /** The POM's {@code <licenses>}, else the nearest parent's: Maven inherits them whole. */
        List<Pom.License> licenses,
        /**
         * The {@code import}-scoped BOMs of this POM and its parents, nearest first, as written: a
         * child expands them again with its own properties, so its override of a BOM's version
         * property reaches the import.
         */
        List<Pom.Dep> inheritedImports,
        /** The profiles of this POM and its parents left out because only some machines activate them. */
        List<Pom.UnreadProfile> unreadProfiles) {

    /** A POM whose managed entries are all its own, inherited as they are, and that declares no relocation. */
    public EffectivePom(
            String groupId,
            String artifactId,
            String version,
            String packaging,
            Map<String, String> properties,
            List<Pom.Dep> dependencies,
            List<Pom.Dep> managedDependencies) {
        this(
                groupId,
                artifactId,
                version,
                packaging,
                properties,
                dependencies,
                managedDependencies,
                Set.of(),
                null,
                Map.of(),
                List.of(),
                managedDependencies,
                List.of(),
                List.of(),
                List.of());
    }

    public EffectivePom {
        Objects.requireNonNull(groupId, "groupId");
        Objects.requireNonNull(artifactId, "artifactId");
        Objects.requireNonNull(version, "version");
        Objects.requireNonNull(packaging, "packaging");
        properties = Map.copyOf(properties);
        dependencies = List.copyOf(dependencies);
        managedDependencies = List.copyOf(managedDependencies);
        importedManagedKeys = Set.copyOf(importedManagedKeys);
        platformClassified = Map.copyOf(platformClassified);
        repositories = List.copyOf(repositories);
        inheritedManaged = List.copyOf(inheritedManaged);
        licenses = List.copyOf(licenses);
        inheritedImports = List.copyOf(inheritedImports);
        unreadProfiles = List.copyOf(unreadProfiles);
    }

    /**
     * How a platform property spells the classifier of {@code dep}, one of {@link #dependencies}, or
     * null when none does: a module this POM names twice, plain and with a platform classifier, is
     * spelled in the second alone.
     */
    public @Nullable PlatformClassifier platformClassifier(Pom.Dep dep) {
        return platformClassified.isEmpty() ? null : platformClassified.get(EffectivePomBuilder.depKey(dep));
    }

    /**
     * A classifier written with a platform property: the expression as written ({@code
     * ${javafx.platform}}) and its value per platform word ({@code darwin-arm64} → {@code
     * mac-aarch64}); a platform it has no value for (OpenJFX on Windows on arm64) is absent.
     */
    public record PlatformClassifier(String expression, Map<String, String> byPlatform) {
        public PlatformClassifier {
            byPlatform = Map.copyOf(byPlatform);
        }
    }
}
