// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A native image embeds the application's own resources, by exact name, and not what tools put in its jars. */
class NativeResourcesTest {

    @Test
    void theApplicationsResourcesAreNamedAndNothingElse(@TempDir Path dir) throws Exception {
        Path app = jar(
                dir.resolve("app.jar"),
                "META-INF/MANIFEST.MF",
                "META-INF/maven/g/a/pom.xml",
                "META-INF/native-image/g/a/native-image.properties",
                "META-INF/services/x.Y",
                "META-INF/LICENSE.txt",
                "hello/Main.class",
                "logback.xml",
                "application.yml");
        Path lib = jar(dir.resolve("lib.jar"), "views/home.html", "application.yml");
        assertThat(NativeResources.in(List.of(app, lib)))
                .containsExactly("application.yml", "logback.xml", "views/home.html");
    }

    @Test
    void theConfigurationNamesEachResourceLiterally(@TempDir Path dir) throws Exception {
        List<String> args = NativeResources.configure(dir, List.of("application.yml"));
        assertThat(args).contains("-H:ConfigurationFileDirectories=" + dir.toAbsolutePath());
        assertThat(Files.readString(dir.resolve("resource-config.json")))
                .isEqualTo("{\"resources\":{\"includes\":[{\"pattern\":\"\\\\Qapplication.yml\\\\E\"}]}}");
    }

    private static Path jar(Path file, String... names) throws IOException {
        try (OutputStream out = Files.newOutputStream(file);
                JarOutputStream jar = new JarOutputStream(out)) {
            for (String n : names) {
                jar.putNextEntry(new JarEntry(n));
                jar.closeEntry();
            }
        }
        return file;
    }
}
