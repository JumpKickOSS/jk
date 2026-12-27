// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo.s3;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.ObjectStoreConfig;
import cc.jumpkick.repo.RepoTransport;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.URI;
import java.net.http.HttpResponse;
import java.nio.file.Path;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.function.Function;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * Path-style S3 and Google Cloud Storage XML requests signed with {@link SigV4Signer}.
 */
public final class S3Transport implements RepoTransport {

    private static final DateTimeFormatter AMZ_DATE =
            DateTimeFormatter.ofPattern("yyyyMMdd'T'HHmmss'Z'").withZone(ZoneOffset.UTC);

    private static final String EMPTY_HASH = SigV4Signer.sha256Hex(new byte[0]);

    private final Http http;
    private final URI endpoint; // e.g. https://s3.us-east-1.amazonaws.com  (no trailing slash)
    private final String region;
    private final Optional<AwsCredentials> credentials;
    private final Supplier<Instant> clock;
    private final boolean gcs;

    public S3Transport(
            Http http, URI endpoint, String region, Optional<AwsCredentials> credentials, Supplier<Instant> clock) {
        this(http, endpoint, region, credentials, clock, false);
    }

    private S3Transport(
            Http http,
            URI endpoint,
            String region,
            Optional<AwsCredentials> credentials,
            Supplier<Instant> clock,
            boolean gcs) {
        this.gcs = gcs;
        this.http = http;
        this.endpoint = stripTrailingSlash(endpoint);
        this.region = region;
        this.credentials = credentials;
        this.clock = clock;
    }

    /**
     * Transport for an {@code s3://} URL. Region: config → {@code chain} (env/profile) → {@code
     * us-east-1}. Endpoint: config → {@code AWS_ENDPOINT_URL} of {@code shell} → {@code
     * s3.<region>.amazonaws.com}. Credentials: the config's keys, else {@code chain}'s, else none
     * (unsigned/public).
     *
     * <p>{@code cfg} may be a project's, and whoever runs the endpoint is sent the key's id and the
     * session token in clear, so a config that names an endpoint is signed with its own keys alone:
     * this machine's go only to AWS or to the endpoint its shell names.
     */
    public static S3Transport forS3(
            Http http, ObjectStoreConfig cfg, AwsCredentialChain chain, Function<String, @Nullable String> shell) {
        String declared = firstNonBlank(cfg.endpoint());
        Optional<AwsCredentials> own = declared == null ? chain.resolve(cfg.region()) : Optional.empty();
        String region = Objects.requireNonNullElse(
                firstNonBlank(cfg.region(), own.map(AwsCredentials::region).orElse(null)), "us-east-1");
        String endpoint = firstNonBlank(declared, shell.apply("AWS_ENDPOINT_URL"));
        return new S3Transport(
                http,
                URI.create(endpoint != null ? endpoint : awsEndpoint(region)),
                region,
                explicit(cfg, region)
                        .or(() -> own.map(c ->
                                new AwsCredentials(c.accessKeyId(), c.secretAccessKey(), c.sessionToken(), region))),
                Clock.SYSTEM::instant);
    }

