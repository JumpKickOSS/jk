// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.PackagedTree;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class MainClassTest {

    @ParameterizedTest
    @CsvSource({
        "com.acme.Main, src/main/java/com/acme/Main.java, true",
        "com/acme/Main, src/main/java/com/acme/Main.java, true",
        "com.acme.Main$Boot, src/main/java/com/acme/Main.java, true",
        "Main, src/main/java/Main.java, true",
        "com.acme.MainKt, src/main/kotlin/com/acme/Main.kt, true",
        "com.acme.MainKt, src/main/kotlin/com/acme/main.kt, true",
        "com.acme.Main, src/main/kotlin/com/acme/Main.kt, true",
        "Kt, src/main/kotlin/Other.kt, false",
        "com.acme.Main, src/main/java/com/acme/Launch.java, false",
        "com.acme.Main, src/test/java/com/acme/Main.java, false",
        "org.lib.Main, src/main/java/Main.java, false",
    })
    void aSourceWhereTheClassIsByConvention(String main, String file, boolean want, @TempDir Path dir)
            throws IOException {
        write(dir.resolve(file));
        assertThat(MainClass.sourced(dir, List.of("src/main/java", "src/main/kotlin"), main))
                .isEqualTo(want);
    }

    @Test
    void theClassIsTheMembersItsClassPathsOrTheJdks(@TempDir Path dir) throws IOException {
        Path classes = dir.resolve("classes");
        write(classes.resolve("com/acme/Main.class"));
        write(classes.resolve("com/acme/Main$Boot.class"));
        Path laid = dir.resolve("laid");
        write(laid.resolve("com/acme/Laid.class"));
        PackagedTree tree = PackagedTree.builder(classes)
                .layer(laid, d -> false)
                .put("com/acme/Made.class", new byte[] {1})
                .build();
        Path jar = dir.resolve("lib.jar");
        try (ZipOutputStream zip = new ZipOutputStream(Files.newOutputStream(jar))) {
            zip.putNextEntry(new ZipEntry("org/lib/Main.class"));
        }
        Path sibling = dir.resolve("sibling");
        write(sibling.resolve("com/acme/core/Main.class"));
        Path library = dir.resolve("libnative.so");
        write(library);
        List<Path> classPath = List.of(library, jar, sibling);
        for (String there : List.of(
                "com.acme.Main",
                "com/acme/Main",
                "com.acme.Main$Boot",
                "com.acme.Laid",
                "com.acme.Made",
                "org.lib.Main",
                "com.acme.core.Main",
                "sun.tools.jar.Main")) {
            assertThat(MainClass.missing(Map.of(MainClass.SPEC, there), tree, classPath))
                    .as(there)
                    .isNull();
        }
        assertThat(MainClass.missing(Map.of(), tree, classPath)).isNull();
        for (String gone : List.of("com.acme.Launch", "com.acme.Main.Boot", "Main")) {
            assertThat(MainClass.missing(Map.of(MainClass.SPEC, gone), tree, classPath))
                    .as(gone)
                    .containsEntry("severity", "error")
                    .containsEntry("manifestKey", "java.application.main")
                    .extractingByKey("message")
                    .asString()
                    .startsWith("[java.application] main names " + gone + ",");
        }
    }

    private static void write(Path file) throws IOException {
        Files.createDirectories(file.getParent());
        Files.write(file, new byte[] {1});
    }
}
