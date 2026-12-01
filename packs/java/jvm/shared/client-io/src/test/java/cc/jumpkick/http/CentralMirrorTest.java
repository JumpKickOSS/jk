// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.http;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.JkDirs;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.ProxySelector;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpHeaders;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Maven Central's per-IP quota is sticky, and jk's own request rate is not what trips it — a
 * single-dependency project is refused as readily as a large one. The only recovery is to ask
 * elsewhere, wholesale, for a window.
 */
class CentralMirrorTest {

    private static CentralMirror mirror(Path dir) {
        return new CentralMirror(dir, Duration.ofHours(4), true);
    }

    private static final URI CENTRAL =
            URI.create("https://repo.maven.apache.org/maven2/org/tomlj/tomlj/maven-metadata.xml");

    @Test
    void nothing_is_rerouted_until_a_429_is_seen(@TempDir Path dir) {
        CentralMirror m = mirror(dir);
        assertThat(m.active()).isFalse();
        assertThat(m.route(CENTRAL)).isEqualTo(CENTRAL);
    }

    @Test
    void a_429_opens_the_window_and_reroutes_central(@TempDir Path dir) {
        CentralMirror m = mirror(dir);
        m.noteRateLimited();

        assertThat(m.active()).isTrue();
        assertThat(m.route(CENTRAL))
                .hasToString("https://maven-central.storage-download.googleapis.com/maven2/"
                        + "org/tomlj/tomlj/maven-metadata.xml");
    }

    @Test
    void the_mirror_keeps_the_maven2_prefix_not_the_2019_snapshot_path(@TempDir Path dir) {
        // /repos/central/data/ also answers 200 but serves a 2019 snapshot; landing there would
        // resolve floating selectors to years-old versions instead of failing.
        CentralMirror m = mirror(dir);
        m.noteRateLimited();
        assertThat(m.route(CENTRAL).toString()).contains("/maven2/").doesNotContain("/repos/central/data/");
    }

    @Test
    void only_central_is_rerouted(@TempDir Path dir) {
        CentralMirror m = mirror(dir);
        m.noteRateLimited();

        for (String other : new String[] {
            "https://dl.google.com/dl/android/maven2/androidx/core/core/maven-metadata.xml",
            "https://nexus.internal.example/repo/org/foo/bar/maven-metadata.xml",
            "https://maven-central.storage-download.googleapis.com/maven2/org/foo/maven-metadata.xml"
        }) {
            assertThat(m.route(URI.create(other))).hasToString(other);
        }
    }

    @Test
    void the_window_expires_on_the_stamps_mtime(@TempDir Path dir) throws Exception {
        CentralMirror m = new CentralMirror(dir, Duration.ofHours(4), true);
        m.noteRateLimited();
        assertThat(m.active()).isTrue();

        // Age the stamp past the window — mtime is the clock, so this needs no sleeping.
        Path stamp = Files.list(dir).findFirst().orElseThrow();
        Files.setLastModifiedTime(stamp, FileTime.from(Instant.now().minus(Duration.ofHours(5))));

        assertThat(m.active()).isFalse();
        assertThat(m.route(CENTRAL)).isEqualTo(CENTRAL);
    }

    @Test
    void the_window_survives_a_new_instance(@TempDir Path dir) {
        // An engine restart between attempts must not forget the rate limit and go back to Central.
        mirror(dir).noteRateLimited();
        assertThat(mirror(dir).active()).isTrue();
    }

    @Test
    void a_later_429_extends_the_window(@TempDir Path dir) throws Exception {
        CentralMirror m = mirror(dir);
        m.noteRateLimited();
        Path stamp = Files.list(dir).findFirst().orElseThrow();
        Files.setLastModifiedTime(stamp, FileTime.from(Instant.now().minus(Duration.ofHours(3))));
        Instant before = m.activeUntil();

        m.noteRateLimited(); // still rate-limited ⇒ the quota is still in force

        assertThat(m.activeUntil()).isAfter(before);
    }

    @Test
    void it_can_be_switched_off(@TempDir Path dir) {
        CentralMirror off = new CentralMirror(dir, Duration.ofHours(4), false);
        off.noteRateLimited();
        assertThat(off.active()).isFalse();
        assertThat(off.route(CENTRAL)).isEqualTo(CENTRAL);
    }

