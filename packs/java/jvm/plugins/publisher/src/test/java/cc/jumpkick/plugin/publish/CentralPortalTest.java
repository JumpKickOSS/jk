// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.publish;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.Http;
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
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Queue;
import java.util.Random;
import java.util.concurrent.ConcurrentLinkedQueue;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A stub Portal on loopback: the upload hands out an id, the status walks the states. */
class CentralPortalTest {

    private HttpServer server;
    private URI base;
    private final List<String> requests = new ArrayList<>();
    private final List<String> authorizations = new ArrayList<>();
    private volatile byte[] uploaded = new byte[0];
    private volatile String contentLength = "";
    private final AtomicInteger polls = new AtomicInteger();
    private volatile List<String> walk = List.of("PENDING", "VALIDATING", "VALIDATED");
    private volatile String errorsJson = "";
    private volatile int uploadStatus = 201;
    private volatile int deploymentStatus = 204;

    /** A clock the test moves by hand, so a deadline passes through a method call and never a wait. */
    private static final class TestClock implements Clock {
        private long nanos;

        TestClock() {}

        /** A clock whose reading starts at {@code nanos}: a monotonic ticker has no fixed origin. */
        TestClock(long nanos) {
            this.nanos = nanos;
        }

        @Override
        public long millis() {
            return nanos / 1_000_000;
        }

        @Override
        public long nanos() {
            return nanos;
        }

        void advance(Duration d) {
            nanos += d.toNanos();
        }
    }

