// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A classes tree with META-INF/versions read as a JDK reads the multi-release jar it becomes. */
class VersionsTest {

    @TempDir
    Path tmp;

    private Path tree(String name, int... releases) throws Exception {
        Path t = Files.createDirectories(tmp.resolve(name));
        for (int r : releases) Files.createDirectories(t.resolve("META-INF/versions/" + r));
        Files.createDirectories(t.resolve("META-INF/versions/notes"));
        return t;
    }

    @Test
    void aTestJvmReadsTheVersionsItsJdkWouldAheadOfTheTreeHighestFirst() throws Exception {
        Path lib = tree("lib", 9, 21, 27);
        Path plain = Files.createDirectories(tmp.resolve("plain"));
        List<String> cp = Versions.classpath(List.of(plain.toString(), lib.toString(), "/x/dep.jar"), 25);
        assertThat(cp)
                .containsExactly(
                        plain.toString(),
                        lib.resolve("META-INF/versions/21").toString(),
                        lib.resolve("META-INF/versions/9").toString(),
                        lib.toString(),
                        "/x/dep.jar");
        assertThat(Versions.multiRelease(lib)).isTrue();
        assertThat(Versions.multiRelease(plain)).isFalse();
    }

    @Test
    void aVersionedDescriptorMakesASiblingTreeAModuleItsClassesPatch() throws Exception {
        Path guava = tree("guava", 9);
        Files.write(guava.resolve("META-INF/versions/9/module-info.class"), new byte[] {0});
        Path plain = Files.createDirectories(tmp.resolve("plain"));
        assertThat(Versions.versionedDescriptor(guava, 21)).isEqualTo(guava.resolve("META-INF/versions/9"));
        assertThat(Versions.versionedDescriptor(guava, 8)).isNull();
        List<String> options = new ArrayList<>();
        List<Path> cp = Versions.modularSiblings(List.of(plain, guava), 9, options);
        // An unreadable descriptor names no module to patch, but the tree stays.
        assertThat(cp).containsExactly(plain, guava.resolve("META-INF/versions/9"), guava);
    }
}
