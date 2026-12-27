// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo.s3;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.http.SafeUri;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * An S3 or Google Cloud Storage bucket as a repository is written to it: every write names what must
 * be there for it to happen (nothing, or the copy that was read), and the store decides, in one
 * request. An object is one PUT, whole or absent: there is no multipart upload to be left open.
 *
 * <p>Each send is signed anew ({@link S3Transport#signedHeaders}, the body's SHA-256 included) and sent
 * once by {@link Sender}. One that got no answer, or an answer that passes, is sent again: it may
 * have been stored, so a caller refused by the condition compares what is there with its own.
 */
public final class ObjectStore {

    /** Sends one signed request, once and as it is, following no redirect. */
    @FunctionalInterface
    public interface Sender {
        /** {@code body} is the file a PUT sends, of media type {@code contentType}; both null for a GET. */
        Reply send(URI url, Map<String, String> signed, @Nullable Path body, @Nullable String contentType)
                throws IOException, InterruptedException;
    }

    /**
     * What the store answered. {@code code} is the word its error gives; {@code etag} and {@code
     * headers} (its {@code x-} ones) are a GET's, and {@code body} the file it was read into, which
     * is the caller's to delete.
     */
    public record Reply(
            int status,
            @Nullable String code,
            @Nullable String etag,
            Map<String, String> headers,
            @Nullable Path body) {
        public Reply(int status, @Nullable String code) {
            this(status, code, null, Map.of(), null);
        }
    }

    /** An object as it was read; {@code version} is what the store calls this copy of it. */
    public record Held(byte[] bytes, String version) {}

    /** The most S3 takes in one PUT. */
    static final long S3_LIMIT = 5L << 30;

    private static final int SENDS = 5;
    private static final long FIRST_PAUSE_MILLIS = 200;

    /** What S3 answers a conditional write that met another one, or a body it lost: to be sent again. */
    private static final Set<String> PASSING =
            Set.of("ConditionalRequestConflict", "OperationAborted", "RequestTimeout", "SlowDown");

    private final S3Transport signer;
    private final Sender sender;
    private final String entry;

    /**
     * Over {@code signer}'s keys and endpoint. {@code entry} names the repository table they are read
     * from, for a message.
     *
     * @throws IOException when there are no keys: a store takes no write that is not signed
     */
    public ObjectStore(S3Transport signer, Sender sender, String entry) throws IOException {
        this.signer = signer;
        this.sender = sender;
        this.entry = entry;
        if (!signer.signs()) {
            throw new IOException("no keys to publish with: set access-key and secret-key in " + entry
                    + (signer.google()
                            ? " (an HMAC key of the bucket's project)"
                            : ", or AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY where it names no endpoint"));
        }
    }

    /**
     * Refuses a file the store cannot take whole.
     *
     * @throws IOException naming the file and what to do
     */
    public void admit(Path file) throws IOException {
        long size = Files.size(file);
        if (!signer.google() && size > S3_LIMIT) {
            throw new IOException(file + " is " + size + " bytes, and S3 takes at most 5 GiB (" + S3_LIMIT
                    + " bytes) in one upload: make it smaller, or publish to a repository that takes it");
        }
    }

    /** The object at {@code uri}, in memory; empty only when the store says there is none. */
    public Optional<Held> read(URI uri) throws IOException, InterruptedException {
        Reply r = get(uri);
        if (r.body() == null) return Optional.empty();
        try {
            return Optional.of(new Held(Files.readAllBytes(r.body()), version(uri, r)));
        } finally {
            Files.deleteIfExists(r.body());
        }
    }

    /** The SHA-256 of the object at {@code uri}, never in memory; empty when there is none. */
    public Optional<String> sha256(URI uri) throws IOException, InterruptedException {
        Reply r = get(uri);
        if (r.body() == null) return Optional.empty();
        try {
            return Optional.of(Hashing.sha256Hex(r.body()));
        } finally {
            Files.deleteIfExists(r.body());
        }
    }

    private Reply get(URI uri) throws IOException, InterruptedException {
        URI url = signer.objectUri(uri);
        Reply r = sending(
                "GET", uri, () -> sender.send(url, signer.signedHeaders("GET", url, null, Map.of()), null, null));
        if (r.status() == 404 && !"NoSuchBucket".equals(r.code())) return new Reply(404, r.code());
        if (r.status() != 200 || r.body() == null) throw refused("GET", uri, r);
        return r;
    }

    /** What a write that replaces this copy must name: the generation on Google's store, else the ETag. */
    private String version(URI uri, Reply r) throws IOException {
        String v = signer.google() ? header(r.headers(), "x-goog-generation") : r.etag();
        if (v == null || v.isBlank()) {
            throw new IOException("GET " + SafeUri.forMessage(uri) + ": the store does not say which copy it sent (no "
                    + (signer.google() ? "x-goog-generation" : "ETag") + "), so it cannot be replaced safely");
        }
        return v;
    }

    private static @Nullable String header(Map<String, String> headers, String name) {
        for (Map.Entry<String, String> h : headers.entrySet()) {
            if (h.getKey().equalsIgnoreCase(name)) return h.getValue();
        }
        return null;
    }

    /** Store {@code file} at {@code uri} if nothing is there; false when something is. */
    public boolean create(URI uri, Path file, String contentType) throws IOException, InterruptedException {
        return put(uri, file, contentType, absent());
    }

    /** As {@link #create(URI, Path, String)}, of a small body. */
    public boolean create(URI uri, byte[] body, String contentType) throws IOException, InterruptedException {
        return put(uri, body, contentType, absent());
    }

    /**
     * Store {@code body} at {@code uri} if what is there is still {@code over} (null: still nothing);
     * false when it is not, so another's write is never lost.
     */
    public boolean replace(URI uri, byte[] body, String contentType, @Nullable Held over)
            throws IOException, InterruptedException {
        return put(uri, body, contentType, over == null ? absent() : only(over.version()));
    }

    /**
     * Refuses a store that takes a write whose condition does not hold (some S3-compatible servers
     * ignore it), before anything is written over there: {@code held}, which {@code uri} holds, is sent
     * twice under conditions that must fail.
     */
    public void checkConditions(URI uri, Held held, String contentType) throws IOException, InterruptedException {
        String another = signer.google() ? held.version() + "1" : "\"00000000000000000000000000000000\"";
        if (put(uri, held.bytes(), contentType, absent()) || put(uri, held.bytes(), contentType, only(another))) {
            throw new IOException("the store of " + SafeUri.forMessage(uri) + " ignores the condition of a write ("
                    + (signer.google() ? "x-goog-if-generation-match" : "If-None-Match, If-Match")
                    + "), so jk could not keep a published version from being overwritten; nothing was published:"
                    + " use a store that has conditional writes");
        }
    }

    private Map<String, String> absent() {
        return signer.google() ? Map.of("x-goog-if-generation-match", "0") : Map.of("If-None-Match", "*");
    }

    private Map<String, String> only(String version) {
        return signer.google() ? Map.of("x-goog-if-generation-match", version) : Map.of("If-Match", version);
    }

    private boolean put(URI uri, byte[] body, String contentType, Map<String, String> condition)
            throws IOException, InterruptedException {
        Path file = HostTemp.file("put", ".body");
        try {
            Files.write(file, body);
            return put(uri, file, contentType, condition);
        } finally {
            Files.deleteIfExists(file);
        }
    }

    /** Whether the store took {@code file} under {@code condition}. */
    private boolean put(URI uri, Path file, String contentType, Map<String, String> condition)
            throws IOException, InterruptedException {
        admit(file);
        URI url = signer.objectUri(uri);
        long size = Files.size(file);
        FileTime written = Files.getLastModifiedTime(file);
        String digest = Hashing.sha256Hex(file);
        Map<String, String> headers = new LinkedHashMap<>(condition);
        headers.put("content-type", contentType);
        Reply r = sending("PUT", uri, () -> {
            // The digest is in the signature, so the store refuses other bytes too.
            if (Files.size(file) != size || !Files.getLastModifiedTime(file).equals(written)) throw changed(file);
            Map<String, String> signed = signer.signedHeaders("PUT", url, digest, headers);
            signed.remove("content-type");
            return sender.send(url, signed, file, contentType);
        });
        if (r.status() >= 200 && r.status() < 300) return true;
        // An If-Match on an object that has gone is a 404.
        if (r.status() == 412 || r.status() == 404 && "NoSuchKey".equals(r.code())) return false;
        if ("XAmzContentSHA256Mismatch".equals(r.code()) || "BadDigest".equals(r.code())) throw changed(file);
        throw refused("PUT", uri, r);
    }

    private static ChangedException changed(Path file) {
        return new ChangedException(file + " changed while it was being published; run the publish again");
    }

    /** The file is no longer the one that was signed for: no other send can help. */
    private static final class ChangedException extends IOException {
        ChangedException(String message) {
            super(message);
        }
    }

    private interface Send {
        Reply once() throws IOException, InterruptedException;
    }

    /** {@code send} until it gets an answer that does not pass, at most {@link #SENDS} times. */
    private Reply sending(String method, URI uri, Send send) throws IOException, InterruptedException {
        for (int n = 1; ; n++) {
            IOException silent = null;
            Reply r = null;
            try {
                r = send.once();
                if (!passes(r)) return r;
            } catch (ChangedException e) {
                throw e;
            } catch (IOException e) {
                silent = e;
            }
            if (n == SENDS) {
                if (r != null) throw refused(method, uri, r);
                throw new IOException(
                        method + " " + SafeUri.forMessage(uri) + " failed " + SENDS + " times: "
                                + Objects.requireNonNull(silent).getMessage() + "; run the publish again",
                        silent);
            }
            Thread.sleep(FIRST_PAUSE_MILLIS << (n - 1));
        }
    }

    private static boolean passes(Reply r) {
        return r.status() == 429
                || r.status() == 500
                || r.status() == 502
                || r.status() == 503
                || r.status() == 504
                || r.code() != null && PASSING.contains(r.code());
    }

    /** The store's refusal and what to do about it: its status and code alone, no header of the request. */
    private IOException refused(String method, URI uri, Reply r) {
        String code = r.code() == null ? "" : r.code();
        String what = method + " " + SafeUri.forMessage(uri) + ": the store answered " + r.status()
                + (code.isEmpty() ? "" : " " + code);
        return new IOException(what + "; " + remedy(r.status(), code));
    }

    private String remedy(int status, String code) {
        return switch (code) {
            case "NoSuchBucket" -> "create the bucket, or correct the repository's URL";
            case "PermanentRedirect",
                    "TemporaryRedirect",
                    "AuthorizationHeaderMalformed",
                    "IllegalLocationConstraintException" -> "the bucket is in another region: set region in " + entry;
            case "InvalidAccessKeyId", "SignatureDoesNotMatch", "InvalidSecurity" ->
                "check access-key, secret-key and region in " + entry
                        + (signer.google() ? "" : ", or the AWS keys of this shell");
            case "ExpiredToken", "InvalidToken", "TokenRefreshRequired" ->
                "the session token has expired: get new keys and run the publish again";
            case "RequestTimeTooSkewed", "RequestExpired" -> "set this machine's clock";
            case "NotImplemented" ->
                "it has no conditional writes, and jk publishes only where a version cannot be overwritten";
            default -> byStatus(status);
        };
    }

    private String byStatus(int status) {
        if (status / 100 == 3) return "the bucket is elsewhere: set region or endpoint in " + entry;
        if (status == 401 || status == 403) {
            return "allow these keys to read, write and list there ("
                    + (signer.google()
                            ? "storage.objects.get, storage.objects.create, storage.objects.delete, storage.objects.list"
                            : "s3:GetObject, s3:PutObject, s3:ListBucket")
                    + ")";
        }
        if (status == 501) {
            return "it has no conditional writes, and jk publishes only where a version cannot be overwritten";
        }
        if (status == 429 || status >= 500) return "run the publish again";
        return String.format(Locale.ROOT, "check url and endpoint in %s", entry);
    }
}
