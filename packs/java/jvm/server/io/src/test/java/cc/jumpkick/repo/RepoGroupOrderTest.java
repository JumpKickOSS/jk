// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.List;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * Maven's repository order with the requests a resolve may skip: the first repository in declared
 * order that has a file wins, however slowly it answers, and a repository the answer cannot come
 * from is not asked (a later holder's copy on this machine, a specialist's catalog once the
 * eligible repositories listed the version).
 */
class RepoGroupOrderTest {

    private static final Coordinate LIB = Coordinate.of("com.foo", "lib", "1.0");
    private static final String LIB_POM = MavenStub.path("com.foo", "lib", "1.0", ".pom");
    private static final String LIB_JAR = MavenStub.path("com.foo", "lib", "1.0", ".jar");
    private static final String LIB_META = MavenStub.metadataPath("com.foo", "lib");

    @RegisterExtension
    final LoopbackHttp early = new LoopbackHttp();

    @RegisterExtension
    final LoopbackHttp late = new LoopbackHttp();

    @BeforeEach
    void clear() {
        RepoGroup.clearProcessFetchCache();
        RepoGroup.clearProcessVersionsCache();
    }

    @Test
    void an_earlier_repository_that_answers_slowly_but_has_the_file_wins(@TempDir Path tmp) throws Exception {
        String earlyPom = pom("early");
        new MavenStub(early).pomOnly("com.foo", "lib", "1.0", earlyPom);
        new MavenStub(early).bytes(LIB_JAR, "early-jar".getBytes(StandardCharsets.UTF_8));
        new MavenStub(late).pomOnly("com.foo", "lib", "1.0", pom("late"));
        new MavenStub(late).bytes(LIB_JAR, "late-jar".getBytes(StandardCharsets.UTF_8));
        // The earlier repository answers well after the later one has.
        early.beforeServe(path -> sleep(400));
        Cas cas = new Cas(tmp.resolve("cas"));
        RepoGroup group = new RepoGroup(List.of(
                new MavenRepo("early", early.base(), new Http(), cas),
                new MavenRepo("late", late.base(), new Http(), cas)));

        Optional<RepoGroup.RepoFetched> pom = group.tryFetchPom(LIB);
        Optional<RepoGroup.RepoFetched> jar = group.tryFetchArtifact(LIB, () -> false);

        assertThat(pom).isPresent();
        assertThat(pom.get().repo().name()).isEqualTo("early");
        assertThat(pom.get().fetched().cachePath()).content().contains("early");
        assertThat(jar).isPresent();
        assertThat(jar.get().repo().name()).isEqualTo("early");
        assertThat(jar.get().fetched().cachePath()).content().isEqualTo("early-jar");
    }

    @Test
    void a_warm_artifact_is_the_pom_holders_copy_and_the_repositories_ahead_are_not_asked(@TempDir Path tmp)
            throws Exception {
        // A POM's snapshot repository declared ahead of Central (spock-example's) has none of the
        // files; the later repository holds them.
        new MavenStub(late).pomOnly("com.foo", "lib", "1.0", pom("late"));
        new MavenStub(late).bytes(LIB_JAR, UUID.randomUUID().toString().getBytes(StandardCharsets.UTF_8));
        Cas cas = new Cas(tmp.resolve("cas"));
        RepoGroup cold = new RepoGroup(List.of(
                new MavenRepo("early", early.base(), new Http(), cas),
                new MavenRepo("late", late.base(), new Http(), cas)));
        assertThat(cold.tryFetchPom(LIB)).get().extracting(f -> f.repo().name()).isEqualTo("late");
        assertThat(cold.tryFetchArtifact(LIB, () -> false))
                .get()
                .extracting(f -> f.repo().name())
                .isEqualTo("late");
        assertThat(early.requestsFor(LIB_JAR))
                .as("cold: the POM's holder is asked for the jar first and answers")
                .isZero();

        // The next resolve (a new process's memos) finds both files on this machine.
        RepoGroup.clearProcessFetchCache();
        early.clearRequests();
        late.clearRequests();
        RepoGroup warm = new RepoGroup(List.of(
                new MavenRepo("early", early.base(), new Http(), cas),
                new MavenRepo("late", late.base(), new Http(), cas)));
        assertThat(warm.tryFetchPom(LIB)).get().extracting(f -> f.repo().name()).isEqualTo("late");
        Optional<RepoGroup.RepoFetched> jar = warm.tryFetchArtifact(LIB, () -> false);

        assertThat(jar).get().extracting(f -> f.repo().name()).isEqualTo("late");
        assertThat(early.requestsFor(LIB_JAR))
                .as("warm: the holder's copy settles the jar, as its answer did cold")
                .isZero();
        assertThat(late.requestsFor(LIB_JAR)).isZero();
    }

    @Test
    void a_specialists_catalog_is_read_only_when_the_eligible_repositories_left_a_wanted_version_unlisted(
            @TempDir Path tmp) throws Exception {
        // late is a bound specialist (jk's shelf, Google's Maven): it claims another namespace, so it
        // is a last resort for com.foo.
        new MavenStub(early).metadata("com.foo", "lib", "1.0");
        new MavenStub(late).metadata("com.foo", "lib", "1.0", "2.0");
        Cas cas = new Cas(tmp.resolve("cas"));
        RepoGroup group = new RepoGroup(
                List.of(
                        new MavenRepo("early", early.base(), new Http(), cas),
                        new MavenRepo("late", late.base(), new Http(), cas)),
                List.of(List.of(), List.of("com.google.*")));

        assertThat(group.availableVersions(LIB, Set.of("1.0"), false)).containsExactly("1.0");
        assertThat(late.requestsFor(LIB_META))
                .as("the eligible repository listed the version: the specialist is not asked")
                .isZero();

        RepoGroup.clearProcessVersionsCache();
        assertThat(group.availableVersions(LIB, Set.of("2.0"), false)).containsExactly("1.0", "2.0");
        assertThat(late.requestsFor(LIB_META))
                .as("a wanted version no eligible catalog lists: the specialist is asked")
                .isEqualTo(1);
    }

    private static String pom(String marker) {
        return MavenStub.emptyPom("com.foo", "lib", "1.0")
                .replace("</project>", "<description>" + marker + " " + UUID.randomUUID() + "</description></project>");
    }

    private static void sleep(long ms) {
        try {
            Thread.sleep(ms);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }
}
