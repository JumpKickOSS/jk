// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.resolve.testing.ResolveProcessCacheGlobal;
import cc.jumpkick.resolver.pubgrub.Term;
import cc.jumpkick.resolver.pubgrub.VersionSet;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.file.Path;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A solve's end cancels its speculative reads ({@link MavenPackageSource#quiesce}), and a read it
 * cancels may be walking a POM another solve is waiting for: the walk of a POM is shared across the
 * process. CI's network job failed a build that way ("resolving gfacts: java.lang.InterruptedException
 * at java.base/java.util.concurrent.CompletableFuture.reportGet", the cancelled read's HTTP send).
 * The other solve reads the POM itself.
 */
class QuiesceSharedWalkTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    private final MavenStub upstream = new MavenStub(http);

    @BeforeEach
    void clear() {
        new ResolveProcessCacheGlobal().restore(null);
        SessionContext.reset();
    }

    @AfterEach
    void reset() {
        SessionContext.reset();
    }

    @Test
    void a_solve_waiting_on_a_walk_another_solve_cancels_reads_the_pom_itself(@TempDir Path tmp) throws Exception {
        upstream.pomOnly("com.foo", "base", "1.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>base</artifactId><version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencies>
                    <dependency><groupId>com.foo</groupId><artifactId>dep</artifactId><version>1.0</version></dependency>
                  </dependencies>
                </project>
                """);
        upstream.pomOnly("com.foo", "lib", "1.0", """
                <project>
                  <parent><groupId>com.foo</groupId><artifactId>base</artifactId><version>1.0</version></parent>
                  <artifactId>lib</artifactId>
                </project>
                """);
        String basePom = MavenStub.path("com.foo", "base", "1.0", ".pom");
        // The first solve's speculative read of lib holds lib's walk at its parent's fetch.
        CountDownLatch atParent = new CountDownLatch(1);
        CountDownLatch serveParent = new CountDownLatch(1);
        http.beforeServe(path -> {
            if (!path.equals(basePom)) return;
            atParent.countDown();
            try {
                serveParent.await(20, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        });
        Cas cas = new Cas(tmp.resolve("cache"));
        MavenRepo repo = new MavenRepo("local", http.base(), new Http(), cas, RepoCredential.ANONYMOUS, false);
        MavenPackageSource first = new MavenPackageSource(repo, new EffectivePomBuilder(repo));
        MavenPackageSource second = new MavenPackageSource(repo, new EffectivePomBuilder(repo));
        first.prefetchRoots(List.of(Term.positive("com.foo:lib:jar:", VersionSet.exact("1.0"))));
        assertThat(atParent.await(20, TimeUnit.SECONDS))
                .as("the speculative walk is in flight")
                .isTrue();

        CompletableFuture<List<Term>> edges = new CompletableFuture<>();
        Thread solver = Thread.ofPlatform().start(() -> {
            try {
                edges.complete(second.dependencies("com.foo:lib:jar:", "1.0"));
            } catch (Throwable t) {
                edges.completeExceptionally(t);
            }
        });
        try {
            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(20);
            while (!EffectivePomBuilder.joining(solver) && System.nanoTime() < deadline) Thread.sleep(5);
            assertThat(EffectivePomBuilder.joining(solver))
                    .as("the second solve waits on the first's walk")
                    .isTrue();
            // The first solve ends: its speculative reads are cancelled.
            first.quiesce();
            serveParent.countDown();
            assertThat(edges.get(20, TimeUnit.SECONDS)).extracting(Term::pkg).containsExactly("com.foo:dep:jar:");
        } finally {
            serveParent.countDown();
            solver.join(20_000);
            // The second solve ends too, as PubGrubResolver ends every solve: its read of dep, queued
            // by the edges it returned, otherwise outlives the method and creates its download temp
            // in the store while @TempDir deletes it (CI: "Failed to close extension context", the
            // read's two warnings about the stopped stub printed).
            second.quiesce();
        }
    }
}