    @Test
    void the_window_has_exactly_one_owner_on_one_directory() {
        // Both legs of a build act on this window, so two instances on two directories would leave the
        // wholesale switch sticky for only one of them. One instance, one stamp, one fact.
        assertThat(CentralMirror.standard()).isSameAs(CentralMirror.standard());
        assertThat(CentralMirror.standard().stampFile())
                .isEqualTo(JkDirs.cache().resolve("central-rate-limited.stamp"));
    }

    @Test
    void the_env_switch_accepts_the_usual_spellings() {
        assertThat(CentralMirror.enabledByEnv(n -> null)).isTrue();
        assertThat(CentralMirror.enabledByEnv(n -> "")).isTrue();
        assertThat(CentralMirror.enabledByEnv(n -> "on")).isTrue();
        for (String off : new String[] {"off", "OFF", "false", "0", "no"}) {
            assertThat(CentralMirror.enabledByEnv(n -> off)).as(off).isFalse();
        }
    }

    @Test
    void by_default_the_mirror_vouches_and_bytes_leaves_that_to_central(@TempDir Path dir) {
        assertThat(CentralMirror.centralVouchesByEnv(n -> null)).isFalse();
        assertThat(CentralMirror.centralVouchesByEnv(n -> "on")).isFalse();
        assertThat(CentralMirror.enabledByEnv(n -> " Bytes ")).isTrue();
        assertThat(CentralMirror.centralVouchesByEnv(n -> " Bytes ")).isTrue();
        CentralMirror m = mirror(dir);
        assertThat(m.vouches()).isTrue();
        assertThat(m.centralVouches().vouches()).isFalse();
        assertThat(m.centralVouches().enabled()).isTrue();
        assertThat(new CentralMirror(dir, Duration.ofHours(4), false).vouches()).isFalse();
    }

    // ---- the transport behaviour, against a local server: no network -----------

    /**
     * Two contexts on one loopback server stand in for Central and the mirror, so the failover is
     * exercised end to end without touching the real hosts — which, given the whole point is a rate
     * limit, would be a poor way to test it.
     */
    @Test
    void a_central_429_is_reissued_against_the_mirror_in_the_same_call(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/maven2/", ex -> {
            hits.add("central" + ex.getRequestURI().getPath());
            byte[] b = "rate limited".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(429, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });
        server.createContext("/mirror/", ex -> {
            hits.add("mirror" + ex.getRequestURI().getPath());
            byte[] b = "<metadata/>".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(200, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });
        server.start();
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    m);

            var response = http.get(
                    URI.create("http://127.0.0.1:" + port + "/maven2/org/tomlj/tomlj/maven-metadata.xml"), Map.of());

