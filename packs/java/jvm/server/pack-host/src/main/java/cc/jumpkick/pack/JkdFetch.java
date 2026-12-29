// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.forge.ForgeKind;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.http.HttpStatusException;
import cc.jumpkick.http.OfflineException;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.RepoTransport;
import java.io.ByteArrayInputStream;
import java.io.FilterInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * A repository's requests sent through jkd (the pack contract's {@code fetch/get}): jkd adds the
 * login it holds for the repository's id ({@code realm}) or its host, uses its proxies, and
 * writes the body to a file under the pack's cache directory, which this reads and removes. So the
 * solve reaches a private repository while the pack never handles a secret. A URL that is not
 * {@code http(s)} ({@code file:}, an object store) stays on jk's own transport.
 */
final class JkdFetch implements RepoTransport {

    /** What jkd does for this process at a registry: fetch/get, and the logins a client of its own needs. */
    interface Caller {
        Map<String, Object> fetch(String url, @Nullable String realm) throws IOException, InterruptedException;

        /**
         * A GET, or a POST of the file at {@code bodyPath} (a query API's), as jkd sends it. {@code
         * ifNoneMatch} is the ETag of the copy a GET's caller holds, which jkd may answer {@code
         * notModified} for; a caller that cannot send it answers the document. {@code signed} are the
         * headers of a GET this process signed itself (an object store's), which jkd sends as they are.
         */
        default Map<String, Object> fetch(
                String url,
                @Nullable String realm,
                String method,
                @Nullable String bodyPath,
                @Nullable String contentType,
                @Nullable String ifNoneMatch,
                Map<String, String> signed)
                throws IOException, InterruptedException {
            if (method.equals("GET") && bodyPath == null) return fetch(url, realm);
            throw new IOException("this fetch/get sends GET only, not " + method + " " + SafeUri.forMessage(url));
        }

        /**
         * The login jkd sends a request to {@code url} under {@code realm} (creds/login): jkd alone reads
         * its login store. One that is stored and may not be used is a {@link Rpc.Failure} naming its file.
         */
        default RepoCredential login(@Nullable String realm, URI url) {
            return RepoCredential.ANONYMOUS;
        }

        /**
         * Of {@code names}, the variables set in the environment of the job this request serves
         * (job/env); null when jkd holds none for it.
         */
        default @Nullable Map<String, String> env(List<String> names) {
            return null;
        }

        /** The token jkd holds for a git forge (creds/forge), under the same rule. */
        default Optional<String> forgeToken(ForgeKind kind, String host) {
            return Optional.empty();
        }
    }

    private final Caller jkd;
    private final String realm;
    private final RepoTransport own;
    /** jk's version-list cache ({@code <store>/metadata}, as {@link MavenMetadataCache}), or null. */
    private final @Nullable Path metadata;
    /** Told of each version list answered from the copy kept at {@code kept} because its repository was not heard from. */
    interface StaleList {
        void answered(String realm, IOException refused, Instant kept);
    }

    private final @Nullable StaleList stale;

    /** jk's Maven Central failover window ({@link CentralMirror#standard()}). */
    private final CentralMirror mirror;

    /**
     * Over {@code metadata}, jk's version-list cache: a repository's {@code maven-metadata.xml}
     * is answered from it for a day ({@link MavenMetadataCache#DEFAULT_TTL}) without a request,
     * and from a stale copy when the repository refuses or cannot be reached (Maven Central's
     * HTTP 429), as jk's engine answers it; a loopback repository's never is. {@code jk update} and
     * {@code jk outdated} ask for each list kept from before they began ({@link
     * MavenMetadataCache#distrusts}).
     */
    JkdFetch(Caller jkd, String realm, RepoTransport own, @Nullable Path metadata) {
        this(jkd, realm, own, metadata, CentralMirror.standard());
    }

    /** As above, telling {@code stale} of a version list its repository did not answer for. */
    JkdFetch(Caller jkd, String realm, RepoTransport own, @Nullable Path metadata, @Nullable StaleList stale) {
        this(jkd, realm, own, metadata, CentralMirror.standard(), stale);
    }

    /** As above, failing over to {@code mirror} when Maven Central refuses (a test's isolated one). */
    JkdFetch(Caller jkd, String realm, RepoTransport own, @Nullable Path metadata, CentralMirror mirror) {
        this(jkd, realm, own, metadata, mirror, null);
    }

