// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A class path plugs into the JUnit Platform launcher when a classes tree or a jar on it registers
 * a launcher service (a TestExecutionListener the tests register, as jk's own members do): the test
 * JVM then loads the launcher with the tests, not below them beside jk's runner.
 */
class LauncherServicesTest {

    @TempDir
    Path tmp;

    @Test
    void aTestClassesTreeThatRegistersAListenerIsSeen() throws IOException {
        Path tests = tmp.resolve("test-classes");
        Path plain = tmp.resolve("classes");
        write(tests.resolve("META-INF/services/org.junit.platform.launcher.TestExecutionListener"));
        write(plain.resolve("META-INF/services/org.junit.jupiter.api.extension.Extension"));
        assertThat(LauncherServices.registers(tests)).isTrue();
        assertThat(LauncherServices.registers(plain)).isFalse();
        assertThat(LauncherServices.registeredOn(List.of(plain.toString(), tests.toString())))
                .isTrue();
        assertThat(LauncherServices.registeredOn(
                        List.of(plain.toString(), tmp.resolve("absent").toString())))
                .isFalse();
    }

    @Test
    void aJarIsReadAgainWhenItChanges() throws IOException {
        Path fixtures = tmp.resolve("fixtures.jar");
        jar(fixtures, "META-INF/services/java.nio.file.spi.FileSystemProvider");
        assertThat(LauncherServices.registers(fixtures)).isFalse();
        jar(fixtures, "META-INF/services/org.junit.platform.launcher.LauncherSessionListener", "padding/x");
        assertThat(LauncherServices.registers(fixtures)).isTrue();
    }

    private static void write(Path file) throws IOException {
        Files.createDirectories(file.getParent());
        Files.writeString(file, "com.example.Listener\n");
    }

    private static void jar(Path jar, String... entries) throws IOException {
        try (OutputStream o = Files.newOutputStream(jar);
                JarOutputStream j = new JarOutputStream(o)) {
            for (String e : entries) {
                j.putNextEntry(new JarEntry(e));
                j.write("com.example.Listener\n".getBytes(StandardCharsets.UTF_8));
                j.closeEntry();
            }
        }
    }
}
