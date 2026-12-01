// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TestSourcesTest {

    /**
     * guava-tests keeps its test classes in {@code [java.test] extra-src}, not {@code
     * src/test/java}: a cold split that counted the layout's root alone found none and ran its 600
     * classes in one JVM for 500 s.
     */
    @Test
    void aMembersTestSourcesAreCountedUnderItsExtraSrcAndEveryLanguagesRoot(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"t\"\n[java]\nversion = 17\n[java.test]\nextra-src = [\"test\", \"src/test/java\"]\n");
        for (int i = 0; i < 3; i++) touch(dir.resolve("test/com/example/A" + i + "Test.java"));
        touch(dir.resolve("src/test/java/com/example/BTest.java"));
        touch(dir.resolve("src/test/kotlin/com/example/CTest.kt"));
        touch(dir.resolve("test/com/example/notes.txt"));
        Members members = new Members(() -> "s");
        members.read(J.obj("member", ".", "dir", dir.toString(), "version", "1.0"));
        // src/test/java is both a layout root and an extra-src entry: counted once; Kotlin's source
        // is not counted (the cold split has always counted Java's).
        assertThat(CaseLaunches.testSources(members.get("."))).isEqualTo(4);
    }

    private static void touch(Path f) throws Exception {
        Files.createDirectories(f.getParent());
        Files.writeString(f, "class X {}\n");
    }
}
