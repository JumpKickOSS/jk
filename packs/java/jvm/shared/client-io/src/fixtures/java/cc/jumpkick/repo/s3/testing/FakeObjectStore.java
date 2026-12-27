// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo.s3.testing;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.repo.s3.ObjectStore;
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.GeneralSecurityException;
import java.time.Duration;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentSkipListMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.Executors;
import java.util.function.Function;
import java.util.function.Predicate;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.jspecify.annotations.Nullable;

/**
 * S3, or Google Cloud Storage's XML API, as far as a repository is written to it: one bucket on this
 * machine that works each request's signature out for itself, from what arrived, and refuses one that
 * is wrong, late, leaves a header of the store's out or is over another body. It keeps the
 * conditions of a write unless told not to.
 */
public final class FakeObjectStore implements AutoCloseable {

    public static final String BUCKET = "releases";
    public static final String REGION = "eu-test-1";
    public static final String KEY = "AKIDMADEUP";
    public static final String SECRET = "made-up/secret+key";
    public static final String SESSION = "made-up-session-token";

    /** One object: its bytes and how many times it was written. */
    public record Stored(byte[] bytes, int generation) {}

    /** One request as it was answered. */
    public record Seen(String method, String key, int status, String authorization) {}

    public final Map<String, Stored> objects = new ConcurrentSkipListMap<>();
    public final List<Seen> seen = new CopyOnWriteArrayList<>();

    /** Writes whose condition does not hold are taken all the same. */
    public volatile boolean ignoresConditions;
    /** Runs before each request is judged: what another publish does in between. */
    public volatile Runnable before = () -> {};
    /** Of a "METHOD key", whether it is answered 503 and not served. */
    public volatile Predicate<String> busy = r -> false;
    /** Of a "METHOD key", whether it is served and its answer lost. */
    public volatile Predicate<String> losesAnswer = r -> false;
    /** Of a "METHOD key", the error code it is refused with, or null. */
    public volatile Function<String, @Nullable String> refuses = r -> null;

    private final HttpServer server;
    private final boolean google;

    public FakeObjectStore(boolean google) throws IOException {
        this.google = google;
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(Executors.newCachedThreadPool(r -> {
            Thread t = new Thread(r, "fake-object-store");
            t.setDaemon(true);
            return t;
        }));
        server.createContext("/", this::serve);
        server.start();
    }

    /** Its address, a repository's {@code endpoint}. */
    public String endpoint() {
        return "http://127.0.0.1:" + server.getAddress().getPort();
    }

    /** A URL in the bucket: {@code s3://releases/<path>} or {@code gs://releases/<path>}. */
    public URI url(String path) {
        return URI.create((google ? "gs://" : "s3://") + BUCKET + "/" + path);
    }

    public @Nullable String text(String key) {
        Stored o = objects.get(key);
        return o == null ? null : new String(o.bytes(), StandardCharsets.UTF_8);
    }

    /** Store {@code body} at {@code key} as another client would. */
    public void put(String key, String body) {
        store(key, body.getBytes(StandardCharsets.UTF_8));
    }

    private void store(String key, byte[] body) {
        objects.merge(key, new Stored(body, 1), (was, now) -> new Stored(body, was.generation() + 1));
    }

    /** The keys written, in order; one written again is there again. */
    public List<String> written() {
        List<String> out = new ArrayList<>();
        for (Seen s : seen) if (s.method().equals("PUT") && s.status() == 200) out.add(s.key());
        return out;
    }

    /** Sends to it as jkd does: once, past no redirect, only the error's code read of a refusal. */
    public static ObjectStore.Sender direct(Path dir) {
        HttpClient client = HttpClient.newBuilder()
                .version(HttpClient.Version.HTTP_1_1)
                .followRedirects(HttpClient.Redirect.NEVER)
                .build();
        return (url, signed, body, contentType) -> {
            HttpRequest.Builder b = HttpRequest.newBuilder(url);
            signed.forEach(b::header);
            if (body == null) {
                b.GET();
            } else {
                b.header("Content-Type", contentType == null ? "" : contentType)
                        .PUT(HttpRequest.BodyPublishers.ofFile(body));
            }
            HttpResponse<byte[]> r = client.send(b.build(), HttpResponse.BodyHandlers.ofByteArray());
            if (body == null && r.statusCode() == 200) {
                Path file = Files.write(Files.createTempFile(dir, "got-", ".body"), r.body());
                Map<String, String> headers = new TreeMap<>();
                r.headers().map().forEach((k, v) -> headers.put(k, v.getFirst()));
                return new ObjectStore.Reply(
                        200, null, r.headers().firstValue("etag").orElse(null), headers, file);
            }
            String said = new String(r.body(), StandardCharsets.UTF_8);
            int at = said.indexOf("<Code>");
            return new ObjectStore.Reply(
                    r.statusCode(), at < 0 ? null : said.substring(at + 6, said.indexOf("</Code>")));
        };
    }

    private void serve(HttpExchange ex) throws IOException {
        try (ex) {
            byte[] body = ex.getRequestBody().readAllBytes();
            String path = ex.getRequestURI().getPath();
            String key = path.startsWith("/" + BUCKET + "/") ? path.substring(BUCKET.length() + 2) : "?" + path;
            String asked = ex.getRequestMethod() + " " + key;
            before.run();
            Answer a = answer(ex, body, key, asked);
            String authorization = String.valueOf(ex.getRequestHeaders().getFirst("Authorization"));
            seen.add(new Seen(ex.getRequestMethod(), key, a.status(), authorization));
            if (losesAnswer.test(asked)) return; // the connection ends with nothing on it
            if (a.stored() != null) {
                ex.getResponseHeaders().set("ETag", etag(a.stored()));
                if (google) {
                    ex.getResponseHeaders()
                            .set("x-goog-generation", String.valueOf(a.stored().generation()));
                }
            }
            ex.sendResponseHeaders(a.status(), a.body().length == 0 ? -1 : a.body().length);
            if (a.body().length > 0) ex.getResponseBody().write(a.body());
        }
    }