    JkdFetch(
            Caller jkd,
            String realm,
            RepoTransport own,
            @Nullable Path metadata,
            CentralMirror mirror,
            @Nullable StaleList stale) {
        this.jkd = jkd;
        this.realm = realm;
        this.own = own;
        this.metadata = metadata;
        this.mirror = mirror;
        this.stale = stale;
    }

    /**
     * The cached body file of {@code uri}, when it is a version list this cache may hold. A
     * snapshot's own metadata, which names its current build, is not one: every deploy moves it.
     */
    private @Nullable Path listing(URI uri) {
        if (metadata == null || uri.getPath() == null || !uri.getPath().endsWith("/maven-metadata.xml")) return null;
        if (uri.getPath().endsWith("-SNAPSHOT/maven-metadata.xml")) return null;
        if (RepositorySpec.loopback(uri.getHost())) return null;
        return metadata.resolve(Hashing.sha256Hex(uri.toString()));
    }

    /**
     * Where a release file's "not found" is kept for the version lists' day ({@link
     * MavenMetadataCache#DEFAULT_TTL}): a file named by the URL's hash under {@code
     * <metadata>/misses}, whose age is the miss's. {@link cc.jumpkick.repo.RepoMisses} keeps misses
     * for the life of this process; this keeps them across pack host processes, so a project that
     * declares a repository ahead of Central (a POM's snapshot repository: spock-example's) does not
     * ask it again for every coordinate on each resolve after a restart or an idle-out (the warm
     * first build after jk import asked it 104 times). A version list is the catalog
     * cache's; a snapshot's file can appear at any time; a loopback repository is not remembered.
     */
    private @Nullable Path missFile(URI uri) {
        if (metadata == null || uri.getPath() == null) return null;
        String path = uri.getPath();
        if (path.endsWith("/maven-metadata.xml") || path.contains("-SNAPSHOT")) return null;
        if (RepositorySpec.loopback(uri.getHost())) return null;
        return metadata.resolve("misses").resolve(Hashing.sha256Hex(uri.toString()));
    }

    /** The checksum and signature suffixes a repository publishes beside a file. */
    private static final List<String> SIDECARS = List.of(".sha1", ".sha256", ".sha512", ".md5", ".asc");

    /** The file {@code uri} is a checksum or signature of, when it is one. */
    static Optional<URI> sidecarBody(URI uri) {
        String s = uri.toString();
        if (uri.getRawQuery() != null || uri.getRawFragment() != null) return Optional.empty();
        for (String suffix : SIDECARS) {
            if (s.endsWith(suffix) && s.length() > suffix.length()) {
                return Optional.of(URI.create(s.substring(0, s.length() - suffix.length())));
            }
        }
        return Optional.empty();
    }

    /** A miss kept within {@code ttl}. */
    private static boolean knownMiss(Path miss, Duration ttl) {
        try {
            return within(ttl, Files.getLastModifiedTime(miss).toInstant());
        } catch (IOException absent) {
            return false;
        }
    }

    /**
     * Held while a miss is written or judged and deleted: members resolved side by side forget and ask
     * for one file.
     */
    private static final Object MISSES = new Object();

    /** Record {@code miss} when the repository answered not found, else forget it. */
    private static void keepMiss(Path miss, boolean notFound) {
        synchronized (MISSES) {
            writeMiss(miss, notFound);
        }
    }

    private static void writeMiss(Path miss, boolean notFound) {
        try {
            if (notFound) {
                Files.createDirectories(miss.getParent());
                Files.write(miss, new byte[0]);
            } else {
                Files.deleteIfExists(miss);
            }
        } catch (IOException notKept) {
            // Only a request saved next time is lost.
        }
    }

    /**
     * Each miss is judged by its own age, the file's and those of the checksums beside it: a file may
     * arrive after its checksum was missed, and the checksum with it. One answered since {@code asOf}
     * stays: another member just asked.
     */
    @Override
    public void forgetMiss(URI uri, Instant asOf) {
        Path file = missFile(uri);
        if (file == null) return;
        List<Path> kept = new ArrayList<>(List.of(file));
        for (String suffix : SIDECARS) kept.add(Objects.requireNonNull(missFile(URI.create(uri + suffix))));
        synchronized (MISSES) {
            for (Path miss : kept) if (answeredBefore(miss, asOf)) writeMiss(miss, false);
        }
    }

