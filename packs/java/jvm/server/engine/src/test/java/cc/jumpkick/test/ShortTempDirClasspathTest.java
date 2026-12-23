// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The {@code @TempDir} factory is named only to a test JVM whose class path can load it. */
class ShortTempDirClasspathTest {

    private static final String FACTORY = ShortTempDirClasspath.FACTORY;

    @TempDir
    Path tmp;

    @Test
    void a_classes_dir_holding_the_factory_carries_it() throws Exception {
        Path classes = tmp.resolve("classes/test");
        Files.createDirectories(classes.resolve(FACTORY).getParent());
        Files.writeString(classes.resolve(FACTORY), "");

        assertThat(ShortTempDirClasspath.carries(List.of(classes))).isTrue();
    }

    @Test
    void a_jar_holding_the_factory_carries_it() throws Exception {
        Path jar = tmp.resolve("tests.jar");
        try (OutputStream out = Files.newOutputStream(jar);
                JarOutputStream jos = new JarOutputStream(out)) {
            jos.putNextEntry(new JarEntry(FACTORY));
            jos.closeEntry();
        }

        assertThat(ShortTempDirClasspath.carries(List.of(jar))).isTrue();
    }

    @Test
    void a_classpath_without_it_does_not() throws Exception {
        Path classes = Files.createDirectories(tmp.resolve("engine/classes/test"));
        Files.writeString(classes.resolve("Whatever.class"), "");
        Path notAJar = Files.writeString(tmp.resolve("notes.txt"), "not a jar");
        Path missing = tmp.resolve("gone");

        assertThat(ShortTempDirClasspath.carries(List.of(classes, notAJar, missing)))
                .as("an unreadable or absent entry simply does not carry the classes")
                .isFalse();
    }
}
