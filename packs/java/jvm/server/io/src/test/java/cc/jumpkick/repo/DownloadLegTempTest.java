// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.StaleScratch;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.testing.MavenStub;
import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Instant;
import java.util.List;
import java.util.Optional;
import java.util.stream.Stream;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A download that fails, however it fails, leaves no temp behind in the store. */
class DownloadLegTempTest {

    private static final Coordinate LIB = Coordinate.of("com.example", "lib", "1.0");
    private static final String JAR = MavenStub.path("com.example", "lib", "1.0", ".jar");

    private final RemoteStub remote = new RemoteStub("temp.example.test");

    @BeforeEach
    void seed() {
        RepoGroup.clearProcessFetchCache();
        SessionContext.reset();
        new MavenStub(remote.served).leaf("com.example", "lib", "1.0");
    }

    @Test
    void a_transport_that_throws_a_runtime_exception_leaves_no_temp(@TempDir Path tmp) throws Exception {
        MavenRepo repo = over(failingJarBody(), tmp);

        assertThatThrownBy(() -> repo.fetchArtifact(LIB, null, () -> false)).hasMessageContaining("transport broke");
        assertThat(temps(tmp)).isEmpty();
    }

    @Test
    void a_version_list_read_through_the_transport_leaves_no_temp(@TempDir Path tmp) throws Exception {
        MavenRepo repo = over(remote, tmp);

        assertThat(repo.availableVersions(LIB)).contains("1.0");

        assertThat(temps(tmp)).isEmpty();
    }

    @Test
    void a_version_list_the_server_lacks_leaves_no_temp(@TempDir Path tmp) throws Exception {
        MavenRepo repo = over(remote, tmp);

        assertThat(repo.availableVersions(Coordinate.of("com.example", "absent", "1.0")))
                .isEmpty();

        assertThat(temps(tmp)).isEmpty();
    }

    @Test
    void a_download_sweeps_the_temps_a_killed_process_left_and_no_live_one(@TempDir Path tmp) throws Exception {
        MavenRepo repo = over(remote, tmp);
        Path shard = Files.createDirectories(repo.storeDir());
        Path orphan = Files.writeString(shard.resolve(".put-1.tmp"), "half a jar");
        Files.setLastModifiedTime(
                orphan, FileTime.from(Instant.now().minus(StaleScratch.AGE).minusSeconds(60)));
        Path live = Files.writeString(shard.resolve(".put-2.tmp"), "another process's download");

        repo.fetchArtifact(LIB, null, () -> false);

        assertThat(temps(tmp)).containsExactly(live);
    }

    private static MavenRepo over(RepoTransport transport, Path tmp) {
        return MavenRepo.overTransport(
                "temps",
                URI.create("https://temp.example.test/"),
                transport,
                new Cas(tmp.resolve("cas")),
                RepoCredential.ANONYMOUS,
                null,
                false,
                false,
                false);
    }

    private static List<Path> temps(Path tmp) throws IOException {
        try (Stream<Path> files = Files.walk(tmp)) {
            return files.filter(f -> f.getFileName().toString().startsWith(".put-"))
                    .toList();
        }
    }

    /** {@link #remote}, whose jar body throws an unchecked exception halfway. */
    private RepoTransport failingJarBody() {
        return new RepoTransport() {
            @Override
            public Optional<byte[]> fetch(URI uri, RepoCredential credential) {
                return remote.fetch(uri, credential);
            }

            @Override
            public Optional<Body> fetchBody(URI uri, RepoCredential credential) {
                return remote.fetch(uri, credential).map(bytes -> {
                    if (!uri.getPath().equals(JAR)) return new Body(new ByteArrayInputStream(bytes), bytes.length);
                    return new Body(
                            new InputStream() {
                                private int pos;

                                @Override
                                public int read() {
                                    if (pos >= bytes.length / 2) throw new IllegalStateException("transport broke");
                                    return bytes[pos++] & 0xff;
                                }
                            },
                            bytes.length);
                });
            }

            @Override
            public int put(URI uri, byte[] body, String contentType, RepoCredential credential) {
                return 405;
            }

            @Override
            public int putFile(URI uri, Path file, String contentType, RepoCredential credential) {
                return 405;
            }
        };
    }
}
