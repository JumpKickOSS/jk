// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The number a writer pins when the user named a coordinate without a version: the newest stable
 * release the repositories advertise. {@code jk add}, {@code jk new} and MCP {@code deps} write
 * this number into {@code jk.toml}; nothing writes {@code latest}.
 */
public final class StableVersions {

    private StableVersions() {}

    /**
     * Newest stable release of {@code group:artifact} in {@code repos}. Offline only the {@linkplain
     * MavenRepo#local local} repositories the coordinate is asked of answer, from the disk: what the
     * store holds from a remote repository is no account of its current release.
     *
     * @throws IOException when no repository could be reached, none advertises the coordinate, or
     *     every advertised release is a pre-release; offline, when no local repository lists it; a
     *     coordinate with no versions names the near miss the local store or the catalog knows
     *     ({@link NearMisses})
     */
    public static String newest(RepoGroup repos, String group, String artifact) throws IOException {
        String coord = group + ":" + artifact;
        @Nullable List<String> available;
        try {
            if (offline()) {
                available = localVersions(repos, group, artifact);
            } else {
                RepoGroup.Listing listing = repos.listing(Coordinate.of(group, artifact, "0"));
                available = listing.versions();
                // One that refused or did not answer may be the one that has it: never "no such module".
                if (available.isEmpty() && !listing.silent().isEmpty()) {
                    throw unanswered(coord, listing);
                }
            }
        } catch (UncheckedIOException e) {
            throw new IOException("could not look up the newest version of " + coord + ": " + Errors.text(e), e);
        } catch (IOException e) {
            if (e instanceof Unanswered) throw e;
            throw new IOException(
                    "could not look up the newest version of " + coord + ": " + e.getMessage() + "; pass one as "
                            + coord + ":<version>",
                    e);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("interrupted while looking up the current version of " + coord, e);
        }
        if (available == null) {
            throw new IOException(Errors.OFFLINE + "the newest version of " + coord + " is not known: "
                    + Errors.ONLINE_ONCE + ", or pass a version as " + coord + ":<version>");
        }
        String stable = newestOf(available, true);
        if (stable != null) return stable;
        String any = newestOf(available, false);
        if (any != null) {
            throw new IOException(coord + " has no stable release; to use the pre-release, pass " + coord + ":" + any);
        }
        throw new IOException(noSuchModule(group, artifact));
    }

    /**
     * The releases the {@linkplain MavenRepo#local local} repositories {@code group:artifact} is
     * asked of list, read from the disk; null when none of them is local, or none lists the
     * coordinate while a remote one, asked nothing offline, might.
     */
    private static @Nullable List<String> localVersions(RepoGroup repos, String group, String artifact)
            throws IOException, InterruptedException {
        Coordinate coord = Coordinate.of(group, artifact, "0");
        List<MavenRepo> asked = repos.repositoriesFor(coord);
        LinkedHashSet<String> union = new LinkedHashSet<>();
        boolean anyLocal = false;
        for (MavenRepo repo : asked) {
            // What this machine installed is no account of the newest release; it is asked only
            // for a version a resolve names.
            if (!repo.local() || !repo.servesReleases() || repos.isLocalInstall(repo)) continue;
            anyLocal = true;
            union.addAll(repo.availableVersions(coord));
        }
        if (!anyLocal || (union.isEmpty() && !asked.stream().allMatch(MavenRepo::local))) return null;
        return List.copyOf(union);
    }

    /** No repository lists the package and some gave no account of it; the text names each and why. */
    private static final class Unanswered extends IOException {
        Unanswered(String message, @Nullable Throwable cause) {
            super(message, cause);
        }
    }

    private static Unanswered unanswered(String coord, RepoGroup.Listing listing) {
        List<String> said = new ArrayList<>();
        Throwable first = null;
        for (Map.Entry<MavenRepo, RepoGroup.Silence> e : listing.silent().entrySet()) {
            IOException why = e.getValue().why();
            if (first == null) first = why;
            said.add("repository " + e.getKey().name() + " could not be asked: " + Errors.text(why));
        }
        return new Unanswered(
                "no repository that answered has " + coord + "; " + String.join("; ", said)
                        + "; to add it unasked, pass a version as " + coord + ":<version>",
                first);
    }

    private static boolean offline() {
        return SessionContext.current().config().offlineOr(false);
    }

    /**
     * {@code no g:a in the configured repositories; did you mean g2:a?}, or {@code check the group
     * and artifact} when no near miss is known.
     */
    static String noSuchModule(String group, String artifact) {
        List<String> near = NearMisses.of(group, artifact, JkStores.store(), LibraryCatalog.layered());
        String tail =
                near.isEmpty() ? "check the group and artifact" : "did you mean " + String.join(" or ", near) + "?";
        return "no " + group + ":" + artifact + " in the configured repositories; " + tail;
    }

    private static @Nullable String newestOf(List<String> versions, boolean stableOnly) {
        String best = null;
        for (String v : versions) {
            if (stableOnly && !Versions.isStable(v)) continue;
            if (best == null || Versions.compare(v, best) > 0) best = v;
        }
        return best;
    }
}