            assertThat(response.statusCode()).isEqualTo(200);
            assertThat(new String(response.body(), StandardCharsets.UTF_8)).isEqualTo("<metadata/>");
            // Central asked once, then the mirror answered — the resolve completes rather than failing.
            assertThat(hits)
                    .containsExactly(
                            "central/maven2/org/tomlj/tomlj/maven-metadata.xml",
                            "mirror/mirror/org/tomlj/tomlj/maven-metadata.xml");
            assertThat(m.active()).isTrue();
        } finally {
            server.stop(0);
        }
    }

    /** A mirror 5xx after the reroute is retried against the mirror, never against the Central that refused. */
    @Test
    void a_mirror_5xx_after_a_central_429_retries_the_mirror(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        var mirrorCalls = new AtomicInteger();
        HttpServer server = HttpServer.create(new InetSocketAddress(0), 0);
        server.createContext("/maven2/", ex -> {
            hits.add("central");
            ex.sendResponseHeaders(429, -1);
            ex.close();
        });
        server.createContext("/mirror/", ex -> {
            hits.add("mirror");
            if (mirrorCalls.getAndIncrement() == 0) {
                ex.sendResponseHeaders(503, -1);
                ex.close();
                return;
            }
            byte[] b = "<metadata/>".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(200, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });
        server.start();
        try {
            int port = server.getAddress().getPort();
            // Distinct host names, so Central's cooldown does not also cover the mirror.
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://localhost:" + port + "/mirror");
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .build(),
                    new Duration[] {Duration.ofMillis(1), Duration.ofMillis(1)},
                    m);

            var response = http.get(
                    URI.create("http://127.0.0.1:" + port + "/maven2/org/tomlj/tomlj/maven-metadata.xml"), Map.of());

            assertThat(response.statusCode()).isEqualTo(200);
            assertThat(hits).containsExactly("central", "mirror", "mirror");
        } finally {
            server.stop(0);
        }
    }

    /**
     * A streamed 429 has a body nobody will read. The reissue to the mirror drains it first, as a
     * retried 5xx is drained: the server here runs its handlers on one thread and answers with a
     * body far larger than the socket buffers, so an undrained refusal leaves that thread blocked
     * in its write and the mirror request is never served.
     */
    @Test
    void a_streamed_central_429_is_drained_before_the_mirror_is_asked(@TempDir Path dir) throws Exception {
        byte[] big = new byte[64 << 20];
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/maven2/", ex -> {
            ex.sendResponseHeaders(429, big.length);
            ex.getResponseBody().write(big);
            ex.close();
        });
        server.createContext("/mirror/", ex -> {
            byte[] b = "jar-bytes".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(200, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });
        server.start();
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    m);
            URI uri = URI.create("http://127.0.0.1:" + port + "/maven2/org/tomlj/tomlj/1.0/tomlj-1.0.jar");

            var response = CompletableFuture.supplyAsync(() -> {
                        try {
                            return http.getStream(uri, Map.of());
                        } catch (Exception e) {
                            throw new IllegalStateException(e);
                        }
                    })
                    .get(20, TimeUnit.SECONDS);

            assertThat(response.statusCode()).isEqualTo(200);
            try (var body = response.body()) {
                assertThat(new String(body.readAllBytes(), StandardCharsets.UTF_8))
                        .isEqualTo("jar-bytes");
            }
        } finally {
            server.stop(0);
        }
    }

    /** One loopback server: Central under {@code /maven2/} answering {@code central}, the mirror under {@code /mirror/} answering 404. */
    private static HttpServer centralAndAMirrorWithout(int central, List<String> hits) throws IOException {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/maven2/", ex -> {
            hits.add("central");
            ex.sendResponseHeaders(central, -1);
            ex.close();
        });
        server.createContext("/mirror/", ex -> {
            hits.add("mirror");
            ex.sendResponseHeaders(404, -1);
            ex.close();
        });
        server.start();
        return server;
    }

    private static Http http(Path dir, CentralMirror m) {
        return new Http(
                HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(5)).build(),
                new Duration[] {Duration.ofMillis(1)},
                m,
                new HostCooldown(dir.resolve("cooldown")));
    }

    /**
     * The mirror can lag Central. When Central refused the request and the mirror answered 404,
     * nobody said the file is absent: the fetch fails naming the refusal, never as a miss.
     */
    @Test
    void a_mirror_404_after_a_central_429_is_not_a_miss(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = centralAndAMirrorWithout(429, hits);
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            URI jar = URI.create("http://127.0.0.1:" + port + "/maven2/org/jspecify/jspecify/1.0.0/jspecify-1.0.0.jar");

            assertThatThrownBy(() -> http(dir, m).getStream(jar, Map.of()))
                    .isInstanceOf(IOException.class)
                    .hasMessage("could not fetch " + jar
                            + ": Maven Central is rate-limiting this host (HTTP 429) and its mirror does not"
                            + " have it; the artifact may exist");
            assertThat(hits).containsExactly("central", "mirror");
        } finally {
            server.stop(0);
        }
    }

    @Test
    void a_mirror_404_while_the_window_is_open_is_not_a_miss(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = centralAndAMirrorWithout(200, hits);
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            m.noteBlocked();
            URI pom = URI.create("http://127.0.0.1:" + port + "/maven2/org/scala-lang/scala3-library_3/3.7.0/x.pom");

            assertThatThrownBy(() -> http(dir, m).get(pom, Map.of()))
                    .hasMessageContaining("Maven Central is blocking this host (Cloudflare) and its mirror");
            assertThat(hits).containsExactly("mirror");
        } finally {
            server.stop(0);
        }
    }

    /** A download asked of the mirror by name, as Central's files are by default, hears the mirror's own 404. */
    @Test
    void the_mirror_asked_by_name_answers_its_own_404(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = centralAndAMirrorWithout(200, hits);
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            URI onMirror = m.routeForDownload(URI.create("http://127.0.0.1:" + port + "/maven2/a/b/1/b-1.jar"));

            var response = http(dir, m).getStream(onMirror, Map.of());
            response.body().close();

            assertThat(response.statusCode()).isEqualTo(404);
            assertThat(hits).containsExactly("mirror");
        } finally {
            server.stop(0);
        }
    }

    /**
     * Under a rate limit, a file the mirror does not have is asked of Central once Central's cooldown
     * has lapsed, so a release the mirror lags on is not unreachable for the whole window.
     */
    @Test
    void under_a_rate_limit_a_file_the_mirror_lacks_is_asked_of_central(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = centralAndAMirrorWithout(200, hits);
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            m.noteRateLimited();
            URI jar = URI.create("http://127.0.0.1:" + port + "/maven2/a/b/1/b-1.jar");

            var response = http(dir, m).getStream(jar, Map.of());
            response.body().close();

            assertThat(response.statusCode()).isEqualTo(200);
            assertThat(hits).containsExactly("mirror", "central");
        } finally {
            server.stop(0);
        }
    }

    /**
     * A download asks the mirror by name first and falls back to Central's URL when the mirror lacks
     * the file. Inside a rate-limit window that fallback goes straight to Central: the mirror has
     * just answered for this file, so it is not asked twice. Central and the mirror are named hosts
     * reached through a proxy, so the mirror's URL is not Central's.
     */
    @Test
    void under_a_rate_limit_a_download_the_mirror_lacks_asks_the_mirror_once(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = centralAndAMirrorWithout(200, hits);
        try {
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "central.example.test", "http://mirror.example.test/mirror");
            m.noteRateLimited();
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .proxy(ProxySelector.of(server.getAddress()))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    m,
                    new HostCooldown(dir.resolve("cooldown")));
            URI jar = URI.create("http://central.example.test/maven2/a/b/1/b-1.jar");

            var onMirror = http.getStream(m.routeForDownload(jar), Map.of());
            onMirror.body().close();
            var fallback = http.getStream(jar, Map.of());
            fallback.body().close();

            assertThat(onMirror.statusCode()).isEqualTo(404);
            assertThat(fallback.statusCode()).isEqualTo(200);
            assertThat(hits).containsExactly("mirror", "central");

            // The miss spared that one fallback; a later ask of the file tries the mirror again.
            http.getStream(jar, Map.of()).body().close();
            assertThat(hits).containsExactly("mirror", "central", "mirror", "central");
        } finally {
            server.stop(0);
        }
    }

    /** Version enumeration stays on one source for the window: metadata the mirror lacks is not asked of Central. */
    @Test
    void under_a_rate_limit_metadata_the_mirror_lacks_is_not_asked_of_central(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = centralAndAMirrorWithout(200, hits);
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            m.noteRateLimited();
            URI metadata = URI.create("http://127.0.0.1:" + port + "/maven2/a/b/maven-metadata.xml");

            assertThatThrownBy(() -> http(dir, m).get(metadata, Map.of()))
                    .hasMessageContaining("Maven Central is rate-limiting this host (HTTP 429) and its mirror");
            assertThat(hits).containsExactly("mirror");
        } finally {
            server.stop(0);
        }
    }

    /**
     * Central still cooling down from its refusal is not asked for a file the mirror lacks. Central
     * and the mirror are named hosts reached through a proxy, since loopback never cools down.
     */
    @Test
    void a_central_still_cooling_down_is_not_asked_for_a_file_the_mirror_lacks(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = centralAndAMirrorWithout(200, hits);
        try {
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "central.example.test", "http://mirror.example.test/mirror");
            m.noteRateLimited();
            HostCooldown cooldown = new HostCooldown(dir.resolve("cooldown"));
            cooldown.noteRateLimited("central.example.test", Optional.empty());
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .proxy(ProxySelector.of(server.getAddress()))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    m,
                    cooldown);
            URI jar = URI.create("http://central.example.test/maven2/a/b/1/b-1.jar");

            assertThatThrownBy(() -> http.getStream(jar, Map.of()))
                    .hasMessage("could not fetch " + jar
                            + ": Maven Central is rate-limiting this host (HTTP 429) and its mirror does not"
                            + " have it; the artifact may exist");
            assertThat(hits).containsExactly("mirror");

            cooldown.clear("central.example.test");
            var response = http.getStream(jar, Map.of());
            response.body().close();
            assertThat(response.statusCode()).isEqualTo(200);
            assertThat(hits).containsExactly("mirror", "mirror", "central");
        } finally {
            server.stop(0);
        }
    }

    /** A 429 is reissued against the mirror, and named, even when the window it opens cannot be recorded. */
    @Test
    void a_429_whose_window_cannot_be_recorded_still_goes_to_the_mirror(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = centralAndAMirrorWithout(429, hits);
        try {
            int port = server.getAddress().getPort();
            Path notADirectory = Files.writeString(dir.resolve("cache"), "");
            CentralMirror m = new CentralMirror(
                    notADirectory, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            URI jar = URI.create("http://127.0.0.1:" + port + "/maven2/a/b/1/b-1.jar");

            assertThatThrownBy(() -> http(dir, m).getStream(jar, Map.of()))
                    .hasMessage("could not fetch " + jar
                            + ": Maven Central is rate-limiting this host (HTTP 429) and its mirror does not"
                            + " have it; the artifact may exist");
            assertThat(hits).containsExactly("central", "mirror");
            assertThat(m.active()).isFalse();
        } finally {
            server.stop(0);
        }
    }

    @Test
    void once_the_window_is_open_central_is_never_asked_again(@TempDir Path dir) throws Exception {
        // One 429 should cost one request to Central, not one per call.
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/maven2/", ex -> {
            hits.add("central");
            ex.sendResponseHeaders(429, -1);
            ex.close();
        });
        server.createContext("/mirror/", ex -> {
            hits.add("mirror");
            ex.sendResponseHeaders(200, -1);
            ex.close();
        });
        server.start();
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            m.noteRateLimited(); // window already open, e.g. from an earlier build
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    m);

            URI u = URI.create("http://127.0.0.1:" + port + "/maven2/org/foo/bar/maven-metadata.xml");
            http.get(u, Map.of());
            http.get(u, Map.of());

            assertThat(hits).containsExactly("mirror", "mirror");
        } finally {
            server.stop(0);
        }
    }

    @Test
    void a_non_429_central_response_opens_no_window(@TempDir Path dir) throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/maven2/", ex -> {
            ex.sendResponseHeaders(404, -1);
            ex.close();
        });
        server.start();
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    m);

            assertThat(http.get(URI.create("http://127.0.0.1:" + port + "/maven2/a/b/maven-metadata.xml"), Map.of())
                            .statusCode())
                    .isEqualTo(404);
            assertThat(m.active()).isFalse(); // a genuine miss is not a rate limit
        } finally {
            server.stop(0);
        }
    }

    // ---- a Cloudflare block: Central's other way of refusing a host ---------------

    /**
     * Central fronts its edge with Cloudflare, and a host it judges abusive is answered 403 with
     * {@code Server: cloudflare} on every request while curl from the next machine gets 200. A 403
     * without those headers is a plain permission answer and is handed back as one.
     */
    @Test
    void a_central_403_from_cloudflare_is_reissued_against_the_mirror_and_the_note_names_the_block(@TempDir Path dir)
            throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/maven2/", ex -> {
            hits.add("central");
            byte[] b = "This IP has been blocked".getBytes(StandardCharsets.UTF_8);
            ex.getResponseHeaders().set("Server", "cloudflare");
            ex.getResponseHeaders().set("cf-ray", "a3c709d5db0ea68c-MIA");
            ex.sendResponseHeaders(403, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });
        server.createContext("/mirror/", ex -> {
            hits.add("mirror");
            byte[] b = "<metadata/>".getBytes(StandardCharsets.UTF_8);
            ex.sendResponseHeaders(200, b.length);
            ex.getResponseBody().write(b);
            ex.close();
        });
        server.start();
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    m);

            var response = http.get(
                    URI.create("http://127.0.0.1:" + port
                            + "/maven2/org/junit/platform/junit-platform-launcher/maven-metadata.xml"),
                    Map.of());

            assertThat(response.statusCode()).isEqualTo(200);
            assertThat(hits).containsExactly("central", "mirror");
            assertThat(m.active()).isTrue();
            assertThat(m.note()).contains("Maven Central is blocking this host (Cloudflare); using the mirror for 4 h");
        } finally {
            server.stop(0);
        }
    }

    /**
     * With the mirror switched off there is nowhere to reissue the request, so the block itself is
     * the answer: one request, named as Cloudflare's block with the switch that keeps the mirror
     * off, not a bare 403 the caller retries.
     */
    @Test
    void with_the_mirror_off_a_cloudflare_403_is_named_as_a_block(@TempDir Path dir) throws Exception {
        var hits = new CopyOnWriteArrayList<String>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/maven2/", ex -> {
            hits.add("central");
            ex.getResponseHeaders().set("Server", "cloudflare");
            ex.sendResponseHeaders(403, -1);
            ex.close();
        });
        server.start();
        try {
            int port = server.getAddress().getPort();
            CentralMirror off = new CentralMirror(
                    dir, Duration.ofHours(4), false, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    off);
            URI uri = URI.create("http://127.0.0.1:" + port + "/maven2/a/b/1.0/b-1.0.jar");

            assertThatThrownBy(() -> http.get(uri, Map.of()))
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining("Maven Central is blocking this host (Cloudflare)")
                    .hasMessageContaining("HTTP 403 fetching " + uri)
                    .hasMessageContaining("unset " + CentralMirror.ENV_DISABLE + " to use the mirror");
            assertThat(hits).as("a block is not retried").hasSize(1);
            assertThat(off.active()).isFalse();
        } finally {
            server.stop(0);
        }
    }

    @Test
    void a_403_without_cloudflares_headers_is_a_plain_answer_and_opens_no_window(@TempDir Path dir) throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/maven2/", ex -> {
            ex.sendResponseHeaders(403, -1);
            ex.close();
        });
        server.start();
        try {
            int port = server.getAddress().getPort();
            CentralMirror m = new CentralMirror(
                    dir, Duration.ofHours(4), true, "127.0.0.1", "http://127.0.0.1:" + port + "/mirror");
            Http http = new Http(
                    HttpClient.newBuilder()
                            .connectTimeout(Duration.ofSeconds(5))
                            .build(),
                    new Duration[] {Duration.ofMillis(1)},
                    m);

            assertThat(http.get(URI.create("http://127.0.0.1:" + port + "/maven2/a/b/maven-metadata.xml"), Map.of())
                            .statusCode())
                    .isEqualTo(403);
            assertThat(m.active()).isFalse();
            assertThat(m.note()).isEmpty();
        } finally {
            server.stop(0);
        }
    }

    @Test
    void the_block_is_recognised_by_either_cloudflare_header() {
        assertThat(CentralMirror.isCloudflareBlock(403, headers("Server", "cloudflare")))
                .isTrue();
        assertThat(CentralMirror.isCloudflareBlock(403, headers("server", "Cloudflare")))
                .isTrue();
        assertThat(CentralMirror.isCloudflareBlock(403, headers("cf-mitigated", "challenge")))
                .isTrue();
        assertThat(CentralMirror.isCloudflareBlock(403, headers("Server", "nginx")))
                .isFalse();
        assertThat(CentralMirror.isCloudflareBlock(403, headers())).isFalse();
        // Cloudflare in front of a healthy origin passes its header through on every answer.
        assertThat(CentralMirror.isCloudflareBlock(200, headers("Server", "cloudflare")))
                .isFalse();
        assertThat(CentralMirror.isCloudflareBlock(429, headers("Server", "cloudflare")))
                .isFalse();
    }

    @Test
    void the_note_names_the_cause_that_opened_the_window(@TempDir Path dir) throws Exception {
        CentralMirror m = mirror(dir);
        assertThat(m.note()).isEmpty();

        m.noteRateLimited();
        assertThat(m.note()).contains("Maven Central is rate-limiting this host (HTTP 429); using the mirror for 4 h");

        m.noteBlocked();
        assertThat(m.note()).contains("Maven Central is blocking this host (Cloudflare); using the mirror for 4 h");

        // The window is armed by hand with an empty file: the rate-limit wording is the default.
        Files.writeString(m.stampFile(), "");
        assertThat(m.note()).hasValueSatisfying(n -> assertThat(n).contains("rate-limiting this host (HTTP 429)"));
    }

    @Test
    void a_block_extends_a_window_a_rate_limit_opened(@TempDir Path dir) throws Exception {
        CentralMirror m = mirror(dir);
        m.noteRateLimited();
        Files.setLastModifiedTime(m.stampFile(), FileTime.from(Instant.now().minus(Duration.ofHours(3))));
        Instant before = m.activeUntil();

        m.noteBlocked();

        assertThat(m.activeUntil()).isAfter(before);
    }

    private static HttpHeaders headers(String... nameValue) {
        var map = new LinkedHashMap<String, List<String>>();
        for (int i = 0; i < nameValue.length; i += 2) map.put(nameValue[i], List.of(nameValue[i + 1]));
        return HttpHeaders.of(map, (a, b) -> true);
    }
}