    /** Whether {@code miss} is remembered from before {@code asOf}. */
    private static boolean answeredBefore(Path miss, Instant asOf) {
        try {
            return Files.getLastModifiedTime(miss).toInstant().isBefore(asOf);
        } catch (IOException notRemembered) {
            return false;
        }
    }

    private static boolean fresh(Path body) throws IOException {
        if (!Files.isRegularFile(body) || Files.size(body) == 0) return false;
        Instant kept = Files.getLastModifiedTime(body).toInstant();
        return within(MavenMetadataCache.DEFAULT_TTL, kept) && !MavenMetadataCache.distrusts(kept);
    }

    /** A list's miss kept within its hour, which the session trusts. */
    private static boolean knownListMiss(Path miss) throws IOException {
        return knownMiss(miss, LISTING_MISS_TTL)
                && !MavenMetadataCache.distrusts(Files.getLastModifiedTime(miss).toInstant());
    }

    private static boolean within(Duration ttl, Instant kept) {
        return Duration.between(kept, Clock.SYSTEM.instant()).compareTo(ttl) < 0;
    }

    /**
     * How long a repository's "no such version list" is answered without asking: {@link
     * cc.jumpkick.repo.RepoMisses}' hour for catalogs, kept beside the cache so a pack host that
     * restarted does not ask again every repository that lacks the artifact.
     */
    static final Duration LISTING_MISS_TTL = Duration.ofHours(1);

    /**
     * A version list through the cache: fresh from disk, else from jkd (kept), else stale. While
     * Maven Central refuses this network ({@link CentralMirror#route}) a Central list is the
     * mirror's, kept under the mirror's URL: a Central list kept from before the refusal can name a
     * release the mirror does not serve yet, and the mirror's list, which can lag, never stands in
     * for Central's once the refusal is over.
     */
    private Optional<byte[]> cachedListing(URI uri) throws IOException, InterruptedException {
        URI asked = mirror.route(uri);
        Path body = Objects.requireNonNull(listing(asked), "listing");
        if (fresh(body)) return Optional.of(Files.readAllBytes(body));
        Path miss = body.resolveSibling(body.getFileName() + ".miss");
        if (!Files.isRegularFile(body) && knownListMiss(miss)) return Optional.empty();
        Path p;
        try {
            p = get(asked);
        } catch (IOException refused) {
            if (!Files.isRegularFile(body) || Files.size(body) == 0) throw refused;
            if (stale != null)
                stale.answered(realm, refused, Files.getLastModifiedTime(body).toInstant());
            return Optional.of(Files.readAllBytes(body));
        }
        // Central's refusal of this very request sent it to the mirror (route): the mirror's answer.
        URI answered = mirror.route(asked);
        if (!answered.equals(asked)) {
            body = Objects.requireNonNull(listing(answered), "listing");
            miss = body.resolveSibling(body.getFileName() + ".miss");
        }
        keepMiss(miss, p == null);
        if (p == null) return Optional.empty();
        try {
            byte[] b = Files.readAllBytes(p);
            Files.createDirectories(body.getParent());
            AtomicWrites.replace(body, b);
            // No validators: jk's engine sends a plain GET for this body once it is a day old.
            Files.deleteIfExists(body.resolveSibling(body.getFileName() + ".h"));
            return Optional.of(b);
        } finally {
            Files.deleteIfExists(p);
        }
    }

