// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Which entries of a processor path are KSP's: a jar's service file, or a workspace member's classes'. */
class KspProcessorsTest {

    private static final String SERVICE =
            "META-INF/services/com.google.devtools.ksp.processing.SymbolProcessorProvider";

    @TempDir
    Path tmp;

    @Test
    void a_jar_and_a_members_classes_are_told_by_their_service_file() throws Exception {
        Path jar = tmp.resolve("ksp.jar");
        try (ZipOutputStream zip = new ZipOutputStream(Files.newOutputStream(jar))) {
            zip.putNextEntry(new ZipEntry(SERVICE));
            zip.closeEntry();
        }
        Path member = tmp.resolve("classes");
        Files.createDirectories(member.resolve(SERVICE).getParent());
        Files.writeString(member.resolve(SERVICE), "p.Provider");
        Path plain = Files.createDirectories(tmp.resolve("plain"));
        Path missing = tmp.resolve("missing.jar");

        KspProcessors.Split split = KspProcessors.split(List.of(plain, jar, missing, member));

        assertThat(split.ksp()).containsExactly(jar, member);
        assertThat(split.javac()).containsExactly(plain, missing);
    }
}
