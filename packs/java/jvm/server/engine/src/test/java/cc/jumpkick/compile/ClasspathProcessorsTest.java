// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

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
 * The processor-discovery rule: a compile with no declared processor path runs the processors its
 * compile classpath registers; a declared path is searched alone.
 */
class ClasspathProcessorsTest {

    @Test
    void the_discovered_path_is_the_whole_classpath_when_any_entry_registers(@TempDir Path tmp) throws IOException {
        Path core = jar(tmp.resolve("jmh-core.jar"), false);
        Path generator = jar(tmp.resolve("jmh-generator-annprocess.jar"), true);
        Path plain = Files.createDirectories(tmp.resolve("main-classes"));

        assertThat(ClasspathProcessors.discoveredPath(List.of(plain, generator, core)))
                .as("the generator's helpers in jmh-core ride along, in classpath order")
                .containsExactly(plain, generator, core);
        assertThat(ClasspathProcessors.discoveredPath(List.of(plain, core)))
                .as("no registration: no processor path")
                .isEmpty();
    }

    @Test
    void a_rewritten_jar_is_probed_again(@TempDir Path tmp) throws IOException {
        Path jar = jar(tmp.resolve("gen.jar"), false);
        assertThat(ClasspathProcessors.registersProcessor(jar)).isFalse();
        jar(jar, true);
        assertThat(ClasspathProcessors.registersProcessor(jar)).isTrue();
    }

    private static Path jar(Path file, boolean registersProcessor) throws IOException {
        try (OutputStream out = Files.newOutputStream(file);
                JarOutputStream jar = new JarOutputStream(out)) {
            jar.putNextEntry(new JarEntry("com/example/Marker.class"));
            jar.write(new byte[] {(byte) 0xCA, (byte) 0xFE, (byte) 0xBA, (byte) 0xBE});
            jar.closeEntry();
            if (registersProcessor) {
                jar.putNextEntry(new JarEntry(ClasspathProcessors.SERVICE));
                jar.write("com.example.Gen\n".getBytes(StandardCharsets.UTF_8));
                jar.closeEntry();
            }
        }
        return file;
    }
}
