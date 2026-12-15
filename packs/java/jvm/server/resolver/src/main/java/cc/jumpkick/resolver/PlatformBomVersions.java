// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.pubgrub.VersionSet;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Resolve a platform BOM {@link VersionSelector} to a concrete release version.
 *
 * <p>The managed catalog is loaded from the <em>resolved</em> BOM POM — so {@code version = "^4"}
 * must pick the highest stable 4.x, and {@code latest} the highest stable advertised, before
 * reading {@code dependencyManagement}. A bare {@code version = "4.1.0"} is that release.
 */
public final class PlatformBomVersions {

    private PlatformBomVersions() {}

    /**
     * Concrete version of {@code group:artifact} satisfying {@code selector}: the newest the
     * repositories list, whether or not any of them serves it.
     *
     * <ul>
     *   <li>{@link VersionSelector.Exact} → that version (no metadata required).
     *   <li>{@link VersionSelector.Latest} → highest <em>stable</em> version metadata advertises.
     *   <li>{@link VersionSelector.Snapshot} → highest advertised version, pre-releases included.
     *   <li>{@link VersionSelector.Caret}/{@link VersionSelector.Tilde} → highest <em>stable</em>
     *       version in the selector's range that metadata advertises; falls back to the anchor if
     *       metadata is empty (offline / first-publish) when the anchor itself is in range.
     *   <li>Open ranges → rejected.
     * </ul>
     */
    public static String resolve(RepoGroup repos, String group, String artifact, VersionSelector selector)
            throws IOException, InterruptedException {
        return pick(repos, group, artifact, selector, null).version();
    }

    /**
     * As {@link #resolve}, but a floating selector settles on the newest version whose POM some
     * repository serves: a version the list names that every repository answers "not found" for is
     * passed over, as the solver passes over one ({@code PackageSource.VersionUnavailableException}).
     * That is a release hours old that Maven Central lists while its mirror does not have it yet
     * and Central refuses this network, or a half-published one. A transport failure stays a
     * failure: retreating on a flake would pin an older version for nothing. An exact version is
     * that version, asked of nothing. At most {@value #MAX_UNSERVED} versions are passed over; past
     * that the selector fails, naming them.
     */
    public static Served resolveServed(RepoGroup repos, String group, String artifact, VersionSelector selector)
            throws IOException, InterruptedException {
        return resolveServed(repos, group, artifact, selector, v -> repos.tryFetchPom(Coordinate.of(group, artifact, v))
                .isPresent());
    }

    /**
     * As {@link #resolveServed(RepoGroup, String, String, VersionSelector)}, with {@code probe}
     * saying whether a listed version is served: a caller that knows more than the POM (a tool's
     * whole closure, a version an earlier attempt found short of a file) passes over what it knows.
     */
    public static Served resolveServed(
            RepoGroup repos, String group, String artifact, VersionSelector selector, Probe probe)
            throws IOException, InterruptedException {
        return pick(repos, group, artifact, selector, Objects.requireNonNull(probe, "probe"));
    }

    /** Whether a repository serves {@code version} of the coordinate a selector floats over. */
    @FunctionalInterface
    public interface Probe {
        boolean serves(String version) throws IOException, InterruptedException;
    }

    /** How many listed versions {@link #resolveServed} passes over before it gives up. */
    static final int MAX_UNSERVED = 3;

    /**
     * The version a selector settled on, and the newer ones it admits that are listed but that no
     * repository serves, newest first.
     */
    public record Served(String version, List<String> unserved) {
        public Served {
            Objects.requireNonNull(version, "version");
            unserved = List.copyOf(unserved);
        }

        /**
         * The line a run says when {@link #unserved} is not empty: which versions were passed over,
         * why, and what was pinned instead.
         */
        public String note(String module, String selector) {
            return note(List.of(module), selector);
        }

        /**
         * {@link #note(String, String)} for {@code modules} that float together on one selector and
         * settled alike: one line for the family.
         */
        public String note(List<String> modules, String selector) {
            int n = unserved.size();
            return "`" + String.join("`, `", modules) + "` `" + selector + "`: " + String.join(", ", unserved)
                    + (n == 1 ? " is" : " are") + " listed but no repository serves "
                    + (n == 1 ? "it" : "them") + " yet; pinned " + version;
        }
    }

