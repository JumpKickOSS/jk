// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.http;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.net.URI;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;

/**
 * A repository that accepts a request and never answers is bounded by the request timeout, named
 * by URL while it is waited on, and not retried: the wait is paid once, not once per attempt.
 */
class HttpStallTest {

    private HttpServer server;
    private URI base;
    private final CountDownLatch release = new CountDownLatch(1);

    @BeforeEach
    void start() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(Executors.newCachedThreadPool());
        server.start();
        base = URI.create("http://127.0.0.1:" + server.getAddress().getPort());
    }

    @AfterEach
    void stop() {
        release.countDown();
        server.stop(0);
    }

    @Test
    @Timeout(60)
    void a_server_that_never_answers_fails_once_naming_the_url() throws Exception {
        AtomicInteger calls = new AtomicInteger();
        server.createContext("/never/answers.pom", exchange -> {
            calls.incrementAndGet();
            try {
                release.await(60, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            exchange.close();
        });
        Http http = new Http(Http.standardClient(), new Duration[] {Duration.ofMillis(10), Duration.ofMillis(10)})
                .withRequestTimeout(Duration.ofMillis(500));
        URI uri = base.resolve("/never/answers.pom");

        AtomicReference<Throwable> failure = new AtomicReference<>();
        Thread attempt = Thread.ofVirtual().start(() -> {
            try {
                http.get(uri);
            } catch (Throwable t) {
                failure.set(t);
            }
        });
        // The entry is the client's own, written as the request goes out, so it is read here rather
        // than from the server's handler, which a loaded host may schedule after the client gave up.
        String inFlight = awaitInFlight(uri);
        assertThat(inFlight)
                .as("while the read is parked the URL is what the process says it waits on")
                .contains("waiting on " + uri)
                .contains(" s)");
        attempt.join();

        assertThat(failure.get())
                .isInstanceOf(IOException.class)
                .hasMessageContaining(uri.toString())
                .hasMessageContaining("got no answer within 500 ms");
        awaitCalls(calls);
        assertThat(calls.get()).as("a silent server is not asked again").isEqualTo(1);
        assertThat(InFlightRequests.waitingOn())
                .as("the entry ends with the request")
                .doesNotContain(uri.toString());
    }

    /**
     * A request the caller abandons ({@link InFlightRequests#abort}, as a stall watch does) ends its
     * wait at once, with no interrupt and whatever its own timeout, and is not asked again.
     */
    @Test
    @Timeout(30)
    void an_abandoned_request_ends_its_wait_at_once_and_is_not_asked_again() throws Exception {
        AtomicInteger calls = new AtomicInteger();
        server.createContext("/abandoned/answers.pom", exchange -> {
            calls.incrementAndGet();
            try {
                release.await(30, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            exchange.close();
        });
        Http http = new Http(Http.standardClient(), new Duration[] {Duration.ofMillis(10), Duration.ofMillis(10)})
                .withRequestTimeout(Duration.ofSeconds(60));
        URI uri = base.resolve("/abandoned/answers.pom");

        AtomicReference<Throwable> failure = new AtomicReference<>();
        Thread attempt = Thread.ofVirtual().start(() -> {
            try {
                http.get(uri);
            } catch (Throwable t) {
                failure.set(t);
            }
        });
        awaitCalls(calls);
        assertThat(calls.get()).as("the request reached the server").isEqualTo(1);
        assertThat(InFlightRequests.abort(attempt))
                .as("the one request it has in flight")
                .isEqualTo(1);
        assertThat(attempt.join(Duration.ofSeconds(2))).as("the wait ended").isTrue();

        assertThat(failure.get()).isInstanceOf(InFlightRequests.Aborted.class);
        assertThat(calls.get()).as("an abandoned request is not asked again").isEqualTo(1);
        assertThat(InFlightRequests.abort(attempt))
                .as("nothing is left in flight")
                .isZero();
    }

    /** What the process says it waits on, once that names {@code uri}; a hang guard, not a deadline. */
    private static String awaitInFlight(URI uri) throws InterruptedException {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(30);
        while (System.nanoTime() < deadline) {
            String waiting = InFlightRequests.waitingOn();
            if (waiting.contains(uri.toString())) return waiting;
            Thread.sleep(5);
        }
        return InFlightRequests.waitingOn();
    }

    /** The request was sent, so the server sees it; how soon is the scheduler's business. */
    private static void awaitCalls(AtomicInteger calls) throws InterruptedException {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(30);
        while (calls.get() == 0 && System.nanoTime() < deadline) Thread.sleep(5);
    }

    /**
     * The timeout bounds the response headers; a body that trickles past it still arrives whole.
     * The headers go out at once and the body waits out the whole timeout before it finishes, so the
     * budget is generous enough for a loaded host to deliver headers and the body still outlasts it.
     */
    @Test
    @Timeout(30)
    void a_streamed_body_slower_than_the_timeout_still_arrives() throws Exception {
        Duration timeout = Duration.ofMillis(400);
        byte[] head = "slow ".getBytes(StandardCharsets.UTF_8);
        byte[] tail = "body".getBytes(StandardCharsets.UTF_8);
        server.createContext("/slow/body.jar", exchange -> {
            exchange.sendResponseHeaders(200, head.length + tail.length);
            try (var out = exchange.getResponseBody()) {
                out.write(head);
                out.flush();
                Thread.sleep(timeout.toMillis() + 250);
                out.write(tail);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        });
        Http http = new Http(Http.standardClient(), new Duration[0]).withRequestTimeout(timeout);

        long start = System.nanoTime();
        HttpResponse<InputStream> response = http.getStream(base.resolve("/slow/body.jar"));
        try (InputStream in = response.body()) {
            assertThat(new String(in.readAllBytes(), StandardCharsets.UTF_8)).isEqualTo("slow body");
        }
        assertThat(Duration.ofNanos(System.nanoTime() - start))
                .as("the body outlasted the timeout")
                .isGreaterThan(timeout);
    }

    /** A body that stops arriving fails the read that waits on it, naming the URL, instead of hanging. */
    @Test
    @Timeout(30)
    void a_streamed_body_that_stops_arriving_fails_the_read() throws Exception {
        byte[] head = "first bytes".getBytes(StandardCharsets.UTF_8);
        server.createContext("/stalled/body.jar", exchange -> {
            exchange.sendResponseHeaders(200, head.length + 100);
            try (var out = exchange.getResponseBody()) {
                out.write(head);
                out.flush();
                release.await(30, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        });
        Http http = new Http(Http.standardClient(), new Duration[0]).withBodyIdle(Duration.ofMillis(500));
        URI uri = base.resolve("/stalled/body.jar");

        HttpResponse<InputStream> response = http.getStream(uri);
        try (InputStream in = response.body()) {
            assertThat(in.readNBytes(head.length)).isEqualTo(head);
            assertThatThrownBy(in::read)
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining(uri.toString())
                    .hasMessageContaining("no bytes")
                    .hasMessageContaining("500 ms");
        }
        assertThat(Thread.currentThread().isInterrupted())
                .as("the watchdog's interrupt ends with the read")
                .isFalse();
    }

    /**
     * A buffered body that stops arriving fails the request as a streamed one fails its read, once
     * and not retried, and the host permit it was sent under is free for the next request.
     */
    @Test
    @Timeout(30)
    void a_buffered_body_that_stops_arriving_fails_once_and_frees_its_permit() throws Exception {
        AtomicInteger calls = new AtomicInteger();
        byte[] head = "<metadata>".getBytes(StandardCharsets.UTF_8);
        server.createContext("/stalled/maven-metadata.xml", exchange -> {
            calls.incrementAndGet();
            exchange.sendResponseHeaders(200, head.length + 100);
            try (var out = exchange.getResponseBody()) {
                out.write(head);
                out.flush();
                release.await(30, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        });
        Http http = new Http(Http.standardClient(), new Duration[] {Duration.ofMillis(10), Duration.ofMillis(10)})
                .withBodyIdle(Duration.ofMillis(300));
        URI uri = base.resolve("/stalled/maven-metadata.xml");
        HostRateLimiter oneAtATime = new HostRateLimiter(1);

        for (int i = 0; i < 2; i++) {
            assertThatThrownBy(() -> oneAtATime.run(uri, () -> http.get(uri)))
                    .as("request %d", i + 1)
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining(uri.toString())
                    .hasMessageContaining("no bytes")
                    .hasMessageContaining("300 ms");
        }
        assertThat(calls.get()).as("each stalled request is asked once").isEqualTo(2);
    }

    /** The bound is on the gap between bytes: a buffered body that keeps coming arrives whole. */
    @Test
    @Timeout(30)
    void a_buffered_body_slower_than_its_idle_bound_still_arrives() throws Exception {
        Duration idle = Duration.ofMillis(500);
        server.createContext("/trickle/body.json", exchange -> {
            exchange.sendResponseHeaders(200, 3);
            try (var out = exchange.getResponseBody()) {
                for (byte b : "abc".getBytes(StandardCharsets.UTF_8)) {
                    if (b != 'a') Thread.sleep(idle.toMillis() * 3 / 5);
                    out.write(b);
                    out.flush();
                }
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        });
        Http http = new Http(Http.standardClient(), new Duration[0]).withBodyIdle(idle);

        long start = System.nanoTime();
        HttpResponse<byte[]> response = http.get(base.resolve("/trickle/body.json"));
        assertThat(new String(response.body(), StandardCharsets.UTF_8)).isEqualTo("abc");
        assertThat(Duration.ofNanos(System.nanoTime() - start))
                .as("the body outlasted the idle bound")
                .isGreaterThan(idle);
    }

    /** Time the caller spends between reads is its own: only a read waiting on the server counts. */
    @Test
    @Timeout(30)
    void a_slow_reader_is_not_a_stalled_body() throws Exception {
        server.createContext("/whole/body.jar", exchange -> {
            byte[] body = "abc".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, body.length);
            try (var out = exchange.getResponseBody()) {
                out.write(body);
            }
        });
        Http http = new Http(Http.standardClient(), new Duration[0]).withBodyIdle(Duration.ofMillis(200));

        HttpResponse<InputStream> response = http.getStream(base.resolve("/whole/body.jar"));
        try (InputStream in = response.body()) {
            assertThat(in.read()).isEqualTo('a');
            Thread.sleep(600);
            assertThat(new String(in.readAllBytes(), StandardCharsets.UTF_8)).isEqualTo("bc");
        }
    }

    /** Headers later than a sub-second timeout fail the request, and the message names the budget it had. */
    @Test
    @Timeout(30)
    void late_headers_fail_naming_a_sub_second_budget() throws Exception {
        server.createContext("/late/headers.jar", exchange -> {
            try {
                release.await(30, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            exchange.close();
        });
        Http http = new Http(Http.standardClient(), new Duration[0]).withRequestTimeout(Duration.ofMillis(300));
        URI uri = base.resolve("/late/headers.jar");

        assertThatThrownBy(() -> http.getStream(uri))
                .isInstanceOf(IOException.class)
                .hasMessageContaining(uri.toString())
                .hasMessageContaining("got no answer within 300 ms");
    }

    @Test
    void a_timeout_is_spoken_in_seconds_when_whole_and_milliseconds_otherwise() {
        assertThat(Http.spoken(Duration.ofSeconds(2))).isEqualTo("2 s");
        assertThat(Http.spoken(Duration.ofMillis(400))).isEqualTo("400 ms");
        assertThat(Http.spoken(Duration.ofMillis(1500))).isEqualTo("1500 ms");
    }
}
