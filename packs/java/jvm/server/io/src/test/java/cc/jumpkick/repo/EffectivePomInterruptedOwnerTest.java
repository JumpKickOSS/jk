// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.testing.LoopbackHttp;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

class EffectivePomInterruptedOwnerTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    @BeforeEach
    void start() {
        EffectivePomBuilder.clearProcessCache();
    }

    /**
     * The walk of a POM is shared process-wide: a thread asking for a POM another is walking waits
     * for that walk. The owner may be interrupted for reasons of its own — a solve's speculative
     * reads are cancelled when it ends, another request is cancelled — and that interrupt is not the
     * joiner's: CI's network job failed a build with "resolving gfacts: java.lang.InterruptedException
     * at java.base/java.util.concurrent.CompletableFuture.reportGet", the owner's exception rethrown
     * on the joiner. The joiner walks the POM itself.
     */
    @Test
    void a_joiner_walks_itself_when_the_walk_it_joined_is_interrupted(@TempDir Path tempDir) throws Exception {
        registerPom("parent", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                </project>
                """);
        registerPom("child", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>child</artifactId>
                </project>
                """);
        // The owner fetches the child, claims its walk, and is held at the parent's fetch.
        CountDownLatch ownerAtParent = new CountDownLatch(1);
        CountDownLatch serveParent = new CountDownLatch(1);
        http.beforeServe(path -> {
            if (!path.contains("/parent/")) return;
            ownerAtParent.countDown();
            try {
                serveParent.await(20, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        });
        Cas cas = new Cas(tempDir.resolve("cache"));
        MavenRepo repo = new MavenRepo("local", http.base(), new Http(), cas);
        Coordinate child = Coordinate.of("org.example", "child", "1.0");
        CompletableFuture<EffectivePom> owned = new CompletableFuture<>();
        CompletableFuture<EffectivePom> joined = new CompletableFuture<>();
        Thread owner = Thread.ofPlatform().start(() -> walk(new EffectivePomBuilder(repo), child, owned));
        try {
            assertThat(ownerAtParent.await(20, TimeUnit.SECONDS)).isTrue();
            Thread joiner = Thread.ofPlatform().start(() -> walk(new EffectivePomBuilder(repo), child, joined));
            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(20);
            while (!EffectivePomBuilder.joining(joiner) && System.nanoTime() < deadline) Thread.sleep(5);
            assertThat(EffectivePomBuilder.joining(joiner))
                    .as("the second walker joined the first's walk")
                    .isTrue();
            owner.interrupt();
            assertThatThrownBy(() -> owned.get(20, TimeUnit.SECONDS))
                    .hasRootCauseInstanceOf(InterruptedException.class);
            serveParent.countDown();
            EffectivePom pom = joined.get(20, TimeUnit.SECONDS);
            assertThat(pom.groupId()).isEqualTo("org.example");
            assertThat(pom.version()).isEqualTo("1.0");
        } finally {
            serveParent.countDown();
            owner.join(20_000);
        }
    }

    private static void walk(EffectivePomBuilder builder, Coordinate coord, CompletableFuture<EffectivePom> out) {
        try {
            out.complete(builder.build(coord));
        } catch (Throwable t) {
            out.completeExceptionally(t);
        }
    }

    private void registerPom(String artifact, String body) {
        http.served()
                .put(
                        "/org/example/" + artifact + "/1.0/" + artifact + "-1.0.pom",
                        body.getBytes(StandardCharsets.UTF_8));
    }
}
