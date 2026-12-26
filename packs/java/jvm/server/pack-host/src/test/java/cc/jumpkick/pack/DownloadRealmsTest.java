// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.BuildTool;
import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.http.Http;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.testing.DeadEndpoint;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A download under a mirror of settings.xml asks jkd for the login of the mirror's id; any other names none. */
class DownloadRealmsTest {

    private @Nullable String before;
    private DeadEndpoint mirrors;
    private DeadEndpoint other;

    @BeforeEach
    void settings(@TempDir Path tmp) throws IOException {
        before = System.getProperty(MavenSettings.SETTINGS_PROPERTY);
        mirrors = DeadEndpoint.open();
        other = DeadEndpoint.open();
        Path file = Files.writeString(
                tmp.resolve("settings.xml"), """
                <settings><mirrors>
                  <mirror><id>tools</id><mirrorOf>gradle</mirrorOf><url>%s</url></mirror>
                  <mirror><id>jdks</id><mirrorOf>jdk</mirrorOf><url>%s</url></mirror>
                </mirrors></settings>
                """.formatted(mirrors.uri("/gradle/"), mirrors.uri("/jdk")));
        System.setProperty(MavenSettings.SETTINGS_PROPERTY, file.toString());
    }

    @AfterEach
    void reset() throws IOException {
        mirrors.close();
        other.close();
        JkdHttp.through(null);
        if (before == null) System.clearProperty(MavenSettings.SETTINGS_PROPERTY);
        else System.setProperty(MavenSettings.SETTINGS_PROPERTY, before);
    }

    @Test
    void a_mirrors_id_reaches_jkd_with_a_request_under_it_alone(@TempDir Path tmp) throws Exception {
        Map<String, String> realms = new LinkedHashMap<>();
        JkdFetch.Caller jkd = new JkdFetch.Caller() {
            @Override
            public Map<String, Object> fetch(String url, @Nullable String realm) throws IOException {
                realms.put(url, String.valueOf(realm));
                return J.obj(
                        "path",
                        Files.writeString(Files.createTempFile(tmp, "f", ".body"), "x")
                                .toString());
            }
        };
        JkdHttp.through(jkd);
        String feed = mirrors.uri("/jdk/download.example/jdks.json").toString();
        String beside = mirrors.uri("/other/a.zip").toString();
        String elsewhere = other.uri("/jdk/a.zip").toString();
        for (String url : new String[] {feed, beside, elsewhere}) new Http().get(URI.create(url));
        String gradle = mirrors.uri("/gradle/gradle-9.0-bin.zip").toString();
        new ToolDownloads(jkd, tmp.resolve("dl"), CentralMirror.isolated(tmp.resolve("mirror"), true))
                .local(new ToolDistribution(BuildTool.GRADLE, "9.0", URI.create(gradle), "zip"));

        assertThat(realms)
                .containsEntry(feed, "jdks")
                .containsEntry(beside, "null")
                .containsEntry(elsewhere, "null")
                .containsEntry(gradle, "tools")
                .containsEntry(gradle + ".sha256", "tools");
    }
}
