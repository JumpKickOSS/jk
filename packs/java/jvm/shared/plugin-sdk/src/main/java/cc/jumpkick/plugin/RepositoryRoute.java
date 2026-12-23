// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin;

import java.net.URI;
import java.util.Objects;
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
 */
public record RepositoryRoute(
        String id,
        URI url,
        @Nullable String username,
        @Nullable String secret,
        @Nullable URI proxy) {

    /** A route that goes direct. */
    public RepositoryRoute(String id, URI url, @Nullable String username, @Nullable String secret) {
        this(id, url, username, secret, null);
    }

    public RepositoryRoute {
        Objects.requireNonNull(id, "id");
        Objects.requireNonNull(url, "url");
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
        return new RepositoryRoute(id, url, username, secret, proxy);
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
