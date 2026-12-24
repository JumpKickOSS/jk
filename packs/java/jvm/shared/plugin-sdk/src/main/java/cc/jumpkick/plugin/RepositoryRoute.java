// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin;

import cc.jumpkick.host.GroupClaims.Claim;
import java.net.URI;
import java.util.Arrays;
import java.util.List;
import java.util.Objects;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * One remote repository as the engine routes it for this module: the repository's id, the URL a
 * request for it opens, and the credential that request carries — what a step declaring the {@code In.repositories()} input reads.
 *
 * <p>The URL is where jk itself would send the request, not the repository's declared address: a
 * {@code settings.xml} mirror stands in for the repository, and Maven Central is rewritten to its
 * mirror while Central is refusing this host. A step whose own resolver fetches outside the lock
 * (a framework's build-time closure) asks these, in this order, and never Central directly.
 *
 * @param id the repository's name in {@code [java.repositories]} (or a built-in: {@code central},
 *     {@code google}, {@code jumpkick})
 * @param url the URL requests open, no trailing slash required
 * @param username the basic-auth user, or null when the credential is a bearer token or none
 * @param secret the basic-auth password when {@code username} is set, the bearer token when it is
 *     not, or null for an anonymous repository
 * @param proxy the proxy requests to {@code url} go through, as {@code http://[user:password@]host[:port]},
 *     or null when they go direct: jk's own choice for that URL ({@code [network]} proxy, then
 *     {@code settings.xml}, then the shell's {@code HTTPS_PROXY}, with their bypass lists), so a
 *     step's resolver reaches the repository the way jk's own downloads do
 * @param claims the Maven groups the repository claims for itself: a resolver asks for a group a
 *     route claims only of its claimants ({@link cc.jumpkick.host.GroupClaims#claimants})
 * @param blocked the claims of the repositories the project blocks, the same on every route: they
 *     hold beside {@code claims}, and a group whose strongest claim is one of them is asked of nobody
 */
public record RepositoryRoute(
        String id,
        URI url,
        @Nullable String username,
        @Nullable String secret,
        @Nullable URI proxy,
        List<Claim> claims,
        List<Claim> blocked) {

    /** A route that goes direct and claims nothing. */
    public RepositoryRoute(String id, URI url, @Nullable String username, @Nullable String secret) {
        this(id, url, username, secret, null, List.of(), List.of());
    }

    public RepositoryRoute {
        Objects.requireNonNull(id, "id");
        Objects.requireNonNull(url, "url");
        claims = List.copyOf(claims);
        blocked = List.copyOf(blocked);
        if (username != null && secret == null) {
            throw new IllegalArgumentException("repository `" + id + "` names a user without a password");
        }
    }

    /** An anonymous route. */
    public static RepositoryRoute anonymous(String id, URI url) {
        return new RepositoryRoute(id, url, null, null);
    }

    /** This route through {@code proxy}, or direct when it is null. */
    public RepositoryRoute through(@Nullable URI proxy) {
        return new RepositoryRoute(id, url, username, secret, proxy, claims, blocked);
    }

    /** This route claiming {@code claims}. */
    public RepositoryRoute claiming(List<Claim> claims) {
        return new RepositoryRoute(id, url, username, secret, proxy, claims, blocked);
    }

    /** This route beside {@code blocked}, the claims of the repositories never asked. */
    public RepositoryRoute beside(List<Claim> blocked) {
        return new RepositoryRoute(id, url, username, secret, proxy, claims, blocked);
    }

    /** {@link #claims} as one line of text, which {@link #parseClaims} reads back; null for none. */
    public @Nullable String claimsText() {
        return claimsText(claims);
    }

    public static @Nullable String claimsText(List<Claim> claims) {
        return claims.isEmpty() ? null : claims.stream().map(Claim::text).collect(Collectors.joining(" "));
    }

    public static List<Claim> parseClaims(@Nullable String text) {
        if (text == null || text.isBlank()) return List.of();
        return Arrays.stream(text.strip().split("\\s+")).map(Claim::parse).toList();
    }

    /** True when requests carry no credential. */
    public boolean anonymous() {
        return secret == null;
    }

    /** True when the credential is a bearer token rather than a user and password. */
    public boolean bearer() {
        return username == null && secret != null;
    }
}