    /** {@code rpc}'s peer as a {@link Caller}: jkd's error as a transport raises it ({@link #refusal}). */
    static Caller over(Rpc rpc) {
        return new Caller() {
            @Override
            public Map<String, Object> fetch(String url, @Nullable String realm)
                    throws IOException, InterruptedException {
                return fetch(url, realm, "GET", null, null, null, Map.of());
            }

            @Override
            public Map<String, Object> fetch(
                    String url,
                    @Nullable String realm,
                    String method,
                    @Nullable String bodyPath,
                    @Nullable String contentType,
                    @Nullable String ifNoneMatch,
                    Map<String, String> signed)
                    throws IOException, InterruptedException {
                try {
                    return rpc.call(
                            "fetch/get",
                            J.obj(
                                    "url", url,
                                    "realm", realm,
                                    "token", Rpc.requestToken(),
                                    "root", Rpc.requestRoot(),
                                    "method", method.equals("GET") ? null : method,
                                    "bodyPath", bodyPath,
                                    "contentType", contentType,
                                    "ifNoneMatch", ifNoneMatch,
                                    "signed", signed.isEmpty() ? null : signed));
                } catch (Rpc.Failure f) {
                    throw refusal(f);
                }
            }

            @Override
            public RepoCredential login(@Nullable String realm, URI url) {
                return credential(asked("creds/login", J.obj("realm", realm, "url", url.toString())));
            }

            @Override
            public Optional<String> forgeToken(ForgeKind kind, String host) {
                String token = credential(asked("creds/forge", J.obj("forge", kind.id(), "host", host)))
                        .secret();
                return token == null || token.isEmpty() ? Optional.empty() : Optional.of(token);
            }

            @Override
            public @Nullable Map<String, String> env(List<String> names) {
                Map<String, Object> answer = asked("job/env", J.obj("names", List.copyOf(names)));
                if (J.bool(answer, "unknown")) return null;
                Map<String, String> set = new LinkedHashMap<>();
                J.map(answer, "vars").forEach((k, v) -> set.put(k, String.valueOf(v)));
                return set;
            }

            private Map<String, Object> asked(String method, Map<String, Object> params) {
                params.put("token", Rpc.requestToken());
                params.put("root", Rpc.requestRoot());
                try {
                    return rpc.call(method, params);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    throw new IllegalStateException(method + ": interrupted", e);
                }
            }
        };
    }

    /**
     * The whole environment of whoever asked for the request this thread serves (job/env). One who sent
     * none (HTTP, MCP) gets this process's own, with the proxies jkd goes through, which it does not name.
     */
    static Map<String, String> askersEnv(Rpc rpc) throws InterruptedException {
        Map<String, Object> answer =
                rpc.call("job/env", J.obj("all", true, "token", Rpc.requestToken(), "root", Rpc.requestRoot()));
        Map<String, String> out = ChildEnv.map();
        if (J.bool(answer, "unknown")) out.putAll(ProcessEnv.all());
        J.map(answer, "vars").forEach((k, v) -> out.put(k, String.valueOf(v)));
        return out;
    }

    /**
     * The caller's shell as jkd holds it for the job this request serves, each variable asked for
     * once: a worker's execution carries no environment of its own. Where jkd has none, this
     * process's.
     */
    static Function<String, @Nullable String> shell(@Nullable Caller through) {
        Function<String, @Nullable String> own = BuildEnv.ambient();
        if (through == null) return own;
        Map<String, Optional<String>> asked = new HashMap<>();
        return name -> {
            Optional<String> known = asked.get(name);
            if (known == null) {
                Map<String, String> job = through.env(List.of(name));
                known = Optional.ofNullable(job == null ? own.apply(name) : job.get(name));
                asked.put(name, known);
            }
            return known.orElse(null);
        };
    }

    /** A login as jkd answers one: {@code scheme}, {@code username} and {@code secret}, or none. */
    static RepoCredential credential(Map<String, Object> answer) {
        String secret = J.str(answer, "secret", "");
        return switch (J.str(answer, "scheme", "")) {
            case "basic" -> new RepoCredential.Basic(J.str(answer, "username", ""), secret);
            case "bearer" -> new RepoCredential.Bearer(secret);
            default -> RepoCredential.ANONYMOUS;
        };
    }

    private static boolean http(URI uri) {
        String s = uri.getScheme() == null ? "" : uri.getScheme().toLowerCase(Locale.ROOT);
        return s.equals("http") || s.equals("https");
    }

    /**
     * The file jkd wrote for {@code uri}, or null when the repository has no such document. An
     * offline session asks nothing: jk's {@link OfflineException}, which jk's callers answer from
     * what the store holds (as its HTTP client throws it), and jkd refuses one anyway.
     */
    private @Nullable Path get(URI uri) throws IOException, InterruptedException {
        if (SessionContext.current().config().offlineOr(false)) throw new OfflineException(uri);
        // JK_PACK_JAVA_OFFLINE (tests, machines without a network): nothing leaves this machine.
        if (Resolutions.offlineByEnv() && !RepositorySpec.loopback(uri.getHost())) throw new OfflineException(uri);
        Path miss = missFile(uri);
        // A forced session asks past what was remembered, as RepoMisses lets it.
        if (miss != null && !SessionContext.current().config().forceOr(false)) {
            if (knownMiss(miss, MavenMetadataCache.DEFAULT_TTL)) return null;
            // A checksum beside a file this repository has not got is not there either: the body's
            // miss answers for it. Its reads start beside the body's and are cancelled once the body
            // is not found, so their own misses are seldom kept, and each resolve asked them again.
            Path bodyMiss = sidecarBody(uri).map(this::missFile).orElse(null);
            if (bodyMiss != null && knownMiss(bodyMiss, MavenMetadataCache.DEFAULT_TTL)) return null;
        }
        Path got = route(uri);
        if (miss != null) keepMiss(miss, got == null);
        return got;
    }

