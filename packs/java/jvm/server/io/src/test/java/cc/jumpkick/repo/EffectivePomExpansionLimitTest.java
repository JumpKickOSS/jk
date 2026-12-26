// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.testing.LoopbackHttp;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executor;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * BOM imports expand side by side under a process-wide count of permits: past it the thread that
 * asked expands them itself, and a permit comes back however its expansion ended.
 */
class EffectivePomExpansionLimitTest {

    private static final Coordinate CHILD = Coordinate.of("org.example", "child", "1.0");

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    private final AtomicInteger threads = new AtomicInteger();
    private final Executor counting = task -> {
        threads.incrementAndGet();
        JkThreads.platform().execute(task);
    };

    private int free;

    @BeforeEach
    void start() {
        EffectivePomBuilder.clearProcessCache();
        free = EffectivePomBuilder.EXPANSIONS.availablePermits();
        StringBuilder imports = new StringBuilder();
        for (String bom : new String[] {"bom-a", "bom-b", "bom-c"}) {
            imports.append(managed(bom, "<type>pom</type><scope>import</scope>"));
            serve(bom, managed("from-" + bom, ""));
        }
        serve("child", imports.toString());
    }

    @AfterEach
    void every_permit_is_back() {
        assertThat(EffectivePomBuilder.EXPANSIONS.availablePermits()).isEqualTo(free);
    }

    /** The caller's cancel is its imports' too: none is still reading or writing once the call has ended. */
    @Test
    void a_cancelled_build_ends_its_expansions_before_it_returns(@TempDir Path dir) throws Exception {
        AtomicInteger running = new AtomicInteger();
        AtomicInteger interrupted = new AtomicInteger();
        CountDownLatch started = new CountDownLatch(3);
        Executor slow = task -> JkThreads.platform().execute(() -> {
            running.incrementAndGet();
            started.countDown();
            try {
                Thread.sleep(300); // past the caller's interrupt, before the walk begins
            } catch (InterruptedException e) {
                throw new IllegalStateException(e);
            }
            task.run();
            if (Thread.interrupted()) interrupted.incrementAndGet();
            running.decrementAndGet();
        });
        AtomicReference<Throwable> thrown = new AtomicReference<>();
        AtomicInteger left = new AtomicInteger(-1);
        Thread caller = Thread.ofPlatform().start(() -> {
            try {
                builder(dir, slow).build(CHILD);
            } catch (Exception e) {
                thrown.set(e);
            }
            left.set(EffectivePomBuilder.EXPANSIONS.availablePermits());
        });
        started.await();
        caller.interrupt();
        caller.join();

        assertThat(thrown.get()).isInstanceOf(InterruptedException.class);
        assertThat(left).as("every expansion had ended").hasValue(free);
        assertThat(http.requested())
                .as("no import was read for a cancelled build")
                .doesNotContain(path("bom-a"), path("bom-b"), path("bom-c"));
        assertThat(interrupted)
                .as("a pool's thread is given back uninterrupted")
                .hasValue(0);
    }

    @Test
    void imports_expand_on_threads_of_their_own_while_permits_last(@TempDir Path dir) throws Exception {
        assertAllThreeManaged(builder(dir, counting).build(CHILD));
        assertThat(threads).hasValue(3);
    }

    @Test
    void imports_past_the_permits_are_expanded_by_the_caller(@TempDir Path dir) throws Exception {
        EffectivePomBuilder.EXPANSIONS.acquire(free - 1);
        try {
            // The permit comes back only once the caller has asked for the other two and waits.
            Thread caller = Thread.currentThread();
            Executor held = task -> {
                threads.incrementAndGet();
                JkThreads.platform().execute(() -> {
                    while (!EffectivePomBuilder.joining(caller)) Thread.onSpinWait();
                    task.run();
                });
            };
            assertAllThreeManaged(builder(dir, held).build(CHILD));
            assertThat(threads).as("one permit, one thread").hasValue(1);
            EffectivePomBuilder.clearProcessCache();
            threads.set(0);
            EffectivePomBuilder.EXPANSIONS.acquire();
            try {
                assertAllThreeManaged(builder(dir.resolve("none"), counting).build(CHILD));
                assertThat(threads).as("no permit, no thread").hasValue(0);
            } finally {
                EffectivePomBuilder.EXPANSIONS.release();
            }
        } finally {
            EffectivePomBuilder.EXPANSIONS.release(free - 1);
        }
    }

    @Test
    void a_failed_expansion_gives_its_permit_back(@TempDir Path dir) {
        http.served().remove(path("bom-b"));

        assertThatThrownBy(() -> builder(dir, counting).build(CHILD)).hasMessageContaining("bom-b");
    }

    @Test
    void an_expansion_no_thread_could_be_started_for_gives_its_permit_back_and_ends_the_others(@TempDir Path dir) {
        CompletableFuture<Void> first = new CompletableFuture<>();
        Executor onlyOne = task -> {
            if (threads.getAndIncrement() > 0) {
                first.complete(null);
                throw new OutOfMemoryError("unable to create native thread");
            }
            JkThreads.platform().execute(() -> {
                first.join();
                task.run();
            });
        };

        assertThatThrownBy(() -> builder(dir, onlyOne).build(CHILD)).isInstanceOf(OutOfMemoryError.class);
        assertThat(http.requested())
                .as("the first import was walked before the call ended")
                .contains(path("bom-a"));
    }

    private static void assertAllThreeManaged(EffectivePom pom) {
        assertThat(pom.managedDependencies())
                .extracting(Pom.Dep::module)
                .contains("org.example:from-bom-a", "org.example:from-bom-b", "org.example:from-bom-c");
    }

    private EffectivePomBuilder builder(Path dir, Executor expansions) {
        MavenRepo repo = new MavenRepo("local", http.base(), new Http(), new Cas(dir.resolve("cache")));
        return new EffectivePomBuilder(RepoGroup.of(repo), expansions);
    }

    private static String managed(String artifact, String rest) {
        return "<dependency><groupId>org.example</groupId><artifactId>" + artifact
                + "</artifactId><version>1.0</version>" + rest + "</dependency>";
    }

    private void serve(String artifact, String managed) {
        String pom = "<project><groupId>org.example</groupId><artifactId>" + artifact
                + "</artifactId><version>1.0</version><packaging>pom</packaging>"
                + "<dependencyManagement><dependencies>" + managed + "</dependencies></dependencyManagement></project>";
        http.served().put(path(artifact), pom.getBytes(StandardCharsets.UTF_8));
    }

    private static String path(String artifact) {
        return "/org/example/" + artifact + "/1.0/" + artifact + "-1.0.pom";
    }
}
