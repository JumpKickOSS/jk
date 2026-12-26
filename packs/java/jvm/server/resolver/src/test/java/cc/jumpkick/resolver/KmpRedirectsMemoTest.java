// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.repo.GradleModuleMetadata;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.Await;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.time.Duration;
import java.time.Instant;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The process selection memo single-flights through futures — the network lookup runs
 * outside the map, one lookup serves concurrent callers, and a slow key never blocks an
 * unrelated one.
 */
class KmpRedirectsMemoTest {

    private HttpServer server;
    private ExecutorService serverPool;
    private URI base;
    private final Map<String, byte[]> served = new ConcurrentHashMap<>();
    private final Map<String, AtomicInteger> hits = new ConcurrentHashMap<>();
    /** Paths whose response is held until {@link #release} opens. */
    private volatile @Nullable String heldPathPrefix;
    /** A path that answers 503 while set. */
    private volatile @Nullable String failingPath;

    private final CountDownLatch heldArrived = new CountDownLatch(1);
    private final CountDownLatch release = new CountDownLatch(1);

    @BeforeEach
    void start() throws IOException {
        KmpRedirects.clearProcessCache();
        GradleModuleMetadata.clearParseCache();
        RepoGroup.clearProcessFetchCache();
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        serverPool = Executors.newCachedThreadPool();
        server.setExecutor(serverPool);
        server.createContext("/", exchange -> {
            String path = exchange.getRequestURI().getPath();
            hits.computeIfAbsent(path, k -> new AtomicInteger()).incrementAndGet();
            String held = heldPathPrefix;
            if (held != null && path.startsWith(held)) {
                heldArrived.countDown();
                try {
                    // Bounded so a failed test cannot wedge a server thread; @AfterEach releases it.
                    release.await(30, TimeUnit.SECONDS);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                }
            }
            byte[] body = served.get(path);
            if (path.equals(failingPath)) {
                exchange.sendResponseHeaders(503, -1);
            } else if (body == null) {
                exchange.sendResponseHeaders(404, -1);
            } else {
                exchange.sendResponseHeaders(200, body.length);
                exchange.getResponseBody().write(body);
            }
            exchange.close();
        });
        server.start();
        base = URI.create("http://127.0.0.1:" + server.getAddress().getPort());
    }

    @AfterEach
    void stop() {
        release.countDown();
        server.stop(0);
        serverPool.shutdownNow();
    }

