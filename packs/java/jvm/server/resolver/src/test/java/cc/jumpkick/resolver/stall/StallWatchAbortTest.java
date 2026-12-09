// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver.stall;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.http.Http;
import cc.jumpkick.http.InFlightRequests;
import cc.jumpkick.testing.FakeClock;
import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;
import java.net.URI;
import java.time.Duration;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;

/**
 * A watch that trips gives up on the request its worker is parked on, before it interrupts the
 * worker: the read ends as abandoned ({@link InFlightRequests.Aborted}), not by whatever an
 * interrupt reaches, and not when the server answers.
 */
class StallWatchAbortTest {

    @Test
    @Timeout(20)
    void a_tripped_watch_abandons_the_request_its_worker_waits_on() throws Exception {
        CountDownLatch release = new CountDownLatch(1);
        // The window passes only once the request is parked on the server, however slowly the
        // worker gets there.
        FakeClock clock = new FakeClock();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(Executors.newCachedThreadPool());
        server.createContext("/", exchange -> {
            clock.advance(Duration.ofSeconds(1));
            try {
                release.await(10, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            exchange.close();
        });
        server.start();
        try {
            URI uri = URI.create("http://127.0.0.1:" + server.getAddress().getPort() + "/never/answers.pom");
            StallWatch watch = new StallWatch(clock, 300, "no read", () -> 0L, () -> "reading", () -> "");
            AtomicReference<Throwable> failure = new AtomicReference<>();
            Thread worker = Thread.ofVirtual().start(() -> {
                watch.start(Thread.currentThread());
                try {
                    new Http().get(uri);
                } catch (Throwable t) {
                    failure.set(t);
                } finally {
                    watch.stop();
                }
            });
            assertThat(worker.join(Duration.ofSeconds(8))).as("the read ended").isTrue();

            assertThat(watch.tripped()).isTrue();
            assertThat(failure.get()).isInstanceOf(InFlightRequests.Aborted.class);
        } finally {
            release.countDown();
            server.stop(0);
        }
    }
}
