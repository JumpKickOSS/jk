// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A processor KSP cannot load ends as a sentence naming the jar, not as KSP's stack trace. */
class KspRoundTest {

    private static final String SERVICE = "com.google.devtools.ksp.processing.SymbolProcessorProvider";

    @TempDir
    Path dir;

    @Test
    void a_service_file_that_names_a_missing_class_is_said_with_its_jar() throws Exception {
        List<Path> path = List.of(jar("other.jar", "com.acme.Fine"), jar("mine.jar", "# ours\ncom.acme.Gone # soon"));
        String output = "Exception in thread \"main\" java.util.ServiceConfigurationError: " + SERVICE
                + ": Provider com.acme.Gone not found\n"
                + "\tat java.base/java.util.ServiceLoader.fail(ServiceLoader.java:593)\n";

        assertThat(KspRound.brokenProcessor(output, path))
                .isEqualTo("the KSP processor mine.jar names com.acme.Gone in META-INF/services/" + SERVICE
                        + " and has no such class. Use another version of it in [java.processor-dependencies]");
    }

    @Test
    void one_that_cannot_be_made_says_why() throws Exception {
        String output = "java.util.ServiceConfigurationError: " + SERVICE
                + ": com.acme.Late Unable to get public no-arg constructor\n\tat x.y(Z.java:1)\n";

        assertThat(KspRound.brokenProcessor(output, List.of(jar("late.jar", "com.acme.Late"))))
                .contains("late.jar names com.acme.Late")
                .contains("cannot load it: Unable to get public no-arg constructor.")
                .doesNotContain("Z.java");
    }

    @Test
    void any_other_end_keeps_ksps_own_words() {
        assertThat(KspRound.brokenProcessor("java.lang.IllegalStateException: boom\n\tat a.b(C.java:1)", List.of()))
                .isNull();
    }

    private Path jar(String name, String services) throws Exception {
        Path jar = dir.resolve(name);
        try (ZipOutputStream zip = new ZipOutputStream(Files.newOutputStream(jar))) {
            zip.putNextEntry(new ZipEntry("META-INF/services/" + SERVICE));
            zip.write(services.getBytes(StandardCharsets.UTF_8));
        }
        return jar;
    }
}
