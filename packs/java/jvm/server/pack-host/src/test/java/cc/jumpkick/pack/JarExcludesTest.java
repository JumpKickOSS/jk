// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.PackagedTree;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.function.Predicate;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** {@code [java.jar] exclude}: the globs a jar task declares, over entry names. */
class JarExcludesTest {

    @Test
    void mockitos_jar_excludes_leave_the_dispatcher_out_and_its_raw_copy_in() {
        Predicate<String> out = JarExcludes.matcher(List.of(
                "org/mockito/internal/creation/bytebuddy/inject/package-info.class",
                "org/mockito/internal/creation/bytebuddy/inject/MockMethodDispatcher.class"));
        assertThat(out.test("org/mockito/internal/creation/bytebuddy/inject/MockMethodDispatcher.class"))
                .isTrue();
        assertThat(out.test("org/mockito/internal/creation/bytebuddy/inject-MockMethodDispatcher.raw"))
                .isFalse();
        assertThat(out.test("org/mockito/Mockito.class")).isFalse();
    }

    @Test
    void ant_wildcards_and_directories() {
        Predicate<String> out = JarExcludes.matcher(List.of("**/*.txt", "org/acme/internal/", "META-INF/maven"));
        assertThat(out.test("notes.txt"))
                .as("a leading **/ matches at the root")
                .isTrue();
        assertThat(out.test("org/acme/notes.txt")).isTrue();
        assertThat(out.test("org/acme/internal/Hidden.class")).isTrue();
        assertThat(out.test("org/acme/internal/deep/Hidden.class")).isTrue();
        assertThat(out.test("META-INF/maven/org.acme/pom.xml"))
                .as("a directory named alone")
                .isTrue();
        assertThat(out.test("org/acme/Visible.class")).isFalse();
    }

    @Test
    void the_packaged_tree_leaves_the_excluded_entries_out(@TempDir Path dir) throws Exception {
        Files.createDirectories(dir.resolve("org/acme/internal"));
        Files.writeString(dir.resolve("org/acme/A.class"), "a");
        Files.writeString(dir.resolve("org/acme/internal/B.class"), "b");
        PackagedTree tree = PackagedTree.of(dir).without(JarExcludes.matcher(List.of("org/acme/internal/**")));
        assertThat(tree.entries()).extracting(PackagedTree.Entry::name).containsExactly("org/acme/A.class");
        assertThat(Files.exists(dir.resolve("org/acme/internal/B.class")))
                .as("the classes tree keeps it")
                .isTrue();
    }
}
