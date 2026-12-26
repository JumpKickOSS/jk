// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.testing.Symlinks;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Predicate;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A link in an input root is read through, or named; never left out without a word. */
class PathUtilLinksTest {

    @Test
    void a_link_to_a_file_is_visited_at_its_path_with_its_targets_attributes(@TempDir Path tmp) throws Exception {
        Path root = Files.createDirectories(tmp.resolve("src"));
        Path outside = Files.writeString(tmp.resolve("Shared.java"), "class Shared {}");
        Symlinks.create(root.resolve("Shared.java"), outside);

        List<Path> seen = new ArrayList<>();
        List<Long> sizes = new ArrayList<>();
        PathUtil.forEachRegularFile(root, (file, attrs) -> {
            seen.add(file);
            sizes.add(attrs.size());
        });

        assertThat(seen).containsExactly(root.resolve("Shared.java"));
        assertThat(sizes).containsExactly(Files.size(outside));
    }

    @Test
    void a_link_to_a_directory_below_the_root_is_not_entered(@TempDir Path tmp) throws Exception {
        Path root = Files.createDirectories(tmp.resolve("src"));
        Path outside = Files.createDirectories(tmp.resolve("shared"));
        Files.writeString(outside.resolve("A.java"), "class A {}");
        Symlinks.create(root.resolve("shared"), outside);

        List<Path> files = new ArrayList<>();
        PathUtil.forEachRegularFile(root, (file, attrs) -> files.add(file));

        assertThat(files).isEmpty();
    }

    /** {@code src/test/java -> ../shared-tests}: a root that is a link holds what the directory holds. */
    @Test
    void a_root_that_is_a_link_to_a_directory_is_walked_under_the_links_path(@TempDir Path tmp) throws Exception {
        Path outside = Files.createDirectories(tmp.resolve("shared"));
        Files.createDirectories(outside.resolve("a"));
        Files.createDirectories(outside.resolve("skipped"));
        Files.writeString(outside.resolve("a/A.java"), "class A {}");
        Files.writeString(outside.resolve("skipped/B.java"), "class B {}");
        Path root = tmp.resolve("root");
        Symlinks.create(root, outside);
        Path a = root.resolve("a/A.java");
        List<Path> asked = new ArrayList<>();
        Predicate<Path> skip = d -> {
            asked.add(d);
            return d.endsWith("skipped");
        };

        List<Path> files = new ArrayList<>();
        PathUtil.forEachRegularFile(root, skip, (file, attrs) -> files.add(file));
        assertThat(files).containsExactly(a);
        assertThat(asked).containsExactlyInAnyOrder(root.resolve("a"), root.resolve("skipped"));

        List<Path> entries = new ArrayList<>();
        PathUtil.forEachEntry(root, skip, (path, attrs) -> entries.add(path));
        assertThat(entries).containsExactlyInAnyOrder(root, root.resolve("a"), a);

        assertThat(PathUtil.anyRegularFile(root, skip, a::equals)).isTrue();
        assertThat(PathUtil.anyReadableFile(root, a::equals)).isTrue();

        Path copy = tmp.resolve("copy");
        PathUtil.copyTree(root, copy);
        assertThat(copy.resolve("a/A.java")).hasContent("class A {}");
    }
}
