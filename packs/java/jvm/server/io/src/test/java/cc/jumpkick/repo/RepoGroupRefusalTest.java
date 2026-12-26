// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.testing.MavenStub;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A repository that refuses a request (a rate limit's HTTP 429, a 5xx, as the transport through
 * jkd reports them: {@code <url>: HTTP <status>}) is that repository's problem, not an answer about
 * the coordinate: the next repository that may serve it is asked. When none serves it, the failure
 * names every repository asked and what each said.
 */
class RepoGroupRefusalTest {

    private static final Coordinate LIB = Coordinate.of("com.example", "lib", "1.0");

    /** A remote at {@code base} whose every request fails with {@code status}, counting them in {@code asked}. */
    private static MavenRepo refusing(String name, String base, int status, Cas cas, AtomicInteger asked) {
        URI url = URI.create(base);
        RepoTransport refuses = new RepoTransport() {
            @Override
            public Optional<byte[]> fetch(URI uri, RepoCredential credential) throws IOException {
                asked.incrementAndGet();
                throw new IOException(uri + ": HTTP " + status);
            }

            @Override
            public Optional<Body> fetchBody(URI uri, RepoCredential credential) throws IOException {
                asked.incrementAndGet();
                throw new IOException(uri + ": HTTP " + status);
            }

            @Override
            public int put(URI uri, byte[] body, String contentType, RepoCredential credential) {
                throw new UnsupportedOperationException("read-only");
            }

            @Override
            public int putFile(URI uri, Path file, String contentType, RepoCredential credential) {
                throw new UnsupportedOperationException("read-only");
            }
        };
        return MavenRepo.overTransport(name, url, refuses, cas, RepoCredential.ANONYMOUS, null, true, false, false);
    }

    private static MavenRepo serving(Path dir, Cas cas) throws IOException {
        Path pom = dir.resolve("com/example/lib/1.0/lib-1.0.pom");
        Files.createDirectories(pom.getParent());
        Files.writeString(
                pom,
                "<project><groupId>com.example</groupId><artifactId>lib</artifactId><version>1.0</version></project>");
        Files.writeString(
                dir.resolve("com/example/lib/maven-metadata.xml"),
                "<metadata><groupId>com.example</groupId><artifactId>lib</artifactId>"
                        + "<versioning><versions><version>1.0</version></versions></versioning></metadata>");
        return new MavenRepo("backup", dir.toUri(), new Http(), cas);
    }

    @BeforeEach
    @AfterEach
    void clear() {
        RepoGroup.clearProcessVersionsCache();
        RepoGroup.clearProcessFetchCache();
        RunNotices.clear();
    }

    @Test
    void a_rate_limited_repository_is_passed_for_the_next_that_serves_the_coordinate(@TempDir Path tmp)
            throws Exception {
        Cas cas = new Cas(tmp.resolve("cas"));
        AtomicInteger asked = new AtomicInteger();
        RepoGroup group = new RepoGroup(List.of(
                refusing("central", "https://central.example/maven2/", 429, cas, asked),
                serving(tmp.resolve("backup"), cas)));

        assertThat(group.availableVersions(Coordinate.of("com.example", "lib", "0")))
                .containsExactly("1.0");
        assertThat(group.tryFetchPom(LIB))
                .isPresent()
                .get()
                .extracting(f -> f.repo().name())
                .isEqualTo("backup");
        assertThat(asked.get())
                .as("the rate-limited repository was asked first")
                .isPositive();
    }

    @Test
    void when_every_repository_refuses_the_failure_names_each_and_what_it_said(@TempDir Path tmp) {
        Cas cas = new Cas(tmp.resolve("cas"));
        AtomicInteger asked = new AtomicInteger();
        RepoGroup group = new RepoGroup(List.of(
                refusing("central", "https://central.example/maven2/", 429, cas, asked),
                refusing("backup", "https://backup.example/maven2/", 503, cas, asked)));

        assertThatThrownBy(() -> group.tryFetchPom(LIB))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("no repository served com.example:lib")
                .hasMessageContaining("central: https://central.example/maven2/com/example/lib/1.0/lib-1.0.pom")
                .hasMessageContaining("HTTP 429")
                .hasMessageContaining("backup: https://backup.example/maven2/com/example/lib/1.0/lib-1.0.pom")
                .hasMessageContaining("HTTP 503");
        assertThatThrownBy(() -> group.availableVersions(Coordinate.of("com.example", "lib", "0")))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("no repository served com.example:lib's versions")
                .hasMessageContaining("central: ")
                .hasMessageContaining("backup: ");
    }

    @Test
    void a_refusal_beside_a_miss_names_both(@TempDir Path tmp) throws Exception {
        Cas cas = new Cas(tmp.resolve("cas"));
        Path empty = tmp.resolve("empty");
        Files.createDirectories(empty);
        RepoGroup group = new RepoGroup(List.of(
                refusing("central", "https://central.example/maven2/", 429, cas, new AtomicInteger()),
                new MavenRepo("backup", empty.toUri(), new Http(), cas)));

        assertThatThrownBy(() -> group.availableVersions(Coordinate.of("com.example", "lib", "0")))
                .hasMessageContaining(
                        "central: https://central.example/maven2/com/example/lib/maven-metadata.xml: HTTP 429")
                .hasMessageContaining("backup: not found");
    }

    @Test
    void a_lone_repository_failure_is_its_own(@TempDir Path tmp) {
        Cas cas = new Cas(tmp.resolve("cas"));
        RepoGroup group = new RepoGroup(
                List.of(refusing("central", "https://central.example/maven2/", 429, cas, new AtomicInteger())));

        assertThatThrownBy(() -> group.tryFetchPom(LIB))
                .hasMessageNotContaining("no repository served")
                .hasMessageContaining("HTTP 429");
    }

    /** The first repository's file has no checksum: another repository's file of that name is not its answer. */
    @Test
    void a_file_refused_for_its_checksum_is_not_taken_from_the_next_repository(@TempDir Path tmp) throws Exception {
        RemoteStub first = new RemoteStub("nochecksum.example.test");
        first.served.put(MavenStub.path("com.example", "lib", "1.0", ".pom"), "<project/>".getBytes(UTF_8));
        RemoteStub second = new RemoteStub("vouched.example.test");
        new MavenStub(second.served)
                .pomOnly("com.example", "lib", "1.0", MavenStub.emptyPom("com.example", "lib", "1.0"));
        RepoGroup group = new RepoGroup(List.of(first.repo(tmp, "first"), second.repo(tmp, "second")));

        assertThatThrownBy(() -> group.tryFetchPom(LIB))
                .isInstanceOf(MavenRepo.MissingChecksumException.class)
                .hasMessageContaining("no checksum for com.example:lib:1.0 from first");
    }
}
