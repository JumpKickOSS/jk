// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.http.Http;
import cc.jumpkick.http.HttpStatusException;
import cc.jumpkick.http.OfflineException;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.repo.s3.SigV4Signer;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.net.Authenticator;
import java.net.CookieHandler;
import java.net.ProxySelector;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpHeaders;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.ByteBuffer;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.NoSuchAlgorithmException;
import java.time.Duration;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Executor;
import java.util.concurrent.Flow;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLParameters;
import javax.net.ssl.SSLSession;
import org.jspecify.annotations.Nullable;

/**
 * jkd's {@code fetch/get} as what every {@link Http} of this process sends over ({@link #through}):
 * the code the pack reuses that speaks HTTP itself rather than through a repository transport (the
 * advisory database's queries, the JDK feed, a Gradle or Kotlin distribution, a tool by its URL).
 * So jkd's logins, proxies and offline setting apply to them as to a resolve's requests, and no
 * request leaves this process on its own. A GET or a POST (with its body in a file jkd reads) is
 * all jkd sends; jkd's answer becomes a 200 with the body and its ETag,
 * a 304 to an {@code If-None-Match}, a 404, or the status jkd's error names.
 */
final class JkdHttp extends HttpClient {

    private static volatile JkdFetch.@Nullable Caller jkd;

    /** Send jk's HTTP through {@code caller} from now on ({@code null}: straight to the network). */
    static void through(JkdFetch.@Nullable Caller caller) {
        jkd = caller;
        Http.sendThrough(caller == null ? null : new JkdHttp(caller));
    }

    /** jkd's fetch/get when jkd serves it to this process, else null: a repository's requests go out directly. */
    static JkdFetch.@Nullable Caller caller() {
        return jkd;
    }

    private final JkdFetch.Caller caller;

    JkdHttp(JkdFetch.Caller caller) {
        this.caller = caller;
    }

    @Override
    public <T> HttpResponse<T> send(HttpRequest request, HttpResponse.BodyHandler<T> handler)
            throws IOException, InterruptedException {
        // jk's own gate first: an offline request sends nothing (jkd would refuse it too).
        if (SessionContext.current().config().offlineOr(false)) throw new OfflineException(request.uri());
        // JK_PACK_JAVA_OFFLINE (tests, machines without a network): nothing leaves this machine.
        if (Resolutions.offlineByEnv() && !RepositorySpec.loopback(request.uri().getHost()))
            throw new OfflineException(request.uri());
        String method = request.method();
        if (!method.equals("GET") && !method.equals("POST")) {
            throw new IOException(
                    "jkd sends GET and POST only, not " + method + " " + SafeUri.forMessage(request.uri()));
        }
        Path body = null;
        try {
            if (method.equals("POST")) {
                body = Files.createTempFile(Files.createDirectories(JkDirs.tmp()), "post-", ".body");
                Files.write(body, bytes(request));
            }
            int status;
            byte[] answer = new byte[0];
            String etag = null;
            try {
                Map<String, Object> r = caller.fetch(
                        request.uri().toString(),
                        DownloadRealms.of(request.uri()),
                        method,
                        body == null ? null : body.toString(),
                        request.headers().firstValue("Content-Type").orElse(null),
                        request.headers().firstValue("If-None-Match").orElse(null),
                        signed(request));
                etag = J.str(r, "etag");
                if (J.bool(r, "notFound")) {
                    status = 404;
                } else if (J.bool(r, "notModified")) {
                    status = 304;
                } else {
                    String path = J.str(r, "path");
                    if (path == null)
                        throw new IOException(
                                "fetch/get " + SafeUri.forMessage(request.uri()) + ": jkd answered no file");
                    Path p = Path.of(path);
                    try {
                        answer = Files.readAllBytes(p);
                    } finally {
                        Files.deleteIfExists(p);
                    }
                    status = 200;
                }
            } catch (HttpStatusException refused) {
                // The registry's answer: hand it back as that status, so jk's client judges a 4xx
                // as it would (no retry), not as a network fault.
                status = refused.status();
            }
            return response(request, handler, status, answer, etag);
        } finally {
            if (body != null) Files.deleteIfExists(body);
        }
    }

    /**
     * The signature of a request an object store's transport signed ({@code S3Transport}): its
     * {@code Authorization} and the {@code x-} headers it covers. Any other login a client of this
     * process set is left here: jkd holds the one that is sent.
     */
    static Map<String, String> signed(HttpRequest request) {
        if (!SigV4Signer.isSignature(
                request.headers().firstValue("Authorization").orElse(""))) return Map.of();
        Map<String, String> out = new LinkedHashMap<>();
        request.headers().map().forEach((name, values) -> {
            if (name.equalsIgnoreCase("Authorization")
                    || name.toLowerCase(Locale.ROOT).startsWith("x-")) out.put(name, values.getFirst());
        });
        return out;
    }

