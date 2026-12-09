// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.catchThrowable;

import cc.jumpkick.testing.FakeClock;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.io.TempDir;

/**
 * An import's parent and BOM reads run under the resolve stall window: a repository that accepts
 * the request and never answers stops the import, which names the coordinate it was reading and
 * the URL it waited on instead of sitting silent. The window opens with the first read, so the
 * model building before it is never mistaken for a stalled read.
 *
 * <p>The window runs on a {@link FakeClock} the repository moves only once the POM request reaches
 * it, so the watch can trip only while that read is parked there, however slowly the import gets
 * that far; every other path answers 404 at once. The watch abandons the parked request, so the
 * import ends within the window and {@link #ENDS_WITHIN} of it, long before the repository would
 * have given up.
 */
class PomImporterStallTest {

    private HttpServer server;

    /** Run as the repository moves the clock: the moment the POM read is parked there. */
    private volatile Runnable clockAdvanced = () -> {};

    private URI base;
    private final CountDownLatch release = new CountDownLatch(1);
    private final FakeClock clock = new FakeClock();

    /** How long after its window a stalled import may take to end. */
    private static final Duration ENDS_WITHIN = Duration.ofSeconds(2);

    /** How long the repository holds a POM request before it closes it unanswered: past the bound. */
    private static final Duration HELD = Duration.ofSeconds(5);

    @BeforeEach
    void start() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.setExecutor(Executors.newCachedThreadPool());
        server.createContext("/", exchange -> {
            if (!exchange.getRequestURI().getPath().endsWith(".pom")) {
                // The checksum sidecars go out on their own threads before the POM: one that
                // reached the clock first would trip the watch before the POM read was in flight.
                exchange.sendResponseHeaders(404, -1);
                exchange.close();
                return;
            }
            clock.advance(Duration.ofSeconds(1));
            clockAdvanced.run();
            try {
                release.await(HELD.toMillis(), TimeUnit.MILLISECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            exchange.close();
        });
        server.start();
        base = URI.create("http://127.0.0.1:" + server.getAddress().getPort() + "/");
    }

    @AfterEach
    void stop() {
        release.countDown();
        server.stop(0);
    }

    @Test
    @Timeout(20)
    void a_parent_read_that_never_answers_stops_the_import_naming_the_url(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        Path pom = project.resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>com.acme.never</groupId>
                    <artifactId>never-parent</artifactId>
                    <version>1.0</version>
                    <relativePath/>
                  </parent>
                  <artifactId>stalled</artifactId>
                </project>
                """, StandardCharsets.UTF_8);
        long windowMs = 300;
        PomImporter importer =
                TestImporters.over(tempDir, base).stallWindowMs(windowMs).stallClock(clock);

        AtomicLong parked = new AtomicLong();
        clockAdvanced = () -> parked.compareAndSet(0, System.nanoTime());
        Throwable thrown = catchThrowable(() -> importer.importFrom(pom));
        long ended = System.nanoTime();

        assertThat(parked.get()).as("the POM read reached the repository").isNotZero();
        assertThat(Duration.ofNanos(ended - parked.get()))
                .as("the import ends within its window and %s, not when the repository gives up", ENDS_WITHIN)
                .isLessThan(Duration.ofMillis(windowMs).plus(ENDS_WITHIN));
        assertThat(thrown)
                .isInstanceOf(IOException.class)
                .hasMessageStartingWith("Resolution budget exceeded: no POM read advanced for 0 s while reading the"
                        + " parent com.acme.never:never-parent:1.0")
                .hasMessageContaining("waiting on " + base + "com/acme/never/never-parent/1.0/never-parent-1.0.pom (")
                .hasMessageContaining("JK_RESOLVE_TIMEOUT_MS");
        assertThat(Thread.currentThread().isInterrupted())
                .as("the watch's interrupt does not outlive the import")
                .isFalse();
    }

    /**
     * Nothing before the first read can park on a repository, so the window is not running yet:
     * a POM with no parent and no BOM imports under a one-millisecond window, however long Maven
     * takes to build its model.
     */
    @Test
    @Timeout(30)
    void an_import_that_reads_no_pom_is_never_stopped(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        Path pom = project.resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>plain</artifactId>
                  <version>1.0</version>
                </project>
                """, StandardCharsets.UTF_8);
        PomImporter importer = TestImporters.over(tempDir, base).stallWindowMs(1);

        PomImporter.Result result = importer.importFrom(pom);

        assertThat(result.jkBuild().project().name()).isEqualTo("plain");
        assertThat(Thread.currentThread().isInterrupted()).isFalse();
    }
}
