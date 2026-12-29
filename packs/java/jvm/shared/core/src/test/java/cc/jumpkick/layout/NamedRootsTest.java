// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/** A folder the manifest names as sources is that, and never a test suite as well. */
class NamedRootsTest {

    @TempDir
    Path dir;

    private void write(String file, String text) throws Exception {
        Path at = dir.resolve(file);
        Files.createDirectories(at.getParent());
        Files.writeString(at, text);
    }

    @ParameterizedTest
    @ValueSource(
            strings = {
                "[java.test]\nextra-src = [\"src/unit/java\"]",
                "[java.test]\nextra-src = [\"./src/unit/java/\"]",
                "[java.test]\nextra-src = [\"src/unit\"]",
                "[java.build]\nextra-src = [\"src/unit/java\"]",
                "[java.build]\ngenerated-src = [\"src/unit/java\"]",
                "[java.test]\nfixtures = \"src/unit/java\"",
                "[java.multi-release]\n21 = \"src/unit/java\"",
                "[java.multi-release]\n21 = [\"src/unit/java\"]",
                "[java.variants.api.new]\nextra-src = [\"src/unit/java\"]",
            })
    void a_folder_the_manifest_names_is_no_suite(String table) throws Exception {
        write("src/test/java/a/ATest.java", "class ATest {}");
        write("src/unit/java/a/BTest.java", "class BTest {}");
        write("src/e2e/java/a/CTest.java", "class CTest {}");
        write("jk.toml", "name = \"a\"\n");
        assertThat(TestSuites.discover(dir, false)).containsExactly("test", "e2e", "unit");
        write("jk.toml", "name = \"a\"\n\n" + table + "\n");
        assertThat(TestSuites.discover(dir, false)).containsExactly("test", "e2e");
        assertThat(TestSuites.available(dir, false, Map.of())).containsExactly("test", "e2e");
        assertThat(TestSuites.javaRoots(dir, false, "unit")).doesNotContain(dir.resolve("src/unit/java"));
    }

    @Test
    void in_the_simple_layout_too() throws Exception {
        write("jk.toml", "name = \"a\"\n\n[java.test]\nextra-src = [\"unit/src\"]\n");
        write("unit/src/a/BTest.java", "class BTest {}");
        write("e2e/src/a/CTest.java", "class CTest {}");
        assertThat(TestSuites.discover(dir, true)).containsExactly("test", "e2e");
    }

    @Test
    void what_is_not_named_of_a_folder_stays_a_suite() throws Exception {
        write(
                "jk.toml",
                "name = \"a\"\n\n[java.test]\nextra-src = [\"src/unit/java\", \"src/e2e/java/a/Helper.java\"]\n");
        write("src/unit/java/a/BTest.java", "class BTest {}");
        write("src/unit/kotlin/a/KTest.kt", "class KTest");
        write("src/e2e/java/a/Helper.java", "class Helper {}");
        assertThat(TestSuites.discover(dir, false)).containsExactly("test", "unit");
        assertThat(TestSuites.kotlinRoots(dir, false, "unit")).containsExactly(dir.resolve("src/unit/kotlin"));
        write("src/e2e/java/a/CTest.java", "class CTest {}");
        assertThat(TestSuites.discover(dir, false)).containsExactly("test", "e2e", "unit");
        assertThat(TestSuites.sources(dir, "e2e", dir.resolve("src/e2e/java")))
                .containsExactly(dir.resolve("src/e2e/java/a/CTest.java"));
    }

    @Test
    void the_default_suite_keeps_a_folder_named_twice() throws Exception {
        write("jk.toml", "name = \"a\"\n\n[java.test]\nextra-src = [\"src/test/java\"]\n");
        write("src/test/java/a/ATest.java", "class ATest {}");
        assertThat(TestSuites.discover(dir, false)).containsExactly("test");
        assertThat(NamedRoots.of(dir)).isEqualTo(List.of(dir.resolve("src/test/java")));
    }
}
