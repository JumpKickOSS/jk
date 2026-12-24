// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.quarkus;

import cc.jumpkick.host.GroupClaims;
import cc.jumpkick.host.GroupClaims.Claim;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.RepositoryRoute;
import java.io.IOException;
import java.net.URI;
import java.net.URISyntaxException;
import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.eclipse.aether.DefaultRepositorySystemSession;
import org.eclipse.aether.RepositorySystemSession;
import org.eclipse.aether.repository.Authentication;
import org.eclipse.aether.repository.MirrorSelector;
import org.eclipse.aether.repository.Proxy;
import org.eclipse.aether.repository.ProxySelector;
import org.eclipse.aether.repository.RemoteRepository;
import org.eclipse.aether.util.repository.AuthenticationBuilder;
import org.jspecify.annotations.Nullable;

/**
 * The remote repositories the engine routed for the module, carried from the plugin worker to the
 * forked Maven resolver as one JSONL file — {@code id}, {@code url}, and the credential — and read
 * back as Aether's {@link RemoteRepository} list, in the same order.
 *
 * <p>The fork's resolver reads its deployment closure — Quarkus's build-time jars, which jk's lock
 * does not carry — from exactly these: the module's {@code [java.repositories]} over the built-in
 * remotes, each at the URL jk itself opens. Maven's own defaults (Central, the user's
 * {@code settings.xml} repositories) are never consulted, so Central refusing this host is answered
 * by jk's mirror window, not by a failed package step.
 */
final class RepositoryRoutes {

    /** One routed remote: what one JSONL line says. */
    record Route(
            String id,
            String url,
            @Nullable String username,
            @Nullable String secret,
            @Nullable String proxy,
            List<Claim> claims) {

        Route(String id, String url, @Nullable String username, @Nullable String secret) {
            this(id, url, username, secret, null, List.of());
        }
    }

    private static final String ID = "id";
    private static final String URL = "url";
    private static final String USERNAME = "username";
    private static final String SECRET = "secret";
    private static final String PROXY = "proxy";
    private static final String CLAIMS = "claims";

    private final List<Route> routes;

    private RepositoryRoutes(List<Route> routes) {
        this.routes = List.copyOf(routes);
    }

    static RepositoryRoutes of(List<Route> routes) {
        return new RepositoryRoutes(routes);
    }

    /** Write {@code routes} for a fork; the file carries credentials and belongs to the caller to delete. */
    static void write(List<RepositoryRoute> routes, Path file) throws IOException {
        List<String> lines = new ArrayList<>();
        for (RepositoryRoute r : routes) {
            lines.add(JsonFields.object()
                    .string(ID, r.id())
                    .string(URL, r.url().toString())
                    .optionalString(USERNAME, r.username())
                    .optionalString(SECRET, r.secret())
                    .optionalString(PROXY, r.proxy() == null ? null : r.proxy().toString())
                    .optionalString(CLAIMS, r.claimsText())
                    .finish());
        }
        Files.write(file, lines, StandardCharsets.UTF_8);
    }