    /** {@code uri} sent through jkd, routed as jk's Central failover routes it. */
    private @Nullable Path route(URI uri) throws IOException, InterruptedException {
        // jk's Central failover (CentralMirror, as jk's Http applies it): while a refusal's window is
        // open every Central-bound request goes to Google's mirror; a 429 from Central opens it and
        // the refused request is sent there at once, so the solve that tripped it completes. The
        // lock still records Central's URL. A version list is asked of the mirror only once Central
        // refused (the mirror can lag); release files already arrive here routed (MavenRepo).
        URI target = mirror.route(uri);
        try {
            return send(target);
        } catch (IOException refused) {
            if (!target.equals(uri) || !mirror.matches(uri) || !mirror.enabled() || !rateLimited(refused))
                throw refused;
            mirror.noteRateLimited();
            URI rerouted = mirror.route(uri);
            if (rerouted.equals(uri)) throw refused;
            return send(rerouted);
        }
    }

    /**
     * jkd's refusal of a request as jk's own transport raises it: a registry's answer keeps its
     * status (the error's data), so a caller can tell "may not read" from "could not be read".
     */
    static IOException refusal(Rpc.Failure f) {
        String said = String.valueOf(f.getMessage());
        if (!(f.data instanceof Map<?, ?> data) || !(data.get("status") instanceof Number status)) {
            return new IOException(said);
        }
        return new HttpStatusException(
                status.intValue(), said, data.get("login") instanceof String login ? login : null);
    }

    /** Whether jkd's failure is the registry's HTTP 429. */
    static boolean rateLimited(IOException e) {
        return e instanceof HttpStatusException answer && answer.status() == 429;
    }

    private @Nullable Path send(URI uri) throws IOException, InterruptedException {
        Map<String, Object> r = jkd.fetch(uri.toString(), realm);
        if (J.bool(r, "notFound")) return null;
        String path = J.str(r, "path");
        if (path == null) throw new IOException("fetch/get " + SafeUri.forMessage(uri) + ": jkd answered no file");
        return Path.of(path);
    }

    @Override
    public Optional<byte[]> fetch(URI uri, RepoCredential credential) throws IOException, InterruptedException {
        if (!http(uri)) return own.fetch(uri, credential);
        if (listing(uri) != null) return cachedListing(uri);
        Path p = get(uri);
        if (p == null) return Optional.empty();
        try {
            return Optional.of(Files.readAllBytes(p));
        } finally {
            Files.deleteIfExists(p);
        }
    }

    @Override
    public Optional<InputStream> fetchStream(URI uri, RepoCredential credential)
            throws IOException, InterruptedException {
        if (!http(uri)) return own.fetchStream(uri, credential);
        if (listing(uri) != null) return cachedListing(uri).map(ByteArrayInputStream::new);
        Path p = get(uri);
        if (p == null) return Optional.empty();
        return Optional.of(new FilterInputStream(Files.newInputStream(p)) {
            @Override
            public void close() throws IOException {
                try {
                    super.close();
                } finally {
                    Files.deleteIfExists(p);
                }
            }
        });
    }

    @Override
    public Optional<Body> fetchBody(URI uri, RepoCredential credential) throws IOException, InterruptedException {
        if (!http(uri)) return own.fetchBody(uri, credential);
        Optional<InputStream> in = fetchStream(uri, credential);
        return in.map(s -> new Body(s, -1L));
    }

    @Override
    public int put(URI uri, byte[] body, String contentType, RepoCredential credential) throws IOException {
        throw new IOException("the Java pack does not publish: " + SafeUri.forMessage(uri));
    }

    @Override
    public int putFile(URI uri, Path file, String contentType, RepoCredential credential) throws IOException {
        throw new IOException("the Java pack does not publish: " + SafeUri.forMessage(uri));
    }
}
