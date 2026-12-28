// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The batches the Vintage engine's tests are discovered and run in, one top-level class each ({@link ClassByClass}). */
class ClassByClassTest {

    @Test
    void aBatchIsATopLevelClassAndItsNestedOnes(@TempDir Path root) throws IOException {
        for (String f : List.of(
                "com/a/Outer.class",
                "com/a/Outer$Inner.class",
                "com/a/Outer$1.class",
                "com/a/Outer$Inner$Deep.class",
                "com/a/Alpha.class",
                "com/a/package-info.class",
                "module-info.class",
                "com/a/notes.txt",
                "Top.class")) {
            Path p = root.resolve(f);
            Files.createDirectories(p.getParent());
            Files.write(p, new byte[0]);
        }
        assertThat(ClassByClass.batches(root, null))
                .containsExactly(
                        List.of("Top"),
                        List.of("com.a.Alpha"),
                        List.of("com.a.Outer", "com.a.Outer$1", "com.a.Outer$Inner", "com.a.Outer$Inner$Deep"));
        assertThat(ClassByClass.batches(root, "Inner"))
                .as("a --class pattern keeps the batches one of whose names it matches")
                .containsExactly(
                        List.of("com.a.Outer", "com.a.Outer$1", "com.a.Outer$Inner", "com.a.Outer$Inner$Deep"));
        assertThat(ClassByClass.batches(root.resolve("absent"), null)).isEmpty();
    }

    @Test
    void theRunnersOwnClasspathRegistersNoVintageEngine() {
        ClassByClass.Engines engines = ClassByClass.engines(getClass().getClassLoader());
        assertThat(engines.vintage()).isFalse();
        assertThat(engines.others()).contains("junit-jupiter");
    }
}
