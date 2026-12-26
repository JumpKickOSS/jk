// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.BuildTool;
import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.http.HttpStatusException;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ToolDownloadsTest {

    private static final String CENTRAL = "https://repo.maven.apache.org/maven2/";
    private static final String MIRROR = "https://maven-central.storage-download.googleapis.com/maven2/";
    private static final String MAVEN = "org/apache/maven/apache-maven/3.9.16/apache-maven-3.9.16-bin.zip";

    /** A jkd that refuses the URLs in {@code refused} (HTTP 429), has none of {@code missing}, and writes the rest. */
    private static final class FakeJkd implements JkdFetch.Caller {
        final List<String> asked = new ArrayList<>();
        final Path dir;
        Set<String> refused = Set.of();
        Set<String> missing = Set.of();

        FakeJkd(Path dir) {
            this.dir = dir;
        }

        @Override
        public Map<String, Object> fetch(String url, String realm) throws IOException {
            asked.add(url);
            if (refused.contains(url)) throw new HttpStatusException(429, url + ": HTTP 429");
            if (missing.contains(url)) return J.obj("notFound", true);
            Path f = Files.createTempFile(dir, "fetch", ".body");
            Files.writeString(f, url);
            return J.obj("path", f.toString());
        }
    }

    private static ToolDistribution maven() {
        return new ToolDistribution(BuildTool.MAVEN, "3.9.16", URI.create(CENTRAL + MAVEN), "zip");
    }

    @Test
    void mavensArchiveAndItsChecksumComeFromTheMirror(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        CentralMirror mirror = CentralMirror.isolated(tmp.resolve("mirror"), true);
        ToolDistribution local = new ToolDownloads(jkd, tmp.resolve("dl"), mirror).local(maven());

        assertThat(jkd.asked).containsExactly(MIRROR + MAVEN, MIRROR + MAVEN + ".sha512");
        Path archive = Path.of(local.downloadUri());
        assertThat(archive.getFileName()).hasToString("apache-maven-3.9.16-bin.zip");
        assertThat(archive).hasContent(MIRROR + MAVEN);
        assertThat(archive.resolveSibling("apache-maven-3.9.16-bin.zip.sha512")).hasContent(MIRROR + MAVEN + ".sha512");
        assertThat(mirror.active()).isFalse();
    }

    @Test
    void underBytesOnlyCentralVouchesUntilItRefuses(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        CentralMirror mirror =
                CentralMirror.isolated(tmp.resolve("mirror"), true).centralVouches();
        new ToolDownloads(jkd, tmp.resolve("dl"), mirror).local(maven());
        assertThat(jkd.asked).containsExactly(MIRROR + MAVEN, CENTRAL + MAVEN + ".sha512");

        // Central's refusal opens the window and sends the checksum to the mirror.
        jkd.asked.clear();
        jkd.refused = Set.of(CENTRAL + MAVEN + ".sha512");
        ToolDistribution local = new ToolDownloads(jkd, tmp.resolve("dl2"), mirror).local(maven());
        assertThat(jkd.asked).containsExactly(MIRROR + MAVEN, CENTRAL + MAVEN + ".sha512", MIRROR + MAVEN + ".sha512");
        assertThat(Path.of(local.downloadUri()).resolveSibling("apache-maven-3.9.16-bin.zip.sha512"))
                .hasContent(MIRROR + MAVEN + ".sha512");
        assertThat(mirror.active()).isTrue();
    }

    @Test
    void anArchiveTheMirrorLacksComesFromCentral(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        jkd.missing = Set.of(MIRROR + MAVEN);
        ToolDistribution local = new ToolDownloads(
                        jkd, tmp.resolve("dl"), CentralMirror.isolated(tmp.resolve("m"), true))
                .local(maven());

        assertThat(jkd.asked).containsExactly(MIRROR + MAVEN, CENTRAL + MAVEN, MIRROR + MAVEN + ".sha512");
        assertThat(Path.of(local.downloadUri())).hasContent(CENTRAL + MAVEN);
    }

    @Test
    void withTheMirrorOffAndOtherHostsTheArchiveComesFromItsOwnAddress(@TempDir Path tmp) throws Exception {
        FakeJkd jkd = new FakeJkd(Files.createDirectories(tmp.resolve("cache")));
        new ToolDownloads(jkd, tmp.resolve("dl"), CentralMirror.isolated(tmp.resolve("off"), false)).local(maven());
        assertThat(jkd.asked).containsExactly(CENTRAL + MAVEN, CENTRAL + MAVEN + ".sha512");

        jkd.asked.clear();
        String gradle = "https://services.gradle.org/distributions/gradle-9.2.1-bin.zip";
        new ToolDownloads(jkd, tmp.resolve("dl2"), CentralMirror.isolated(tmp.resolve("on"), true))
                .local(new ToolDistribution(BuildTool.GRADLE, "9.2.1", URI.create(gradle), "zip"));
        assertThat(jkd.asked).first().isEqualTo(gradle);
        assertThat(jkd.asked).noneMatch(u -> u.startsWith(MIRROR));
    }
}