    /** {@code request}'s body, read from its publisher. */
    static byte[] bytes(HttpRequest request) throws IOException, InterruptedException {
        Optional<HttpRequest.BodyPublisher> pub = request.bodyPublisher();
        if (pub.isEmpty() || pub.get().contentLength() == 0) return new byte[0];
        CompletableFuture<byte[]> done = new CompletableFuture<>();
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        pub.get().subscribe(new Flow.Subscriber<ByteBuffer>() {
            @Override
            public void onSubscribe(Flow.Subscription s) {
                s.request(Long.MAX_VALUE);
            }

            @Override
            public void onNext(ByteBuffer b) {
                byte[] chunk = new byte[b.remaining()];
                b.get(chunk);
                out.writeBytes(chunk);
            }

            @Override
            public void onError(Throwable t) {
                done.completeExceptionally(t);
            }

            @Override
            public void onComplete() {
                done.complete(out.toByteArray());
            }
        });
        try {
            return done.get();
        } catch (ExecutionException e) {
            throw new IOException("reading the request body of " + request.uri(), e.getCause());
        }
    }

    private static <T> HttpResponse<T> response(
            HttpRequest request, HttpResponse.BodyHandler<T> handler, int status, byte[] answer, @Nullable String etag)
            throws IOException, InterruptedException {
        Map<String, List<String>> sent = new HashMap<>();
        sent.put("content-length", List.of(String.valueOf(answer.length)));
        if (etag != null && !etag.isBlank()) sent.put("etag", List.of(etag));
        HttpHeaders headers = HttpHeaders.of(sent, (a, b) -> true);
        HttpResponse.ResponseInfo info = new HttpResponse.ResponseInfo() {
            @Override
            public int statusCode() {
                return status;
            }

            @Override
            public HttpHeaders headers() {
                return headers;
            }

            @Override
            public Version version() {
                return Version.HTTP_1_1;
            }
        };
        HttpResponse.BodySubscriber<T> sub = handler.apply(info);
        sub.onSubscribe(new Flow.Subscription() {
            @Override
            public void request(long n) {}

            @Override
            public void cancel() {}
        });
        if (answer.length > 0) sub.onNext(List.of(ByteBuffer.wrap(answer)));
        sub.onComplete();
        T body;
        try {
            body = sub.getBody().toCompletableFuture().get();
        } catch (ExecutionException e) {
            throw new IOException("reading the answer of " + request.uri(), e.getCause());
        }
        return new HttpResponse<>() {
            @Override
            public int statusCode() {
                return status;
            }

            @Override
            public HttpRequest request() {
                return request;
            }

            @Override
            public Optional<HttpResponse<T>> previousResponse() {
                return Optional.empty();
            }

            @Override
            public HttpHeaders headers() {
                return headers;
            }

            @Override
            public T body() {
                return body;
            }

            @Override
            public Optional<SSLSession> sslSession() {
                return Optional.empty();
            }

            @Override
            public URI uri() {
                return request.uri();
            }

            @Override
            public Version version() {
                return Version.HTTP_1_1;
            }
        };
    }

    @Override
    public <T> CompletableFuture<HttpResponse<T>> sendAsync(HttpRequest request, HttpResponse.BodyHandler<T> handler) {
        CompletableFuture<HttpResponse<T>> f = new CompletableFuture<>();
        try {
            f.complete(send(request, handler));
        } catch (IOException e) {
            f.completeExceptionally(e);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            f.completeExceptionally(e);
        }
        return f;
    }

    @Override
    public <T> CompletableFuture<HttpResponse<T>> sendAsync(
            HttpRequest request,
            HttpResponse.BodyHandler<T> handler,
            HttpResponse.@Nullable PushPromiseHandler<T> push) {
        return sendAsync(request, handler);
    }

    @Override
    public Optional<CookieHandler> cookieHandler() {
        return Optional.empty();
    }

    @Override
    public Optional<Duration> connectTimeout() {
        return Optional.empty();
    }

    @Override
    public Redirect followRedirects() {
        return Redirect.NEVER;
    }

    @Override
    public Optional<ProxySelector> proxy() {
        return Optional.empty();
    }

    @Override
    public SSLContext sslContext() {
        try {
            return SSLContext.getDefault();
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    @Override
    public SSLParameters sslParameters() {
        return new SSLParameters();
    }

    @Override
    public Optional<Authenticator> authenticator() {
        return Optional.empty();
    }

    @Override
    public Version version() {
        return Version.HTTP_1_1;
    }

    @Override
    public Optional<Executor> executor() {
        return Optional.empty();
    }
}
