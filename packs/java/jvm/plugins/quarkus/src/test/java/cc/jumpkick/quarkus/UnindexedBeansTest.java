// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.quarkus;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.plugin.RuntimeEntry;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Which workspace members' beans Quarkus leaves out, and when nothing is said of them. */
class UnindexedBeansTest {

    private static final Map<String, String> BEAN =
            Map.of("org/acme/Polite.class", "\0Ljakarta/enterprise/context/ApplicationScoped;\0");

    @TempDir
    Path dir;

    private Path classes;
    private Path config;

    @BeforeEach
    void folders() throws IOException {
        classes = Files.createDirectories(dir.resolve("classes"));
        config = dir.resolve("config");
    }

    private RuntimeEntry entry(String artifact, boolean member, Map<String, String> content) throws IOException {
        Path jar = dir.resolve(artifact + "-1.jar");
        try (OutputStream out = Files.newOutputStream(jar);
                ZipOutputStream zip = new ZipOutputStream(out)) {
            for (var e : content.entrySet()) {
                zip.putNextEntry(new ZipEntry(e.getKey()));
                zip.write(e.getValue().getBytes(StandardCharsets.ISO_8859_1));
            }
        }
        return new RuntimeEntry(artifact + "-1.jar", jar, false, null, "org.acme", artifact, "1", false, member);
    }

    private @Nullable String notice(RuntimeEntry... entries) throws IOException {
        return UnindexedBeans.notice(List.of(entries), classes, config);
    }

    @Test
    void a_member_with_beans_and_no_index_is_named_with_what_it_lacks() throws IOException {
        assertThat(notice(entry("impl", true, BEAN), entry("api", true, Map.of("org/acme/Api.class", "plain"))))
                .contains("the CDI beans of impl:")
                .contains("META-INF/beans.xml")
                .contains("META-INF/jandex.idx");
    }

    @Test
    void a_member_quarkus_indexes_is_not_named() throws IOException {
        for (String marker : List.of(
                "META-INF/beans.xml",
                "META-INF/jandex.idx",
                "META-INF/services/jakarta.enterprise.inject.spi.Extension")) {
            assertThat(notice(entry(
                            "impl",
                            true,
                            Map.of("org/acme/Polite.class", BEAN.get("org/acme/Polite.class"), marker, ""))))
                    .as(marker)
                    .isNull();
        }
    }

    @Test
    void a_repositorys_artifact_is_not_the_workspaces_to_index() throws IOException {
        assertThat(notice(entry("impl", false, BEAN))).isNull();
    }

    @Test
    void a_member_the_application_indexes_by_name_is_not_named() throws IOException {
        RuntimeEntry impl = entry("impl", true, BEAN);
        String named =
                "quarkus.index-dependency.impl.group-id=org.acme\nquarkus.index-dependency.impl.artifact-id=impl\n";

        Path file = Files.writeString(classes.resolve("application.properties"), named);
        assertThat(notice(impl)).isNull();

        Files.writeString(file, "quarkus.http.port=8080\n");
        assertThat(notice(impl)).isNotNull();
        Files.writeString(Files.createDirectories(config).resolve("application.properties"), named);
        assertThat(notice(impl)).isNull();
    }
}