    /** The version {@code selector} settles on: the newest listed, or with a {@code probe} the newest served. */
    private static Served pick(
            RepoGroup repos, String group, String artifact, VersionSelector selector, @Nullable Probe probe)
            throws IOException, InterruptedException {
        Objects.requireNonNull(repos, "repos");
        Objects.requireNonNull(group, "group");
        Objects.requireNonNull(artifact, "artifact");
        Objects.requireNonNull(selector, "selector");

        if (selector instanceof VersionSelector.Exact e) {
            return new Served(e.version(), List.of());
        }

        boolean preferPreRelease = selector instanceof VersionSelector.Snapshot;
        String anchor =
                switch (selector) {
                    case VersionSelector.Caret c -> c.version();
                    case VersionSelector.Tilde t -> t.version();
                    case VersionSelector.Latest ignored -> null;
                    case VersionSelector.Snapshot ignored -> null;
                    case VersionSelector.Exact ignored -> throw new IllegalStateException("unreachable");
                    case VersionSelector.Range r -> throw reject(group, artifact, r.raw());
                };

        VersionSet allowed = VersionSelectors.toVersionSet(selector);
        Coordinate listed = Coordinate.of(group, artifact, anchor != null ? anchor : "0");
        List<String> available = repos.availableVersions(listed);

        // Newest first: the stable versions the selector admits, or every one under `snapshot`.
        Set<String> admitted = new LinkedHashSet<>();
        String bestAny = null;
        for (String v : available) {
            if (!allowed.contains(v)) continue;
            if (bestAny == null || Versions.compare(v, bestAny) > 0) bestAny = v;
            if (preferPreRelease || Versions.isStable(v)) admitted.add(v);
        }
        List<String> ranked = new ArrayList<>(admitted);
        ranked.sort((a, b) -> Versions.compare(b, a));
        if (!ranked.isEmpty()) {
            return probe != null
                    ? newestServed(group, artifact, selector, ranked, probe)
                    : new Served(ranked.getFirst(), List.of());
        }
        // Anchor is always preferred over an unstable-only catalog when it is in range.
        if (anchor != null && allowed.contains(anchor)) return new Served(anchor, List.of());
        if (bestAny != null) {
            // `latest` promises the highest STABLE; silently serving a milestone/RC when a line
            // ships none (grails 8.x) breaks that promise. Pin the pre-release deliberately.
            throw new IllegalStateException("platform dependency `" + group + ":" + artifact + "` `" + selector.raw()
                    + "`: no stable version; pin the pre-release `" + bestAny + "` or use a snapshot");
        }
        throw new IllegalStateException("platform dependency `"
                + group
                + ":"
                + artifact
                + "` `"
                + selector.raw()
                + "`: no matching version in the configured repositories"
                + (available.isEmpty() ? " (none listed)" : ""));
    }

    /** The first of {@code ranked} (newest first) that {@code probe} finds served. */
    private static Served newestServed(
            String group, String artifact, VersionSelector selector, List<String> ranked, Probe probe)
            throws IOException, InterruptedException {
        List<String> unserved = new ArrayList<>();
        for (String v : ranked) {
            if (probe.serves(v)) return new Served(v, unserved);
            unserved.add(v);
            if (unserved.size() == MAX_UNSERVED) break;
        }
        int n = unserved.size();
        throw new IllegalStateException("`" + group + ":" + artifact + "` `" + selector.raw() + "`: "
                + String.join(", ", unserved) + (n == 1 ? " is" : " are")
                + " listed but no repository serves " + (n == 1 ? "it" : "them")
                + (ranked.size() > n ? "; older versions were not tried" : ""));
    }

    private static IllegalStateException reject(String group, String artifact, String raw) {
        return new IllegalStateException("platform dependency `"
                + group
                + ":"
                + artifact
                + "` `"
                + raw
                + "`: ranges are not allowed; use an exact, ^, ~, latest or snapshot version");
    }
}
