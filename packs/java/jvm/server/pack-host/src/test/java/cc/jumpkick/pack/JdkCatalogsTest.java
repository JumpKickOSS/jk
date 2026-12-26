// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jdk.JdkCatalog;
import java.net.URI;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class JdkCatalogsTest {

    private static JdkCatalog.Entry row(
            String folder, int major, String version, String os, String arch, String type, String home) {
        boolean oracle = folder.startsWith("graalvm-jdk");
        return new JdkCatalog.Entry(
                oracle ? "Oracle" : "Eclipse Temurin",
                oracle ? "GraalVM" : "temurin",
                folder,
                major,
                version,
                true,
                false,
                List.of(),
                os,
                arch,
                type,
                URI.create("https://example.invalid/" + folder + "-" + os + "." + type),
                "ABCDEF0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
                200L << 20,
                folder,
                home);
    }

    @Test
    void translatesTheFeedForOnePlatform() {
        JdkCatalog feed = new JdkCatalog(List.of(
                row("temurin-25.0.1", 25, "25.0.1", "linux", "x86_64", "targz", "jdk-25.0.1+8/"),
                row("temurin-25.0.1", 25, "25.0.1", "macOS", "aarch64", "targz", "jdk-25.0.1+8/Contents/Home"),
                row("graalvm-ce-26.0.1", 26, "26.0.1", "linux", "x86_64", "tar.xz", "graalvm-26/"),
                row("odd-25", 25, "25", "solaris", "sparc", "targz", "x/")));
        List<Object> linux = JdkCatalogs.entries(feed, Map.of("os", "linux", "arch", "amd64"));
        assertThat(linux).hasSize(2);
        @SuppressWarnings("unchecked")
        Map<String, Object> first = (Map<String, Object>) linux.get(0);
        assertThat(first)
                .containsEntry("vendor", "temurin")
                .containsEntry("version", "25.0.1")
                .containsEntry("archive", "tar.gz")
                .as("the archive's one top directory is stripped, as jk's installer lifted it")
                .containsEntry("stripComponents", 1)
                .containsEntry("homeSubdir", "jdk-25.0.1+8")
                .containsEntry("sha256", "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789")
                .containsEntry("channels", List.of("lts"))
                .containsEntry("platform", Map.of("os", "linux", "arch", "amd64"));
        @SuppressWarnings("unchecked")
        Map<String, Object> graal = (Map<String, Object>) linux.get(1);
        assertThat(graal)
                .containsEntry("vendor", "graalvm-ce")
                .containsEntry("archive", "tar.xz")
                .containsEntry("features", List.of("native-image"))
                .doesNotContainKey("named")
                .doesNotContainKey("channels");

        @SuppressWarnings("unchecked")
        Map<String, Object> oracle = (Map<String, Object>) JdkCatalogs.entries(
                        new JdkCatalog(List.of(row("graalvm-jdk-25", 25, "25", "linux", "x86_64", "targz", "g/"))),
                        Map.of("os", "linux", "arch", "amd64"))
                .getFirst();
        assertThat(oracle)
                .as("Oracle's GraalVM, whose licence is the user's to accept, is never picked unnamed")
                .containsEntry("vendor", "graalvm")
                .containsEntry("features", List.of("native-image"))
                .containsEntry("named", true);

        List<Object> mac = JdkCatalogs.entries(feed, Map.of("os", "darwin", "arch", "arm64"));
        assertThat(mac).hasSize(1);
        @SuppressWarnings("unchecked")
        Map<String, Object> m = (Map<String, Object>) mac.get(0);
        assertThat(m).containsEntry("homeSubdir", "jdk-25.0.1+8/Contents/Home");
    }
}
