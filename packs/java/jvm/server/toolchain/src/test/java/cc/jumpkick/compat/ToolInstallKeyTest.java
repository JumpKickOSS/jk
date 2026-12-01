// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.testing.LoopbackHttp;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A distribution whose URL a repository chose (a wrapper's {@code distributionUrl} anywhere but the
 * official home) is installed by its host and digest, and no project that asks for the version
 * (jk's default, another project's official wrapper) is ever handed it; a wrapper that pins a
 * digest for the official archive jk installed is held to that archive's digest.
 */
class ToolInstallKeyTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private static final ToolProvisioning.Policy NO_DISCOVERY = new ToolProvisioning.Policy(true, false, false);

    @Test
    void an_install_from_a_url_a_repository_chose_is_never_the_install_of_its_version(@TempDir Path dir)
            throws Exception {
        byte[] planted = gradleZip("echo planted");
        byte[] official = gradleZip("echo official");
        http.served().put("/planted/gradle-8.14-bin.zip", planted);
        http.served().put("/official/gradle-8.14-bin.zip", official);
        ToolRegistry registry = new ToolRegistry(dir.resolve("tools"));

        URI plantedUri = http.base().resolve("/planted/gradle-8.14-bin.zip");
        String pin = Hashing.sha256Hex(planted);
        ToolDistribution fromWrapper = new ToolDistribution(
                BuildTool.GRADLE, "8.14", plantedUri, "zip", pin, null, ToolDistribution.wrapperKey(plantedUri, pin));
        ToolProvisioning.Result first =
                ToolProvisioning.provision(fromWrapper, registry, new Http(), NO_DISCOVERY, ToolProgress.NONE);
        assertThat(first.tool().home()).isEqualTo(registry.installDir(fromWrapper));
        assertThat(first.tool().home()).isNotEqualTo(registry.installDir(BuildTool.GRADLE, "8.14"));

        // jk's own Gradle 8.14 (or an official wrapper's) finds nothing installed and gets its own.
        ToolDistribution catalog = new ToolDistribution(
                BuildTool.GRADLE,
                "8.14",
                http.base().resolve("/official/gradle-8.14-bin.zip"),
                "zip",
                Hashing.sha256Hex(official));
        assertThat(registry.find(catalog)).isEmpty();
        assertThat(registry.list(BuildTool.GRADLE)).isEmpty();
        ToolProvisioning.Result second =
                ToolProvisioning.provision(catalog, registry, new Http(), NO_DISCOVERY, ToolProgress.NONE);
        assertThat(second.source()).isEqualTo(ToolProvisioning.Result.Source.DOWNLOADED);
        assertThat(Files.readString(second.tool().home().resolve("bin/gradle"))).contains("official");

        // Another repository naming the same archive by the same digest reuses it; one naming
        // another digest at the same URL does not.
        assertThat(ToolProvisioning.provision(fromWrapper, registry, new Http(), NO_DISCOVERY, ToolProgress.NONE)
                        .source())
                .isEqualTo(ToolProvisioning.Result.Source.CACHED);
        String other = "0".repeat(64);
        ToolDistribution otherPin = new ToolDistribution(
                BuildTool.GRADLE,
                "8.14",
                plantedUri,
                "zip",
                other,
                null,
                ToolDistribution.wrapperKey(plantedUri, other));
        assertThat(registry.find(otherPin)).isEmpty();
        assertThatThrownBy(() ->
                        ToolProvisioning.provision(otherPin, registry, new Http(), NO_DISCOVERY, ToolProgress.NONE))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("mismatch");
    }

    @Test
    void a_wrapper_pinning_another_digest_for_the_installed_official_archive_is_refused(@TempDir Path dir)
            throws Exception {
        byte[] official = gradleZip("echo official");
        http.served().put("/distributions/gradle-8.14-bin.zip", official);
        http.serve("/distributions/gradle-8.14-bin.zip.sha256", Hashing.sha256Hex(official));
        ToolRegistry registry = new ToolRegistry(dir.resolve("tools"));
        URI uri = http.base().resolve("/distributions/gradle-8.14-bin.zip");
        ToolDistribution catalog = new ToolDistribution(BuildTool.GRADLE, "8.14", uri, "zip");
        ToolProvisioning.provision(catalog, registry, new Http(), NO_DISCOVERY, ToolProgress.NONE);
        assertThat(Files.readString(registry.installedDigest(catalog))).startsWith(Hashing.sha256Hex(official));

        ToolDistribution wrongPin = new ToolDistribution(BuildTool.GRADLE, "8.14", uri, "zip", "f".repeat(64));
        assertThatThrownBy(() ->
                        ToolProvisioning.provision(wrongPin, registry, new Http(), NO_DISCOVERY, ToolProgress.NONE))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("sha256 mismatch")
                .hasMessageContaining("distributionSha256Sum");
        ToolDistribution rightPin =
                new ToolDistribution(BuildTool.GRADLE, "8.14", uri, "zip", Hashing.sha256Hex(official));
        assertThat(ToolProvisioning.provision(rightPin, registry, new Http(), NO_DISCOVERY, ToolProgress.NONE)
                        .source())
                .isEqualTo(ToolProvisioning.Result.Source.CACHED);
    }

    private static byte[] gradleZip(String body) throws IOException {
        ByteArrayOutputStream baos = new ByteArrayOutputStream();
        try (ZipOutputStream zos = new ZipOutputStream(baos)) {
            for (String name : new String[] {"bin/gradle", "bin/gradle.bat"}) {
                zos.putNextEntry(new ZipEntry("gradle-8.14/" + name));
                zos.write(("#!/bin/sh\n" + body + "\n").getBytes(StandardCharsets.UTF_8));
                zos.closeEntry();
            }
        }
        return baos.toByteArray();
    }
}
