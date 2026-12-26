// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.repo.RepoMirrors;
import cc.jumpkick.resolver.MavenPackageSource;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.net.URI;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Function;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * Where a file a lock row pins is fetched from when this machine does not hold it. The row names
 * the repository that served it, and that one is asked, unless a repository claims the row's group:
 * then only a claimant is, whatever the row says, so a lock written before the claim, or by hand,
 * takes no coordinate to a repository that may not see it (the digest refuses other bytes). The
 * member's repositories are put together on the first row that needs them.
 */
final class RowRepositories {

    /** A repository's layout root, through its mirror, ending in a slash, and the realm of its login. */
    record From(String base, @Nullable String realm) {}

    private final Supplier<JkBuild> asks;
    private final Function<JkBuild, RepoGroup> group;
    private @Nullable JkBuild manifest;
    private @Nullable RepoGroup repos;

    /** Over {@code asks}, the member's manifest naming every repository it is asked of. */
    RowRepositories(Supplier<JkBuild> asks, Function<JkBuild, RepoGroup> group) {
        this.asks = asks;
        this.group = group;
    }

    /** The repository {@code module} at {@code version}, a row of {@code source}, is asked of; null when none may be. */
    @Nullable
    From of(String module, String version, @Nullable String source) {
        JkBuild eff = manifest();
        RepoGroup all = repos();
        int colon = module.indexOf(':');
        Coordinate coord = Coordinate.of(module.substring(0, colon), module.substring(colon + 1), version);
        if (all.claimed(coord)) return claimant(all, coord, source);
        if (source != null) {
            if (all.blocked().stream().anyMatch(r -> r.name().equals(name(source)))) return null;
            // The repository of that name as it is asked now: the user's configuration may give Maven
            // Central's another address.
            for (MavenRepo r : all.repos()) {
                if (!r.name().equals(name(source)) || r.name().equals(RepositorySpec.LOCAL_INSTALL)) continue;
                boolean central = r.name().equals(RepositorySpec.CENTRAL)
                        && RepositorySpec.isCentralHost(r.baseUrl().getHost());
                return new From(slashed(r.fetchBase()), central ? null : r.name());
            }
        }
        RepositorySpec repo = declared(eff, source);
        URI base = RepoMirrors.urlFor(repo.name(), repo.url()).orElse(repo.url());
        return new From(slashed(base), repo.equals(RepositorySpec.MAVEN_CENTRAL) ? null : repo.name());
    }

    /** The file of {@code coord} with {@code sha256}, fetched by this process into its content store. */
    Path fetched(Coordinate coord, String sha256) throws IOException {
        try {
            return repos().tryFetchArtifact(coord, sha256)
                    .orElseThrow(() -> new IOException("no repository has it"))
                    .fetched()
                    .cachePath();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new InterruptedIOException("fetching " + coord.toGav());
        }
    }

    /** Why no repository may be asked for {@code module}, a row of {@code source} ({@link #of} answers null): for a person. */
    String refusal(String module, @Nullable String source) {
        RepoGroup all = repos();
        List<String> claimants = all.claimantNames(module.substring(0, module.indexOf(':')));
        List<String> held = claimants.isEmpty() && source != null ? List.of(name(source)) : claimants;
        List<String> why = new ArrayList<>();
        for (RepositorySpec r : all.blocked()) {
            if (held.contains(r.name())) why.add(MavenPackageSource.blockedNote(r));
        }
        return why.isEmpty()
                ? "only `" + String.join("`, `", held) + "` may serve it, and it cannot be asked"
                : String.join("; ", why);
    }

    /** Whether the member's repositories still hold {@code at}: not one the user blocked, nor one only an older row names. */
    boolean asks(From at) {
        return repos().repos().stream().anyMatch(r -> slashed(r.fetchBase()).equals(at.base()));
    }

    /** The claimant the row names, else the first of them. */
    private static @Nullable From claimant(RepoGroup all, Coordinate coord, @Nullable String source) {
        MavenRepo pick = null;
        for (MavenRepo repo : all.repositoriesFor(coord)) {
            if (repo.name().equals(RepositorySpec.LOCAL_INSTALL)) continue;
            if (pick == null || source != null && repo.name().equals(name(source))) pick = repo;
        }
        if (pick == null) return null;
        return new From(slashed(pick.fetchBase()), pick.name());
    }

    private synchronized JkBuild manifest() {
        JkBuild m = manifest;
        if (m == null) manifest = m = asks.get();
        return m;
    }

    private synchronized RepoGroup repos() {
        RepoGroup r = repos;
        if (r == null) repos = r = group.apply(manifest());
        return r;
    }

    private static String slashed(URI base) {
        String b = base.toString();
        return b.endsWith("/") ? b : b + "/";
    }

    /** A row's source is {@code <name>+<url>}, or a name alone. */
    private static String name(String source) {
        int plus = source.indexOf('+');
        return plus < 0 ? source : source.substring(0, plus);
    }

    /** The repository a row came from: one the manifest declares by that id, else its URL's, else Maven Central. */
    private static RepositorySpec declared(JkBuild eff, @Nullable String source) {
        if (source == null) return RepositorySpec.MAVEN_CENTRAL;
        String name = name(source);
        for (RepositorySpec r : eff.repositories()) if (name.equals(r.name())) return r;
        if (!source.contains("+")) return RepositorySpec.MAVEN_CENTRAL;
        try {
            URI url = URI.create(source.substring(source.indexOf('+') + 1));
            // A row from Central, as its canonical host or the other that serves it directly.
            if (RepositorySpec.isCentralHost(url.getHost())) return RepositorySpec.MAVEN_CENTRAL;
            return new RepositorySpec(name, url);
        } catch (RuntimeException e) {
            return RepositorySpec.MAVEN_CENTRAL;
        }
    }
}