    @Test
    void concurrent_callers_share_one_lookup_and_the_memo_survives_instances(@TempDir Path tmp) throws Exception {
        registerKmpRoot("com.example.kmpdemo", "widget", "1.0.0");
        RepoGroup repos = repoGroup(tmp);

        // Hold the root POM response so the first caller is mid-lookup when the second arrives.
        heldPathPrefix = "/com/example/kmpdemo/widget/1.0.0/widget-1.0.0.pom";

        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            // Two separate instances: the shared layer is the process memo, not the local cache.
            Future<Optional<KmpRedirects.Selection>> first = pool.submit(() ->
                    new KmpRedirects(repos, "standard-jvm", 25).selectionFor("com.example.kmpdemo:widget", "1.0.0"));
            assertThat(heldArrived.await(10, TimeUnit.SECONDS)).isTrue();
            CountDownLatch secondStarted = new CountDownLatch(1);
            AtomicReference<Thread> secondThread = new AtomicReference<>();
            Future<Optional<KmpRedirects.Selection>> second = pool.submit(() -> {
                secondThread.set(Thread.currentThread());
                secondStarted.countDown();
                return new KmpRedirects(repos, "standard-jvm", 25).selectionFor("com.example.kmpdemo:widget", "1.0.0");
            });
            assertThat(secondStarted.await(10, TimeUnit.SECONDS)).isTrue();
            // "Started" is not "parked on the in-flight future", and the gap between them was
            // covered by a bare Thread.sleep(50) — a guess about this machine, and no assertion
            // . Parking is not directly observable, but being off the CPU is: wait for the
            // second caller's thread to leave RUNNABLE before releasing the first one.
            Await.until(Duration.ofSeconds(30), () -> secondThread.get().getState() != Thread.State.RUNNABLE);
            assertThat(secondThread.get().getState())
                    .as("the second caller must be parked on the in-flight lookup, not running")
                    .isNotEqualTo(Thread.State.RUNNABLE);
            release.countDown();

            Optional<KmpRedirects.Selection> a = first.get(10, TimeUnit.SECONDS);
            Optional<KmpRedirects.Selection> b = second.get(10, TimeUnit.SECONDS);
            assertThat(a).isPresent();
            assertThat(b).isPresent();
            assertThat(b.get().target().module()).isEqualTo("widget-jvm");
            assertThat(hits.get("/com/example/kmpdemo/widget/1.0.0/widget-1.0.0.pom"))
                    .as("one lookup serves every caller")
                    .hasValue(1);
            assertThat(hits.get("/com/example/kmpdemo/widget/1.0.0/widget-1.0.0.module"))
                    .hasValue(1);

            // A third, fresh instance after completion answers from the memo — zero new requests.
            int pomHits = requireNonNull(hits.get("/com/example/kmpdemo/widget/1.0.0/widget-1.0.0.pom"))
                    .get();
            assertThat(new KmpRedirects(repos, "standard-jvm", 25).selectionFor("com.example.kmpdemo:widget", "1.0.0"))
                    .isPresent();
            assertThat(hits.get("/com/example/kmpdemo/widget/1.0.0/widget-1.0.0.pom"))
                    .hasValue(pomHits);
        } finally {
            release.countDown();
            pool.shutdownNow();
        }
    }

    @Test
    void a_slow_key_does_not_block_an_unrelated_key(@TempDir Path tmp) throws Exception {
        registerKmpRoot("com.example.slow", "molasses", "1.0.0");
        registerKmpRoot("com.example.fast", "zippy", "1.0.0");
        RepoGroup repos = repoGroup(tmp);
        KmpRedirects kmp = new KmpRedirects(repos, "standard-jvm", 25);

        heldPathPrefix = "/com/example/slow/molasses/1.0.0/molasses-1.0.0.pom";
        ExecutorService pool = Executors.newFixedThreadPool(1);
        try {
            Future<Optional<KmpRedirects.Selection>> slow =
                    pool.submit(() -> kmp.selectionFor("com.example.slow:molasses", "1.0.0"));
            assertThat(heldArrived.await(10, TimeUnit.SECONDS)).isTrue();

            // While the slow lookup is parked on the network, an unrelated key must complete —
            // with computeIfAbsent this could serialize on a shared bin lock.
            Optional<KmpRedirects.Selection> fast = kmp.selectionFor("com.example.fast:zippy", "1.0.0");
            assertThat(fast).isPresent();
            assertThat(slow.isDone()).as("slow lookup still in flight").isFalse();

            release.countDown();
            assertThat(slow.get(10, TimeUnit.SECONDS)).isPresent();
        } finally {
            release.countDown();
            pool.shutdownNow();
        }
    }

    @Test
    void a_failed_module_fetch_is_not_memoized_as_no_module_metadata(@TempDir Path tmp) throws Exception {
        registerKmpRoot("com.example.flaky", "widget", "1.0.0");
        Cas cas = new Cas(tmp.resolve("cas"));
        RepoGroup repos =
                RepoGroup.of(new MavenRepo("test", base, Http.failFast(), cas, RepoCredential.ANONYMOUS, false));
        failingPath = "/com/example/flaky/widget/1.0.0/widget-1.0.0.module";

        assertThatThrownBy(() ->
                        new KmpRedirects(repos, "standard-jvm", 25).selectionFor("com.example.flaky:widget", "1.0.0"))
                .as("the plain-Maven view would lock another module")
                .hasMessageContaining("503");

        failingPath = null;
        assertThat(new KmpRedirects(repos, "standard-jvm", 25).selectionFor("com.example.flaky:widget", "1.0.0"))
                .as("and is asked again, not remembered as no module metadata")
                .isPresent();
    }

    @Test
    void an_update_keeps_a_published_releases_memo(@TempDir Path tmp) throws Exception {
        registerKmpRoot("com.example.forced", "widget", "1.0.0");
        RepoGroup repos = repoGroup(tmp);

        new KmpRedirects(repos, "standard-jvm", 25).selectionFor("com.example.forced:widget", "1.0.0");
        MavenMetadataCache.withRevalidation(Instant.now(), () -> null);
        GradleMarkerAnswers.drop();
        assertThat(KmpRedirects.dropProcessMemo())
                .as("a release's module metadata does not move")
                .isPositive();
    }

    // --- fixtures ----------------------------------------------------------

    @Test
    void the_memo_answers_each_java_level_with_its_own_variant(@TempDir Path tmp) throws Exception {
        String dir = "/com/example/perjvm/widget/1.0.0/";
        publish(dir + "widget-1.0.0.pom", """
                <?xml version="1.0"?>
                <!-- do_not_remove: published-with-gradle-metadata -->
                <project><groupId>com.example.perjvm</groupId><artifactId>widget</artifactId>
                <version>1.0.0</version></project>
                """.getBytes(StandardCharsets.UTF_8));
        publish(dir + "widget-1.0.0.module", """
                { "formatVersion": "1.1", "variants": [ {
                    "name": "jdk21RuntimeElements",
                    "attributes": { "org.gradle.usage": "java-runtime", "org.gradle.jvm.version": 21 },
                    "available-at": { "group": "com.example.perjvm", "module": "widget-jdk21", "version": "1.0.0" }
                  }, {
                    "name": "jdk11RuntimeElements",
                    "attributes": { "org.gradle.usage": "java-runtime", "org.gradle.jvm.version": 11 },
                    "available-at": { "group": "com.example.perjvm", "module": "widget-jdk11", "version": "1.0.0" }
                } ] }
                """.getBytes(StandardCharsets.UTF_8));
        RepoGroup repos = repoGroup(tmp);

        assertThat(new KmpRedirects(repos, "standard-jvm", 25).selectionFor("com.example.perjvm:widget", "1.0.0"))
                .map(s -> s.target().module())
                .hasValue("widget-jdk21");
        assertThat(new KmpRedirects(repos, "standard-jvm", 17).selectionFor("com.example.perjvm:widget", "1.0.0"))
                .map(s -> s.target().module())
                .hasValue("widget-jdk11");
    }

    private RepoGroup repoGroup(Path tmp) {
        Cas cas = new Cas(tmp.resolve("cas"));
        // No ~/.m2 adoption: these tests count requests, so every byte must come over the wire.
        return RepoGroup.of(new MavenRepo("test", base, new Http(), cas, RepoCredential.ANONYMOUS, false));
    }

    private void registerKmpRoot(String group, String artifact, String version) {
        String dir = "/" + group.replace('.', '/') + "/" + artifact + "/" + version + "/";
        String pom = """
                <?xml version="1.0"?>
                <!-- do_not_remove: published-with-gradle-metadata -->
                <project>
                  <groupId>%s</groupId>
                  <artifactId>%s</artifactId>
                  <version>%s</version>
                </project>
                """.formatted(group, artifact, version);
        String module =
                """
                {
                  "formatVersion": "1.1",
                  "component": { "group": "%s", "module": "%s", "version": "%s" },
                  "variants": [
                    {
                      "name": "jvmRuntimeElements",
                      "attributes": {
                        "org.gradle.usage": "java-runtime",
                        "org.gradle.category": "library",
                        "org.gradle.jvm.environment": "standard-jvm"
                      },
                      "available-at": {
                        "url": "../../%s-jvm/%s/%s-jvm-%s.module",
                        "group": "%s",
                        "module": "%s-jvm",
                        "version": "%s"
                      }
                    }
                  ]
                }
                """.formatted(group, artifact, version, artifact, version, artifact, version, group, artifact, version);
        publish(dir + artifact + "-" + version + ".pom", pom.getBytes(StandardCharsets.UTF_8));
        publish(dir + artifact + "-" + version + ".module", module.getBytes(StandardCharsets.UTF_8));
    }

    /** A file and the {@code .sha1} beside it, as a repository publishes them. */
    private void publish(String path, byte[] body) {
        served.put(path, body);
        served.put(path + ".sha1", Hashing.hashHex("SHA-1", body).getBytes(StandardCharsets.UTF_8));
    }
}
