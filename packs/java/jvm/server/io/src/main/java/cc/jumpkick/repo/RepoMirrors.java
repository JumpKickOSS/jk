// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.GlobalConfig;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.RepoSource;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.model.MirrorOf;
import cc.jumpkick.model.RepositoryMirror;
import cc.jumpkick.model.RepositorySpec;
import java.net.URI;
import java.util.List;
import java.util.Optional;
import java.util.function.BiFunction;
import org.jspecify.annotations.Nullable;

/**
 * Routes a repository through the mirror that stands in for it: the first {@code mirror-of} table
 * of {@code ~/.jk/config.toml} that matches, in file order, else the first {@code <mirror>} of
 * Maven's {@code settings.xml} that does.
 *
 * <p>The mirror is a transport rewrite and nothing else: the {@link MavenRepo} keeps its name and
 * its logical URL — what the lock's {@code source} and the store's origin key are built from — and
 * only the URL every request opens changes, sidecars and metadata included. The mirror's
 * credential is the one resolved for the mirror's own id, the way Maven reads the {@code <server>}
 * with the mirror's id.
 *
 * <p>A mirror never goes direct. One that is unreachable or refuses access fails the resolve
 * naming it ({@link MavenRepo}), and so does one jk refuses outright: a plaintext {@code http://}
 * {@code settings.xml} mirror on a network path, which has no table to say {@code allow-insecure}
 * in. The repository is never asked at its own URL in the mirror's place. A loopback mirror is
 * plaintext to nobody but this machine and is used.
 */
public final class RepoMirrors {

    private RepoMirrors() {}

    /** Reuse the configured source, or reconstruct a source recorded by the lock. */
    public static MavenRepo lockedSource(
            String source,
            List<MavenRepo> configured,
            Http http,
            Cas cas,
            RepoCredentialResolver creds,
            boolean m2integration) {
        RepoSource parsed = RepoSource.parse(source);
        String name = parsed.name();
        if (name == null) throw new IllegalArgumentException("invalid repository source: " + source);
        URI url = URI.create(parsed.url());
        for (MavenRepo repo : configured) {
            if (repo.name().equals(name) && repo.baseUrl().equals(url)) return repo;
        }
        var cred = creds.resolve(name, url, Optional.empty());
        return apply(new MavenRepo(name, url, http, cas, cred, m2integration));
    }

    /** The mirror that stands in for a repository, whichever file declared it. */
    private record Chosen(
            String id,
            URI url,
            Optional<RepoCredential> inline,
            String label,
            @Nullable String refusal) {}

    /**
     * {@code repo} routed through the mirror {@code natives} or, failing those, {@code settings}
     * names for its id and URL, with the credential {@code creds} resolves for the mirror; {@code
     * repo} itself when no mirror matches.
     */
    public static MavenRepo apply(
            MavenRepo repo, List<RepositoryMirror> natives, MavenSettings settings, RepoCredentialResolver creds) {
        Optional<Chosen> match = choose(repo.name(), repo.baseUrl(), natives, settings);
        if (match.isEmpty()) return repo;
        Chosen mirror = match.get();
        RepoCredential credential = mirror.refusal() != null
                ? RepoCredential.ANONYMOUS
                : creds.resolve(mirror.id(), mirror.url(), mirror.inline());
        MavenRepo mirrored = repo.mirroredThrough(
                new MavenRepo.Mirror(mirror.id(), mirror.url(), credential, mirror.label(), mirror.refusal()));
        // The mirror's credential is the one every request carries; a ${cmd:} helper's may have
        // expired, so a refusal re-runs it once, as it would for the repository itself.
        var refresh = creds.refresher(mirror.id(), mirror.url(), mirror.inline(), credential);
        return refresh == null ? mirrored : mirrored.refreshingCredentialWith(refresh);
    }

    /**
     * {@link #apply(MavenRepo, List, MavenSettings, RepoCredentialResolver)} for a caller that
     * authenticates elsewhere: the mirror is asked anonymously, over the transport {@code wrap}
     * makes of its own (the Java pack sends it through jkd, which holds the logins by the mirror's
     * id or host).
     */
    public static MavenRepo applyWithoutCredentials(
            MavenRepo repo,
            List<RepositoryMirror> natives,
            MavenSettings settings,
            BiFunction<String, RepoTransport, RepoTransport> wrap) {
        Optional<Chosen> match = choose(repo.name(), repo.baseUrl(), natives, settings);
        if (match.isEmpty()) return repo;
        Chosen mirror = match.get();
        return repo.mirroredThrough(
                new MavenRepo.Mirror(
                        mirror.id(), mirror.url(), RepoCredential.ANONYMOUS, mirror.label(), mirror.refusal()),
                own -> wrap.apply(mirror.id(), own));
    }

    /**
     * {@link #apply(MavenRepo, List, MavenSettings, RepoCredentialResolver)} over the mirrors this
     * machine declares and the request's environment — for a repository a POM declares, which has
     * no builder in hand.
     */
    public static MavenRepo apply(MavenRepo repo) {
        List<RepositoryMirror> natives = GlobalConfig.repositoryMirrors();
        MavenSettings settings = MavenSettings.current();
        if (natives.isEmpty() && settings.mirrors().isEmpty()) return repo;
        return apply(repo, natives, settings, RepoCredentialResolver.withEnv(BuildEnv.ambient(), settings));
    }

    /**
     * The URL of the mirror this machine declares for the repository {@code name} at {@code url},
     * without resolving its credential: for a caller that only needs to know where the requests go.
     */
    public static Optional<URI> urlFor(String name, URI url) {
        return choose(name, url, GlobalConfig.repositoryMirrors(), MavenSettings.current())
                .map(Chosen::url);
    }

    private static Optional<Chosen> choose(
            String name, URI url, List<RepositoryMirror> natives, MavenSettings settings) {
        for (RepositoryMirror mirror : natives) {
            if (mirror.matches(name, url)) {
                return Optional.of(new Chosen(
                        mirror.id(), mirror.url(), Optional.ofNullable(mirror.credential()), mirror.label(), null));
            }
        }
        return settings.mirrorFor(name, url)
                .map(m -> new Chosen(m.id(), m.url(), Optional.empty(), m.label(), refusal(m)));
    }

    /**
     * Why jk will not use {@code mirror}, or null when it will: a scheme-less URL, or plaintext
     * {@code http://} on a network path. Every repository it matches then fails to resolve, naming
     * it and the two ways out.
     */
    public static @Nullable String refusal(MavenSettings.Mirror mirror) {
        String scheme = mirror.url().getScheme();
        if (scheme == null) return "its URL has no scheme";
        if ("http".equalsIgnoreCase(scheme)
                && !RepositorySpec.loopback(mirror.url().getHost())) {
            return "it uses plain http; switch it to https, or declare it in ~/.jk/config.toml as"
                    + " [repositories." + mirror.id() + "] with url, mirror-of = ["
                    + String.join(
                            ", ",
                            MirrorOf.parse(mirror.mirrorOf()).tokens().stream()
                                    .map(t -> "\"" + t + "\"")
                                    .toList())
                    + "] and allow-insecure = true";
        }
        return null;
    }
}