    /**
     * Read the file {@link #write} produced; a blank line is skipped, a line without id or url
     * refused by its number, never its text, which may hold a credential.
     */
    static RepositoryRoutes read(Path file) throws IOException {
        List<Route> out = new ArrayList<>();
        int number = 0;
        for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
            number++;
            if (line.isBlank()) continue;
            @Nullable String id = Jsonl.str(line, ID);
            @Nullable String url = Jsonl.str(line, URL);
            if (id == null || url == null) {
                throw new IOException("repository route without id or url on line " + number);
            }
            out.add(new Route(
                    id,
                    url,
                    Jsonl.str(line, USERNAME),
                    Jsonl.str(line, SECRET),
                    Jsonl.str(line, PROXY),
                    RepositoryRoute.parseClaims(Jsonl.str(line, CLAIMS))));
        }
        return new RepositoryRoutes(out);
    }

    List<Route> routes() {
        return routes;
    }

    /**
     * Aether's view: one {@code default}-layout remote per route, in order, a basic credential
     * attached where the route names a user. A bearer token rides the session instead — see
     * {@link #attachBearerTokens}.
     */
    List<RemoteRepository> remoteRepositories() {
        List<RemoteRepository> out = new ArrayList<>(routes.size());
        for (Route r : routes) out.add(remote(r).build());
        return out;
    }

    private static RemoteRepository.Builder remote(Route r) {
        RemoteRepository.Builder b = new RemoteRepository.Builder(r.id(), "default", r.url());
        if (r.username() != null && r.secret() != null) {
            b.setAuthentication(new AuthenticationBuilder()
                    .addUsername(r.username())
                    .addPassword(r.secret())
                    .build());
        }
        Proxy proxy = proxyOf(r);
        if (proxy != null) b.setProxy(proxy);
        return b;
    }

    /** The route's proxy as Aether's, its credential riding as the proxy's authentication; null to go direct. */
    static @Nullable Proxy proxyOf(Route r) {
        if (r.proxy() == null) return null;
        URI uri = URI.create(r.proxy().contains("://") ? r.proxy() : "http://" + r.proxy());
        int port = uri.getPort() != -1 ? uri.getPort() : "https".equalsIgnoreCase(uri.getScheme()) ? 443 : 80;
        Authentication auth = null;
        String userInfo = uri.getRawUserInfo();
        if (userInfo != null) {
            int colon = userInfo.indexOf(':');
            String user = decode(colon < 0 ? userInfo : userInfo.substring(0, colon));
            String password = colon < 0 ? "" : decode(userInfo.substring(colon + 1));
            auth = new AuthenticationBuilder()
                    .addUsername(user)
                    .addPassword(password)
                    .build();
        }
        String type = "https".equalsIgnoreCase(uri.getScheme()) ? Proxy.TYPE_HTTPS : Proxy.TYPE_HTTP;
        return new Proxy(type, uri.getHost(), port, auth);
    }

    private static String decode(String s) {
        return URLDecoder.decode(s, StandardCharsets.UTF_8);
    }

    /**
     * Route each repository through the proxy jk chose for its URL — the routes carry jk's own
     * choice ({@code [network]}, then {@code settings.xml}, then the shell, with their bypass
     * lists), so it stands over the session's, which reads {@code settings.xml} alone. A
     * repository no route names keeps the session's choice. A session that cannot take a
     * selector (read-only) keeps its own, and says so.
     */
    void attachProxies(RepositorySystemSession session) {
        if (!(session instanceof DefaultRepositorySystemSession mutable)) return;
        Map<String, Route> byUrl = new LinkedHashMap<>();
        Map<String, Route> byId = new LinkedHashMap<>();
        for (Route r : routes) {
            byUrl.putIfAbsent(trimSlash(r.url()), r);
            byId.putIfAbsent(r.id(), r);
        }
        @Nullable ProxySelector previous = mutable.getProxySelector();
        try {
            mutable.setProxySelector(repository -> {
                Route route = byUrl.get(trimSlash(repository.getUrl()));
                if (route == null) route = byId.get(repository.getId());
                if (route != null) return proxyOf(route);
                return previous == null ? null : previous.getProxy(repository);
            });
        } catch (IllegalStateException readOnly) {
            System.err.println("jk-quarkus: warning: JumpKick's proxy settings not applied; using settings.xml's");
        }
    }

    private static String trimSlash(String url) {
        return url.endsWith("/") ? url.substring(0, url.length() - 1) : url;
    }

    /**
     * Send a repository a dependency POM declares under one of these ids — Maven's super POM
     * declares {@code central} at Central's own address, and Aether keeps that beside the list it
     * was given — to the route's URL with the route's credential, the way Maven's {@code
     * <mirrorOf>} does. A repository under no route's id keeps whatever the session's own
     * selector says. A session that cannot take a selector (read-only) is left as it is.
     */
    void attachMirrors(RepositorySystemSession session) {
        if (!(session instanceof DefaultRepositorySystemSession mutable)) return;
        Map<String, Route> byId = new LinkedHashMap<>();
        for (Route r : routes) byId.putIfAbsent(r.id(), r);
        @Nullable MirrorSelector previous = mutable.getMirrorSelector();
        try {
            mutable.setMirrorSelector(repository -> {
                Route route = byId.get(repository.getId());
                if (route == null) return previous == null ? null : previous.getMirror(repository);
                if (route.url().equals(repository.getUrl())) return null;
                return remote(route)
                        .setMirroredRepositories(List.of(repository))
                        .build();
            });
        } catch (IllegalStateException readOnly) {
            System.err.println("jk-quarkus: warning: JumpKick's repository routing not applied to POM repositories");
        }
    }

    /**
     * Give each bearer-token route its {@code Authorization} header, the way Aether's HTTP
     * transport reads per-repository headers off the session. A session that cannot take a
     * property (read-only) leaves the repository anonymous, and says so.
     */
    void attachBearerTokens(RepositorySystemSession session) {
        for (Route r : routes) {
            if (r.username() != null || r.secret() == null) continue;
            if (session instanceof DefaultRepositorySystemSession mutable) {
                try {
                    mutable.setConfigProperty(
                            HTTP_HEADERS + "." + r.id(), Map.of("Authorization", "Bearer " + r.secret()));
                    continue;
                } catch (IllegalStateException readOnly) {
                    // fall through to the note
                }
            }
            System.err.println(
                    "jk-quarkus: warning: repository " + r.id() + " bearer token not sent; asking anonymously");
        }
    }

    /** Whether a repository claims any group. */
    boolean claim() {
        return routes.stream().anyMatch(r -> !r.claims().isEmpty());
    }

    /**
     * Whether the repository at {@code url} may be asked for {@code resource}, a path of Maven's
     * layout: no repository claims the group it is of, or this one does.
     */
    boolean mayAsk(String url, String resource) {
        if (!claim()) return true;
        List<List<Claim>> claims = routes.stream().map(Route::claims).toList();
        String at = trimSlash(url);
        for (String group : groups(resource)) {
            List<Integer> claimants = GroupClaims.claimants(claims, group);
            if (!claimants.isEmpty()
                    && claimants.stream()
                            .noneMatch(i -> trimSlash(routes.get(i).url()).equals(at))) return false;
        }
        return true;
    }

    /**
     * The groups {@code resource} may be of: {@code g/a/v/file} for an artifact's file, {@code
     * g/a/maven-metadata.xml}, {@code g/a/v/maven-metadata.xml} or a plugin group's {@code
     * g/maven-metadata.xml} for a version list, whose path does not say which it is.
     */
    private static List<String> groups(String resource) {
        String path = resource.startsWith("/") ? resource.substring(1) : resource;
        String[] parts = path.split("/");
        List<String> out = new ArrayList<>();
        boolean list = parts[parts.length - 1].startsWith("maven-metadata");
        for (int less = list ? 1 : 3; less <= 3; less++) {
            if (parts.length > less) out.add(String.join(".", List.of(parts).subList(0, parts.length - less)));
        }
        return out;
    }

    /** Aether's per-repository header table key ({@code ConfigurationProperties.HTTP_HEADERS}). */
    static final String HTTP_HEADERS = "aether.connector.http.headers";

    /** The ids and URLs in order, for the augment's log line; no credential a URL carries. */
    String describe() {
        StringBuilder b = new StringBuilder();
        for (Route r : routes) {
            if (b.length() > 0) b.append(", ");
            b.append(r.id()).append('=').append(withoutCredentials(r.url()));
            Proxy proxy = proxyOf(r);
            // Where the proxy listens, never its credential.
            if (proxy != null)
                b.append(" via proxy ").append(proxy.getHost()).append(':').append(proxy.getPort());
        }
        return b.toString();
    }

    /** {@code url} without its user info, query or fragment, where a token can ride. */
    static String withoutCredentials(String url) {
        try {
            URI uri = new URI(url);
            return new URI(uri.getScheme(), null, uri.getHost(), uri.getPort(), uri.getPath(), null, null).toString();
        } catch (URISyntaxException malformed) {
            return "(malformed url)";
        }
    }
}