    @BeforeEach
    void start() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/v1/publisher/upload", exchange -> {
            requests.add(exchange.getRequestMethod() + " " + exchange.getRequestURI());
            authorizations.add(exchange.getRequestHeaders().getFirst("Authorization"));
            contentLength = exchange.getRequestHeaders().getFirst("Content-Length");
            uploaded = exchange.getRequestBody().readAllBytes();
            byte[] id = "dep-1234".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(uploadStatus, id.length);
            exchange.getResponseBody().write(id);
            exchange.close();
        });
        server.createContext("/api/v1/publisher/deployment/", exchange -> {
            requests.add(exchange.getRequestMethod() + " " + exchange.getRequestURI());
            authorizations.add(exchange.getRequestHeaders().getFirst("Authorization"));
            exchange.sendResponseHeaders(deploymentStatus, -1);
            exchange.close();
        });
        server.createContext("/api/v1/publisher/status", exchange -> {
            requests.add(exchange.getRequestMethod() + " " + exchange.getRequestURI());
            Integer failure = statusFailures.poll();
            if (failure != null) {
                exchange.sendResponseHeaders(failure, -1);
                exchange.close();
                return;
            }
            int n = Math.min(polls.getAndIncrement(), walk.size() - 1);
            String state = walk.get(n);
            String body = "{\"deploymentId\":\"dep-1234\",\"deploymentName\":\"widget-1.0.0\",\"deploymentState\":\""
                    + state + "\"" + ("FAILED".equals(state) ? ",\"errors\":" + errorsJson : "") + "}";
            byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().add("Content-Type", "application/json");
            exchange.sendResponseHeaders(200, bytes.length);
            exchange.getResponseBody().write(bytes);
            exchange.close();
        });
        server.start();
        base = URI.create("http://127.0.0.1:" + server.getAddress().getPort());
    }

    /** What the next status reads answer instead of the deployment's state. */
    private final Queue<Integer> statusFailures = new ConcurrentLinkedQueue<>();

    @TempDir
    Path dir;

    /** A bundle file holding {@code text}: the upload streams from disk. */
    private Path bundle(String text) throws IOException {
        return Files.writeString(dir.resolve("bundle.zip"), text);
    }

    @AfterEach
    void stop() {
        server.stop(0);
    }

    @Test
    void upload_is_a_bearer_multipart_post_that_returns_the_deployment_id() throws Exception {
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        String id = portal.upload(bundle("zip"), "widget-1.0.0");
        assertThat(id).isEqualTo("dep-1234");
        assertThat(requests)
                .containsExactly("POST /api/v1/publisher/upload?name=widget-1.0.0&publishingType=USER_MANAGED");
        assertThat(authorizations).containsExactly("Bearer tok");
        String body = new String(uploaded, StandardCharsets.ISO_8859_1);
        assertThat(body)
                .contains("name=\"bundle\"; filename=\"widget-1.0.0.zip\"")
                .contains("\r\n\r\nzip\r\n--");
    }

    /** The bundle streams from its file into the part, byte for byte, with a declared length. */
    @Test
    void a_binary_bundle_reaches_the_portal_unchanged_between_the_part_headers() throws Exception {
        byte[] zip = new byte[3 * 1024 * 1024 + 17];
        new Random(7).nextBytes(zip);
        Path file = Files.write(dir.resolve("big.zip"), zip);
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        portal.upload(file, "widget-1.0.0");
        byte[] body = uploaded;
        assertThat(contentLength).isEqualTo(String.valueOf(body.length));
        String text = new String(body, StandardCharsets.ISO_8859_1);
        int start = text.indexOf("\r\n\r\n") + 4;
        String tail = text.substring(start + zip.length);
        assertThat(Arrays.copyOfRange(body, start, start + zip.length)).isEqualTo(zip);
        assertThat(tail).matches("\r\n------jk-central-[-0-9a-f]+--\r\n");
    }

    /** The Portal may have taken a bundle it then answers 5xx for: a second upload would be a second deployment. */
    @Test
    void an_upload_answered_with_a_server_error_is_not_sent_again() throws Exception {
        uploadStatus = 503;
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        assertThatThrownBy(() -> portal.upload(bundle("zip"), "widget-1.0.0"))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("503");
        assertThat(requests)
                .containsExactly("POST /api/v1/publisher/upload?name=widget-1.0.0&publishingType=USER_MANAGED");
    }

    /**
     * A poster sends the calls instead (jkd, which holds the login): the upload is the same
     * multipart body from a file, the id is the answer's body, and status and release go the same way.
     */
    @Test
    void a_poster_sends_the_upload_status_and_release() throws Exception {
        HttpClient client = HttpClient.newHttpClient();
        List<String> types = new ArrayList<>();
        CentralPortal.Poster poster = (uri, body, contentType) -> {
            var b = HttpRequest.newBuilder(uri)
                    .header("Authorization", "Bearer from-the-daemon")
                    .POST(body == null ? HttpRequest.BodyPublishers.noBody() : HttpRequest.BodyPublishers.ofFile(body));
            if (contentType != null) b.header("Content-Type", contentType);
            types.add(String.valueOf(contentType));
            var r = client.send(b.build(), HttpResponse.BodyHandlers.ofString());
            return new CentralPortal.Answer(r.statusCode(), r.body());
        };
        CentralPortal portal = new CentralPortal(base, poster);
        String id = portal.upload(bundle("zip"), "widget-1.0.0");
        assertThat(id).isEqualTo("dep-1234");
        String body = new String(uploaded, StandardCharsets.ISO_8859_1);
        assertThat(body)
                .contains("name=\"bundle\"; filename=\"widget-1.0.0.zip\"")
                .matches("(?s)------jk-central-[-0-9a-f]+\r\n.*\r\n\r\nzip\r\n------jk-central-[-0-9a-f]+--\r\n");
        assertThat(types.getFirst()).startsWith("multipart/form-data; boundary=----jk-central-");
        assertThat(Files.list(dir).map(p -> p.getFileName().toString())).containsExactly("bundle.zip");
        CentralPortal.Status status = portal.awaitTerminal(
                id, CentralPortal.Until.VALIDATED, Duration.ofMinutes(1), new TestClock(), millis -> {});
        assertThat(status.state()).isEqualTo("VALIDATED");
        portal.publish(id);
        assertThat(requests.getLast()).isEqualTo("POST /api/v1/publisher/deployment/dep-1234");
        assertThat(authorizations).containsOnly("Bearer from-the-daemon");
        uploadStatus = 400;
        assertThatThrownBy(() -> portal.upload(bundle("zip"), "widget-1.0.0"))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("HTTP 400");
    }

    @Test
    void a_basic_credential_is_the_portal_s_base64_user_token() throws Exception {
        assertThat(CentralPortal.bearerToken(new RepoCredential.Basic("name", "secret")))
                .isEqualTo("bmFtZTpzZWNyZXQ=");
        assertThatThrownBy(() -> CentralPortal.bearerToken(RepoCredential.ANONYMOUS))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("jk repo login central");
    }

    @Test
    void the_poll_walks_to_validated() throws Exception {
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        List<Long> sleeps = new ArrayList<>();
        CentralPortal.Status status = portal.awaitTerminal(
                "dep-1234", CentralPortal.Until.VALIDATED, Duration.ofMinutes(1), new TestClock(), sleeps::add);
        assertThat(status.state()).isEqualTo("VALIDATED");
        assertThat(status.errors()).isEmpty();
        assertThat(polls.get()).isEqualTo(3);
        assertThat(sleeps).containsExactly(500L, 1000L);
    }

    @Test
    void a_poll_for_published_walks_through_validated_to_published() throws Exception {
        walk = List.of("PENDING", "VALIDATED", "PUBLISHING", "PUBLISHED");
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        CentralPortal.Status status = portal.awaitTerminal(
                "dep-1234", CentralPortal.Until.PUBLISHED, Duration.ofMinutes(1), new TestClock(), millis -> {});
        assertThat(status.state()).isEqualTo("PUBLISHED");
        assertThat(polls.get()).isEqualTo(4);
    }

    @Test
    void a_failed_deployment_carries_every_error_the_portal_grouped() throws Exception {
        walk = List.of("PENDING", "FAILED");
        errorsJson = "{\"common\":[\"Missing signature for file: widget-1.0.0.pom\"],"
                + "\"pkg:maven/com.example/widget@1.0.0\":[\"Javadocs must be provided but not found in entries\"]}";
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        CentralPortal.Status status = portal.awaitTerminal(
                "dep-1234", CentralPortal.Until.VALIDATED, Duration.ofMinutes(1), new TestClock(), millis -> {});
        assertThat(status.failed()).isTrue();
        assertThat(status.errors())
                .containsExactly(
                        "Missing signature for file: widget-1.0.0.pom",
                        "Javadocs must be provided but not found in entries");
    }

    @Test
    void a_poll_that_never_settles_gives_up_naming_the_deployment_and_its_state() throws Exception {
        walk = List.of("VALIDATING");
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        // Every sleep moves the clock, so the deadline passes after a handful of polls, not a wait.
        TestClock clock = new TestClock();
        assertThatThrownBy(() -> portal.awaitTerminal(
                        "dep-1234",
                        CentralPortal.Until.VALIDATED,
                        Duration.ofSeconds(3),
                        clock,
                        millis -> clock.advance(Duration.ofMillis(millis))))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("dep-1234")
                .hasMessageContaining("VALIDATING");
    }

    @Test
    void a_ticker_near_its_upper_bound_still_waits_out_the_timeout() throws Exception {
        walk = List.of("PENDING", "VALIDATING", "VALIDATED");
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        // The deadline is past Long.MAX_VALUE here and wraps: only a difference of two readings
        // compares the way the time actually ran.
        TestClock clock = new TestClock(Long.MAX_VALUE - Duration.ofSeconds(1).toNanos());
        CentralPortal.Status status = portal.awaitTerminal(
                "dep-1234",
                CentralPortal.Until.VALIDATED,
                Duration.ofMinutes(1),
                clock,
                millis -> clock.advance(Duration.ofMillis(millis)));
        assertThat(status.state()).isEqualTo("VALIDATED");
        assertThat(polls.get()).isEqualTo(3);
    }

    @Test
    void a_quote_or_line_break_in_the_name_cannot_end_the_filename_parameter() throws Exception {
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        portal.upload(bundle("zip"), "widget\"; name=\"x\r\nX-Injected: 1");
        String body = new String(uploaded, StandardCharsets.ISO_8859_1);
        assertThat(body)
                .contains("name=\"bundle\"; filename=\"widget%22; name=%22x%0D%0AX-Injected: 1.zip\"\r\n")
                .doesNotContain("\r\nX-Injected");
    }

    @Test
    void the_status_document_is_parsed_defensively() throws Exception {
        assertThat(CentralPortal.parseStatus("{\"deploymentState\":\"PENDING\"}", "d")
                        .errors())
                .isEmpty();
        assertThat(CentralPortal.parseStatus("{\"deploymentState\":\"FAILED\",\"errors\":[\"a\",\"b\"]}", "d")
                        .errors())
                .containsExactly("a", "b");
        assertThat(CentralPortal.parseStatus("{\"deploymentState\":\"FAILED\",\"errors\":\"just one\"}", "d")
                        .errors())
                .containsExactly("just one");
        assertThatThrownBy(() -> CentralPortal.parseStatus("{\"nope\":1}", "d"))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("deploymentState");
        assertThatThrownBy(() -> CentralPortal.parseStatus("<html>", "d")).isInstanceOf(IOException.class);
    }

    @Test
    void publish_posts_the_deployment_with_the_bearer_token() throws Exception {
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        portal.publish("dep-1234");
        assertThat(requests).containsExactly("POST /api/v1/publisher/deployment/dep-1234");
        assertThat(authorizations).containsExactly("Bearer tok");
    }

    @Test
    void a_publish_the_portal_refuses_names_the_status_and_the_deployment() throws Exception {
        deploymentStatus = 400;
        CentralPortal portal = new CentralPortal(base, new RepoCredential.Bearer("tok"), new Http());
        assertThatThrownBy(() -> portal.publish("dep-1234"))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("HTTP 400")
                .hasMessageContaining("dep-1234");
    }

    /** The Portal's calls as jkd sends them: each once, whatever it is answered. */
    private CentralPortal sentOnce() {
        HttpClient client = HttpClient.newHttpClient();
        return new CentralPortal(base, (uri, body, contentType) -> {
            var b = HttpRequest.newBuilder(uri)
                    .POST(body == null ? HttpRequest.BodyPublishers.noBody() : HttpRequest.BodyPublishers.ofFile(body));
            var r = client.send(b.build(), HttpResponse.BodyHandlers.ofString());
            return new CentralPortal.Answer(r.statusCode(), r.body());
        });
    }

    private CentralDeployment deployment(TestClock clock) {
        return new CentralDeployment(
                sentOnce(), clock, millis -> clock.advance(Duration.ofMillis(millis)), line -> said.add(line));
    }

    private final List<String> said = new ArrayList<>();

    private long uploads() {
        return requests.stream().filter(r -> r.contains("/upload")).count();
    }

    @Test
    void a_failed_status_read_is_asked_again() throws Exception {
        walk = List.of("PENDING", "VALIDATED");
        statusFailures.addAll(List.of(502, 503));
        TestClock clock = new TestClock();
        CentralPortal.Status status = sentOnce()
                .awaitTerminal(
                        "dep-1234",
                        CentralPortal.Until.VALIDATED,
                        Duration.ofMinutes(1),
                        clock,
                        millis -> clock.advance(Duration.ofMillis(millis)));
        assertThat(status.state()).isEqualTo("VALIDATED");
    }

    @Test
    void a_status_read_the_portal_refuses_ends_the_wait() {
        for (int refusal : List.of(401, 403, 404)) {
            statusFailures.add(refusal);
            assertThatThrownBy(() -> sentOnce()
                            .awaitTerminal(
                                    "dep-1234",
                                    CentralPortal.Until.VALIDATED,
                                    Duration.ofMinutes(1),
                                    new TestClock(),
                                    millis -> {}))
                    .hasMessageContaining("HTTP " + refusal);
        }
    }

    @Test
    void a_run_cut_short_is_taken_up_by_the_next_of_the_same_content() throws Exception {
        walk = List.of("VALIDATED");
        deploymentStatus = 502;
        Path bundle = bundle("signed at noon");
        assertThatThrownBy(() -> deployment(new TestClock()).settle("u", bundle, "widget", "content", false))
                .hasMessageContaining("HTTP 502");

        // Signed again, so other bytes: the same release all the same.
        bundle("signed at one");
        deploymentStatus = 204;
        walk = List.of("VALIDATED", "VALIDATED", "PUBLISHED");
        polls.set(0);
        CentralDeployment.Ruling ruling = deployment(new TestClock()).settle("u", bundle, "widget", "content", false);
        assertThat(ruling.status().state()).isEqualTo("PUBLISHED");
        assertThat(uploads()).isEqualTo(1);
        assertThat(said).last().asString().contains("resuming deployment dep-1234");

        // The Portal has ruled: the next publish is a new deployment.
        polls.set(0);
        deployment(new TestClock()).settle("u", bundle, "widget", "content", false);
        assertThat(uploads()).isEqualTo(2);
    }

    @Test
    void other_content_or_a_dropped_deployment_is_uploaded() throws Exception {
        walk = List.of("VALIDATED");
        deploymentStatus = 502;
        Path bundle = bundle("zip");
        assertThatThrownBy(() -> deployment(new TestClock()).settle("u", bundle, "widget", "one", false));
        assertThatThrownBy(() -> deployment(new TestClock()).settle("u", bundle, "widget", "two", false));
        assertThat(uploads()).isEqualTo(2);
        statusFailures.add(404);
        assertThatThrownBy(() -> deployment(new TestClock()).settle("u", bundle, "widget", "two", false));
        assertThat(uploads()).isEqualTo(3);

        // A status that cannot be read is no reason for a second deployment.
        statusFailures.add(503);
        assertThatThrownBy(() -> deployment(new TestClock()).settle("u", bundle, "widget", "two", false))
                .hasMessageContaining("HTTP 503");
        assertThat(uploads()).isEqualTo(3);
    }
}
