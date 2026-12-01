// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.compat.BuildTool;
import cc.jumpkick.compat.PublishedChecksum;
import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.compat.ToolRegistry;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class GradleResolverTest {

    @Test
    void the_default_distribution_is_verified_against_the_sha256_gradle_publishes() {
        ToolDistribution dist = GradleResolver.defaultDistribution();
        assertThat(dist.sha256()).isNull();
        assertThat(dist.tool().publishedChecksums()).containsExactly(PublishedChecksum.SHA256);
        assertThat(PublishedChecksum.SHA256.beside(dist.downloadUri()).toString())
                .startsWith("https://services.gradle.org/distributions/gradle-")
                .endsWith("-bin.zip.sha256");
    }

    @Test
    void a_wrapper_over_https_keeps_its_pin(@TempDir Path project) throws Exception {
        wrapper(
                project,
                "distributionUrl=https\\://services.gradle.org/distributions/gradle-8.14-bin.zip\n"
                        + "distributionSha256Sum=" + "b".repeat(64) + "\n");
        ToolDistribution dist = new GradleResolver().resolve(project);
        assertThat(dist.version()).isEqualTo("8.14");
        assertThat(dist.sha256()).isEqualTo("b".repeat(64));
    }

    @Test
    void a_plaintext_wrapper_url_over_the_network_is_refused(@TempDir Path project) throws Exception {
        wrapper(project, "distributionUrl=http\\://mirror.example.com/gradle-8.14-bin.zip\n");
        assertThatThrownBy(() -> new GradleResolver().resolve(project))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("uses plain http")
                .hasMessageContaining("gradle-wrapper.properties");
    }

    @Test
    void a_plaintext_wrapper_url_on_loopback_is_accepted(@TempDir Path project) throws Exception {
        wrapper(project, "distributionUrl=http\\://localhost:8081/gradle-8.14-bin.zip\n");
        ToolDistribution dist = new GradleResolver().resolve(project);
        assertThat(dist.downloadUri()).isEqualTo(URI.create("http://localhost:8081/gradle-8.14-bin.zip"));
    }

    @Test
    void a_file_wrapper_url_is_accepted(@TempDir Path project) throws Exception {
        wrapper(project, "distributionUrl=file\\:///srv/mirror/gradle-8.14-bin.zip\n");
        ToolDistribution dist = new GradleResolver().resolve(project);
        assertThat(dist.downloadUri()).isEqualTo(URI.create("file:///srv/mirror/gradle-8.14-bin.zip"));
        assertThat(dist.version()).isEqualTo("8.14");
    }

    @Test
    void a_wrapper_url_with_an_unsupported_scheme_is_refused_naming_what_would_work(@TempDir Path project)
            throws Exception {
        wrapper(project, "distributionUrl=ftp\\://mirror.example.com/gradle-8.14-bin.zip\n");
        assertThatThrownBy(() -> new GradleResolver().resolve(project))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("gradle-wrapper.properties")
                .hasMessageContaining("ftp://mirror.example.com/gradle-8.14-bin.zip")
                .hasMessageContaining("https://")
                .hasMessageContaining("loopback")
                .hasMessageContaining("file://");
    }

    @Test
    void only_the_official_distribution_of_a_version_shares_its_install(@TempDir Path project) throws Exception {
        ToolRegistry registry = new ToolRegistry(project.resolve("tools"));
        for (String url : List.of(
                "https\\://services.gradle.org/distributions/gradle-8.14-bin.zip",
                "https\\://services.gradle.org/distributions/gradle-8.14-all.zip")) {
            wrapper(project, "distributionUrl=" + url + "\n");
            ToolDistribution dist = new GradleResolver().resolve(project);
            assertThat(dist.installKey()).as(url).isNull();
            assertThat(registry.installDir(dist)).isEqualTo(registry.installDir(BuildTool.GRADLE, "8.14"));
        }
    }

    @Test
    void a_wrapper_url_the_repository_chose_is_installed_by_its_host_and_digest_never_as_the_version(
            @TempDir Path project) throws Exception {
        ToolRegistry registry = new ToolRegistry(project.resolve("tools"));
        Path shared = registry.installDir(BuildTool.GRADLE, "8.14");
        String pin = "A".repeat(64);
        for (String url : List.of(
                "https\\://mirror.example.com/gradle-8.14-bin.zip",
                "https\\://services.gradle.org.example.com/distributions/gradle-8.14-bin.zip",
                "https\\://services.gradle.org/distributions-snapshots/gradle-8.14-bin.zip",
                "https\\://services.gradle.org/distributions/gradle-8.14-bin.zip?x\\=1",
                "file\\:///srv/mirror/gradle-8.14-bin.zip")) {
            wrapper(project, "distributionUrl=" + url + "\ndistributionSha256Sum=" + pin + "\n");
            ToolDistribution dist = new GradleResolver().resolve(project);
            assertThat(dist.version()).isEqualTo("8.14");
            assertThat(dist.installKey()).as(url).isNotNull().endsWith("-sha256-" + "a".repeat(64));
            Path dir = registry.installDir(dist);
            assertThat(dir).isNotEqualTo(shared);
            assertThat(String.valueOf(Objects.requireNonNull(dir.getParent()).getFileName()))
                    .isEqualTo("gradle-wrapper");
        }
        // Without a pin, the URL itself keys it: two URLs never share an install.
        wrapper(project, "distributionUrl=https\\://mirror.example.com/a/gradle-8.14-bin.zip\n");
        String a = new GradleResolver().resolve(project).installKey();
        wrapper(project, "distributionUrl=https\\://mirror.example.com/b/gradle-8.14-bin.zip\n");
        String b = new GradleResolver().resolve(project).installKey();
        assertThat(a).startsWith("mirror.example.com-url-").isNotEqualTo(b);
    }

    @Test
    void a_pin_that_is_no_sha256_is_refused_for_a_url_the_repository_chose(@TempDir Path project) throws Exception {
        wrapper(
                project,
                "distributionUrl=https\\://mirror.example.com/gradle-8.14-bin.zip\ndistributionSha256Sum=../x\n");
        assertThatThrownBy(() -> new GradleResolver().resolve(project))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("gradle-wrapper.properties")
                .hasMessageContaining("64 hex");
    }

    private static void wrapper(Path project, String properties) throws IOException {
        Path props = project.resolve("gradle/wrapper/gradle-wrapper.properties");
        Files.createDirectories(props.getParent());
        Files.writeString(props, properties);
    }
}