    /** AWS's host for {@code region}, which a project may name: one with a dot or a slash would name another's host. */
    private static String awsEndpoint(String region) {
        if (!region.chars().allMatch(c -> c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-')) {
            throw new IllegalArgumentException("`" + region + "` is not an AWS region");
        }
        return "https://s3." + region + ".amazonaws.com";
    }

    /**
     * {@code gs://} via GCS's S3-compatible XML API ({@code storage.googleapis.com}, region {@code
     * auto}), signed with the config's HMAC keys, else unsigned: this machine's AWS keys are no
     * business of Google's.
     */
    public static S3Transport forGcs(Http http, ObjectStoreConfig cfg) {
        URI endpoint =
                URI.create(Objects.requireNonNullElse(firstNonBlank(cfg.endpoint()), "https://storage.googleapis.com"));
        return new S3Transport(http, endpoint, "auto", explicit(cfg, "auto"), Clock.SYSTEM::instant, true);
    }

    /** The keys the config itself names, stamped with {@code region}. */
    private static Optional<AwsCredentials> explicit(ObjectStoreConfig cfg, String region) {
        if (!cfg.hasExplicitCredentials()) return Optional.empty();
        return Optional.of(new AwsCredentials(
                Objects.requireNonNull(cfg.accessKey(), "accessKey"),
                Objects.requireNonNull(cfg.secretKey(), "secretKey"),
                firstNonBlank(cfg.sessionToken()),
                region));
    }

    private static @Nullable String firstNonBlank(@Nullable String... values) {
        for (String v : values) {
            if (v != null && !v.isBlank()) return v.strip();
        }
        return null;
    }

    @Override
    public Optional<byte[]> fetch(URI uri, RepoCredential ignored) throws IOException, InterruptedException {
        URI object = objectUri(uri);
        HttpResponse<byte[]> resp = http.get(object, signedHeaders("GET", object, null, Map.of()));
        int status = resp.statusCode();
        if (status == 404) return Optional.empty();
        if (status >= 400) throw new IOException("S3 HTTP " + status + " fetching " + object);
        return Optional.of(resp.body());
    }

    /** The object streamed, so an artifact in flight costs its connection and not its payload. */
    @Override
    public Optional<InputStream> fetchStream(URI uri, RepoCredential ignored) throws IOException, InterruptedException {
        return fetchBody(uri, ignored).map(Body::in);
    }

    @Override
    public Optional<Body> fetchBody(URI uri, RepoCredential ignored) throws IOException, InterruptedException {
        URI object = objectUri(uri);
        HttpResponse<InputStream> resp = http.getStream(object, signedHeaders("GET", object, null, Map.of()));
        int status = resp.statusCode();
        if (status == 404) {
            drain(resp.body());
            return Optional.empty();
        }
        if (status >= 400) {
            drain(resp.body());
            throw new IOException("S3 HTTP " + status + " fetching " + object);
        }
        return Optional.of(new Body(resp.body(), Http.declaredLength(resp)));
    }

    /** A write to an object store names its condition ({@link ObjectStore}). */
    @Override
    public int put(URI uri, byte[] body, String contentType, RepoCredential credential) {
        throw new UnsupportedOperationException("PUT " + uri);
    }

    @Override
    public int putFile(URI uri, Path file, String contentType, RepoCredential credential) {
        throw new UnsupportedOperationException("PUT " + uri);
    }

    /** Consume and discard a non-success body so the connection can be reused. */
    private static void drain(InputStream body) throws IOException {
        try (body) {
            body.transferTo(OutputStream.nullOutputStream());
        }
    }

    /** Whether its requests are signed: it has keys. */
    boolean signs() {
        return credentials.isPresent();
    }

    /** Whether it speaks Google's dialect, not S3's. */
    boolean google() {
        return gcs;
    }

    /**
     * {@code s3://bucket/prefix...} → {@code <endpoint>/bucket/prefix...} (path-style), the path
     * spelled as it is signed: S3 reads a bare {@code +} as a space. The bucket is the authority, since
     * one with an underscore is no host name.
     */
    URI objectUri(URI s3Url) {
        return URI.create(endpoint + "/" + s3Url.getRawAuthority() + SigV4Signer.canonicalUri(s3Url));
    }

    /**
     * {@code requestHeaders} with those that sign them for this moment. {@code bodyHash} is the
     * hex SHA-256 of the body, null for a request without one.
     */
    Map<String, String> signedHeaders(
            String method, URI object, @Nullable String bodyHash, Map<String, String> requestHeaders) {
        String payloadHash = bodyHash == null ? EMPTY_HASH : bodyHash;
        var dialect = gcs ? SigV4Signer.Dialect.GOOGLE : SigV4Signer.Dialect.AWS;
        String date = AMZ_DATE.format(clock.get());
        Map<String, String> headers = new LinkedHashMap<>(requestHeaders);
        headers.put(dialect.headerPrefix + "content-sha256", payloadHash);
        headers.put(dialect.headerPrefix + "date", date);
        if (credentials.isEmpty()) {
            return headers; // unsigned — public bucket
        }
        AwsCredentials c = credentials.get();
        if (c.sessionToken() != null && !gcs) headers.put("x-amz-security-token", c.sessionToken());

        Map<String, String> toSign = new LinkedHashMap<>(headers);
        toSign.put("host", hostHeader(object));

        String authorization = SigV4Signer.authorization(
                dialect,
                method,
                object,
                toSign,
                payloadHash,
                c.accessKeyId(),
                c.secretAccessKey(),
                region,
                gcs ? "storage" : "s3",
                date);
        headers.put("Authorization", authorization);
        return headers;
    }

    /** Host header including a non-default port, as the signature requires. */
    private static String hostHeader(URI uri) {
        String host = uri.getHost().toLowerCase(Locale.ROOT);
        int port = uri.getPort();
        boolean https = "https".equalsIgnoreCase(uri.getScheme());
        boolean defaultPort = port == -1 || (https && port == 443) || (!https && port == 80);
        return defaultPort ? host : host + ":" + port;
    }

    private static URI stripTrailingSlash(URI uri) {
        String s = uri.toString();
        return s.endsWith("/") ? URI.create(s.substring(0, s.length() - 1)) : uri;
    }
}