    private record Answer(int status, byte[] body, @Nullable Stored stored) {}

    /** An error as S3 words one: with the request it was over, session token and all. */
    private Answer error(int status, String code) {
        return new Answer(
                status,
                ("<Error><Code>" + code + "</Code><CanonicalRequest>x-amz-security-token:" + SESSION
                                + "</CanonicalRequest></Error>")
                        .getBytes(StandardCharsets.UTF_8),
                null);
    }

    private synchronized Answer answer(HttpExchange ex, byte[] body, String key, String asked) {
        if (busy.test(asked)) return error(503, "SlowDown");
        String wrong = unsigned(ex, body);
        if (wrong != null) return error(403, wrong);
        String refusal = refuses.apply(asked);
        if (refusal != null) return error(refusal.equals("NotImplemented") ? 501 : 403, refusal);
        if (key.startsWith("?")) return error(404, "NoSuchBucket");
        Stored there = objects.get(key);
        if (ex.getRequestMethod().equals("GET")) {
            return there == null ? error(404, "NoSuchKey") : new Answer(200, there.bytes(), there);
        }
        if (!ignoresConditions) {
            String none = ex.getRequestHeaders().getFirst("If-None-Match");
            String match = ex.getRequestHeaders().getFirst("If-Match");
            String generation = ex.getRequestHeaders().getFirst("x-goog-if-generation-match");
            if (google ? generation == null : none == null && match == null) {
                return error(400, "AWriteWithNoCondition");
            }
            if (none != null && there != null
                    || match != null && there != null && !match.equals(etag(there))
                    || google && Integer.parseInt(generation) != (there == null ? 0 : there.generation())) {
                return error(412, "PreconditionFailed");
            }
            if (match != null && there == null) return error(404, "NoSuchKey");
        }
        store(key, body);
        return new Answer(200, new byte[0], objects.get(key));
    }

    private static String etag(Stored o) {
        return "\"" + Hashing.hashHex("MD5", o.bytes()) + "\"";
    }

    /** What is wrong with the request's signature, or null. */
    private @Nullable String unsigned(HttpExchange ex, byte[] body) {
        String own = google ? "x-goog-" : "x-amz-";
        String auth = ex.getRequestHeaders().getFirst("Authorization");
        String date = ex.getRequestHeaders().getFirst(own + "date");
        String algorithm = google ? "GOOG4-HMAC-SHA256" : "AWS4-HMAC-SHA256";
        if (auth == null || date == null || !auth.startsWith(algorithm + " ")) return "AccessDenied";
        String hash = Hashing.sha256Hex(body);
        if (!hash.equals(ex.getRequestHeaders().getFirst(own + "content-sha256"))) return "XAmzContentSHA256Mismatch";
        Instant at = DateTimeFormatter.ofPattern("yyyyMMdd'T'HHmmss'Z'")
                .withZone(ZoneOffset.UTC)
                .parse(date, Instant::from);
        if (Duration.between(at, Instant.now()).abs().toMinutes() > 15) return "RequestTimeTooSkewed";
        if (!google && !SESSION.equals(ex.getRequestHeaders().getFirst("x-amz-security-token"))) {
            return "InvalidToken";
        }
        String names = auth.substring(auth.indexOf("SignedHeaders=") + 14, auth.indexOf(", Signature="));
        List<String> signed = List.of(names.split(";"));
        StringBuilder canonical = new StringBuilder(ex.getRequestMethod())
                .append('\n')
                .append(ex.getRequestURI().getRawPath())
                .append("\n\n");
        for (String name : ex.getRequestHeaders().keySet()) {
            String n = name.toLowerCase(Locale.ROOT);
            if ((n.startsWith("x-") || n.startsWith("if-") || n.equals("host") || n.equals("content-type"))
                    && !signed.contains(n)) return "SignatureDoesNotMatch";
        }
        for (String n : signed) {
            canonical
                    .append(n)
                    .append(':')
                    .append(ex.getRequestHeaders().getFirst(n))
                    .append('\n');
        }
        canonical.append('\n').append(names).append('\n').append(hash);
        String day = date.substring(0, 8);
        String region = google ? "auto" : REGION;
        String service = google ? "storage" : "s3";
        String end = google ? "goog4_request" : "aws4_request";
        String scope = day + "/" + region + "/" + service + "/" + end;
        byte[] k = ((google ? "GOOG4" : "AWS4") + SECRET).getBytes(StandardCharsets.UTF_8);
        for (String part : List.of(day, region, service, end)) k = hmac(k, part);
        String signature = Hashing.hex(
                hmac(k, algorithm + "\n" + date + "\n" + scope + "\n" + Hashing.sha256Hex(canonical.toString())));
        String want = algorithm + " Credential=" + KEY + "/" + scope + ", SignedHeaders=" + names + ", Signature="
                + signature;
        return want.equals(auth) ? null : "SignatureDoesNotMatch";
    }

    private static byte[] hmac(byte[] key, String data) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(key, "HmacSHA256"));
            return mac.doFinal(data.getBytes(StandardCharsets.UTF_8));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }

    @Override
    public void close() {
        server.stop(0);
    }
}
