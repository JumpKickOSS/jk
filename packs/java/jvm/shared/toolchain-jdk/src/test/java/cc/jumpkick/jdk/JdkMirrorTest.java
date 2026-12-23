// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.DownloadOrigin;
import cc.jumpkick.m2.MavenSettings;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The JDK feed and the vendor archives it names come from a configured mirror, under each host's prefix. */
class JdkMirrorTest {

    @Test
    void without_a_mirror_every_url_is_used_as_the_feed_names_it() {
        JdkMirror none = JdkMirror.of(name -> null, Map.of(), MavenSettings.empty());
        URI archive = URI.create("https://github.com/adoptium/temurin25-binaries/releases/download/jdk.tar.gz");

        assertThat(none.map(archive)).isEqualTo(archive);
    }

    @Test
    void a_mirror_serves_each_host_under_its_own_prefix_keeping_port_and_query() {
        JdkMirror mirror = JdkMirror.of(name -> null, Map.of("jdk", "https://nexus.corp/jdk"), MavenSettings.empty());

        assertThat(mirror.map(URI.create(JdkCatalogClient.DEFAULT_FEED_URL)))
                .hasToString("https://nexus.corp/jdk/download.jetbrains.com/jdk/feed/v1/jdks.json");
        assertThat(mirror.map(URI.create("https://cdn.azul.com:8443/zulu/bin/zulu25.tar.gz?x=1")))
                .hasToString("https://nexus.corp/jdk/cdn.azul.com:8443/zulu/bin/zulu25.tar.gz?x=1");
        assertThat(origin(mirror).credentialId()).isEqualTo("nexus.corp");
    }

    @Test
    void the_environment_wins_over_the_table_and_a_settings_mirror_naming_jdk_comes_last(@TempDir Path tmp)
            throws IOException {
        Path settingsXml = Files.writeString(tmp.resolve("settings.xml"), """
                <settings>
                  <mirrors>
                    <mirror><id>corp-jdk</id><mirrorOf>jdk</mirrorOf><url>https://artifacts.corp/jdk/</url></mirror>
                  </mirrors>
                </settings>
                """);
        MavenSettings settings = MavenSettings.loadFrom(settingsXml);

        assertThat(origin(JdkMirror.of(name -> null, Map.of(), settings))).satisfies(o -> {
            assertThat(o.url()).hasToString("https://artifacts.corp/jdk/");
            assertThat(o.credentialId()).isEqualTo("corp-jdk");
        });
        assertThat(origin(JdkMirror.of(name -> null, Map.of("jdk", "https://table.corp/jdk/"), settings))
                        .url())
                .hasToString("https://table.corp/jdk/");
        assertThat(origin(JdkMirror.of(
                                name -> name.equals(JdkMirror.ENV) ? "https://env.corp/jdk" : null,
                                Map.of("jdk", "https://table.corp/jdk/"),
                                settings))
                        .url())
                .hasToString("https://env.corp/jdk/");
    }

    private static DownloadOrigin origin(JdkMirror mirror) {
        return Objects.requireNonNull(mirror.origin(), "mirror origin");
    }
}
