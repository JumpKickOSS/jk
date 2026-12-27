// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.testing.Symlinks;
import java.io.File;
import java.io.IOException;
import java.net.URI;
import java.nio.file.FileSystem;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The one tree copy. Twelve callers hand-rolled this and all twelve shared the same three defects
 *; these pin the behaviour that replaced them.
 */
class PathUtilCopyTreeTest {

    @Test
    void it_copies_a_tree(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from/a/b"));
        Files.writeString(from.resolve("deep.txt"), "deep");
        Files.writeString(tmp.resolve("from/top.txt"), "top");
        Path to = tmp.resolve("to");

        PathUtil.copyTree(tmp.resolve("from"), to);

        assertThat(Files.readString(to.resolve("top.txt"))).isEqualTo("top");
        assertThat(Files.readString(to.resolve("a/b/deep.txt"))).isEqualTo("deep");
    }

    /** A file the link predicate accepts becomes the source under a second name; the rest are copies. */
    @Test
    void a_file_the_caller_marks_is_linked_and_the_rest_copied(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from/lib"));
        Path jar = Files.writeString(from.resolve("dep.jar"), "jar");
        Path text = Files.writeString(from.resolve("notes.txt"), "text");
        Path to = tmp.resolve("to");

        PathUtil.copyTree(
                tmp.resolve("from"),
                to,
                dir -> false,
                target -> false,
                file -> file.toString().endsWith(".jar"));

        assertThat(Files.isSameFile(jar, to.resolve("lib/dep.jar"))).isTrue();
        assertThat(Files.isSameFile(text, to.resolve("lib/notes.txt"))).isFalse();
        assertThat(Files.readString(to.resolve("lib/notes.txt"))).isEqualTo("text");
    }

    /**
     * An unchanged target keeps its mtime, so nothing that compares files by mtime sees it as new.
     */
    @Test
    void an_identical_target_is_left_alone(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from"));
        Files.writeString(from.resolve("same.txt"), "body");
        Path to = tmp.resolve("to");
        PathUtil.copyTree(from, to);

        FileTime old = FileTime.fromMillis(System.currentTimeMillis() - 600_000);
        Files.setLastModifiedTime(to.resolve("same.txt"), old);
        Files.setLastModifiedTime(from.resolve("same.txt"), old);

        PathUtil.copyTree(from, to);

        assertThat(Files.getLastModifiedTime(to.resolve("same.txt"))).isEqualTo(old);
    }

    /**
     * The same property with nothing set by hand: the first copy must leave the target in a state
     * the second recognises. A copy stamped with the time of copying never matched again, so every
     * resource mirror rewrote every resource on every build.
     */
    @Test
    void a_second_copy_of_an_unchanged_tree_writes_nothing(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from/nested"));
        Files.writeString(from.resolve("one.txt"), "one");
        FileTime source = FileTime.fromMillis(System.currentTimeMillis() - 600_000);
        Files.setLastModifiedTime(from.resolve("one.txt"), source);
        Path to = tmp.resolve("to");
        Path copy = to.resolve("nested/one.txt");

        PathUtil.copyTree(tmp.resolve("from"), to);
        assertThat(Files.getLastModifiedTime(copy)).isEqualTo(source);

        // Same length, same mtime, different bytes: only a skipped file still reads ONE.
        Files.writeString(copy, "ONE");
        Files.setLastModifiedTime(copy, source);
        PathUtil.copyTree(tmp.resolve("from"), to);

        assertThat(Files.readString(copy)).isEqualTo("ONE");
    }

    @Test
    void overwrite_always_stamps_the_copy_with_the_time_of_copying(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from"));
        Files.writeString(from.resolve("f.txt"), "f");
        FileTime old = FileTime.fromMillis(System.currentTimeMillis() - 600_000);
        Files.setLastModifiedTime(from.resolve("f.txt"), old);
        Path to = tmp.resolve("to");

        PathUtil.copyTree(from, to, PathUtil.Copy.OVERWRITE_ALWAYS);

        assertThat(Files.getLastModifiedTime(to.resolve("f.txt"))).isNotEqualTo(old);
    }

    @Test
    void a_differing_target_is_replaced(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from"));
        Path to = Files.createDirectories(tmp.resolve("to"));
        Files.writeString(from.resolve("f.txt"), "new-and-longer");
        Files.writeString(to.resolve("f.txt"), "old");

        PathUtil.copyTree(from, to);

        assertThat(Files.readString(to.resolve("f.txt"))).isEqualTo("new-and-longer");
    }

    @Test
    void extras_survive_by_default_and_clean_target_removes_them(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from"));
        Files.writeString(from.resolve("kept.txt"), "kept");
        Path to = Files.createDirectories(tmp.resolve("to"));
        Files.writeString(to.resolve("extra.txt"), "extra");

        PathUtil.copyTree(from, to);
        assertThat(to.resolve("extra.txt")).exists();

        PathUtil.copyTree(from, to, PathUtil.Copy.CLEAN_TARGET);
        assertThat(to.resolve("extra.txt")).doesNotExist();
        assertThat(Files.readString(to.resolve("kept.txt"))).isEqualTo("kept");
    }

    @Test
    void a_skipped_subtree_is_not_copied(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from"));
        Files.createDirectories(from.resolve(".jk-scratch"));
        Files.writeString(from.resolve(".jk-scratch/junk.txt"), "junk");
        Files.writeString(from.resolve("real.txt"), "real");
        Path to = tmp.resolve("to");

        PathUtil.copyTree(
                from,
                to,
                dir -> dir.getFileName() != null && dir.getFileName().toString().startsWith(".jk-"));

        assertThat(to.resolve("real.txt")).exists();
        assertThat(to.resolve(".jk-scratch")).doesNotExist();
    }

    @Test
    void a_symlink_is_neither_followed_nor_recreated(@TempDir Path tmp) throws IOException {
        Path from = Files.createDirectories(tmp.resolve("from"));
        Files.writeString(from.resolve("real.txt"), "real");
        Path outside = Files.createDirectories(tmp.resolve("outside"));
        Files.writeString(outside.resolve("secret.txt"), "secret");
        Symlinks.create(from.resolve("link"), outside);
        Path to = tmp.resolve("to");

        PathUtil.copyTree(from, to);

        assertThat(Files.readString(to.resolve("real.txt"))).isEqualTo("real");
        // Same reason G37 gives about deletes: a copy that follows a link writes somebody else's tree.
        assertThat(to.resolve("link/secret.txt")).doesNotExist();
    }

    /** A template in a jar is laid on disk by its names' text: the two file systems share no paths. */
    @Test
    void a_tree_in_a_zip_is_copied_to_disk(@TempDir Path tmp) throws IOException {
        Path to = tmp.resolve("to");
        try (FileSystem zip = FileSystems.newFileSystem(tmp.resolve("t.zip"), Map.of("create", "true"))) {
            Files.createDirectories(zip.getPath("/template/src/main"));
            Files.writeString(zip.getPath("/template/src/main/A.java"), "class A {}");
            assertThat(PathUtil.copyTree(zip.getPath("/template"), to)).isEqualTo(1);
        }
        assertThat(Files.readString(to.resolve("src/main/A.java"))).isEqualTo("class A {}");
    }

    /** An archive's name for a file is its UTF-8 bytes, however this JVM's locale reads them. */
    @Test
    void a_file_is_named_under_its_root_by_what_the_disk_holds(@TempDir Path tmp) {
        assertThat(PathUtil.slashedUnder(tmp, tmp.resolve("a+b %20").resolve("c.txt")))
                .isEqualTo("a+b %20/c.txt");
        assumeTrue(File.separatorChar == '/', "a Windows path is text, never bytes");
        String dir = "\u00e9t\u00e9+ %";
        Path file = PathUtil.byBytes(tmp + "/" + dir + "/donn\u00e9es.json");
        assertThat(file.toUri().getRawPath()).endsWith("%C3%A9t%C3%A9+%20%25/donn%C3%A9es.json");
        assertThat(PathUtil.resolveBytes(tmp, dir + "/donn\u00e9es.json")).isEqualTo(file);
        assertThat(PathUtil.resolveBytes(tmp.resolve("m"), "../" + dir + "/donn\u00e9es.json")
                        .normalize())
                .isEqualTo(file);
        assertThat(PathUtil.resolveBytes(tmp, file.getRoot() + "\u00e9")).isEqualTo(PathUtil.byBytes("/\u00e9"));
        assertThat(PathUtil.resolveBytes(tmp, "a/b.txt")).isEqualTo(tmp.resolve("a/b.txt"));
        for (String asRead : new String[] {"\uFFFD\uFFFDt", "\u00c3\u00a9t\u00c3\u00a9"}) {
            assertThat(PathUtil.utf8Name(tmp.relativize(file), file, asRead)).isEqualTo(dir + "/donn\u00e9es.json");
        }
        // A name in Latin-1 bytes is no UTF-8: it stays as the JVM reads it.
        Path latin = Path.of(URI.create(tmp.toUri() + "%E9.txt"));
        assertThat(PathUtil.utf8Name(tmp.relativize(latin), latin, "\u00e9.txt"))
                .isEqualTo("\u00e9.txt");
    }

    @Test
    void a_missing_source_is_a_no_op(@TempDir Path tmp) throws IOException {
        PathUtil.copyTree(tmp.resolve("absent"), tmp.resolve("to"));
        assertThat(tmp.resolve("to")).doesNotExist();
    }

    @Test
    void preserve_attributes_carries_the_mtime_relationship(@TempDir Path tmp) throws IOException {
        // A scratch checkout where jk.toml must still look older than jk-lock.toml, so freshness
        // behaves as it did in the original tree.
        Path from = Files.createDirectories(tmp.resolve("from"));
        Path older = from.resolve("jk.toml");
        Path newer = from.resolve("jk-lock.toml");
        Files.writeString(older, "manifest");
        Files.writeString(newer, "lock");
        FileTime t1 = FileTime.fromMillis(System.currentTimeMillis() - 900_000);
        FileTime t2 = FileTime.fromMillis(System.currentTimeMillis() - 300_000);
        Files.setLastModifiedTime(older, t1);
        Files.setLastModifiedTime(newer, t2);
        Path to = tmp.resolve("to");

        PathUtil.copyTree(from, to, PathUtil.Copy.PRESERVE_ATTRIBUTES);

        assertThat(Files.getLastModifiedTime(to.resolve("jk.toml"))).isEqualTo(t1);
        assertThat(Files.getLastModifiedTime(to.resolve("jk-lock.toml"))).isEqualTo(t2);
    }

    /** One file, as copyTree copies each: carried mtime, then a skip, then a rewrite once it differs. */
    @Test
    void copy_file_skips_an_identical_target_and_replaces_a_changed_one(@TempDir Path tmp) throws IOException {
        Path from = Files.writeString(tmp.resolve("a.properties"), "k=v");
        FileTime old = FileTime.fromMillis(System.currentTimeMillis() - 600_000);
        Files.setLastModifiedTime(from, old);
        Path to = tmp.resolve("b.properties");

        assertThat(PathUtil.copyFile(from, to)).isTrue();
        assertThat(Files.getLastModifiedTime(to)).isEqualTo(old);
        assertThat(PathUtil.copyFile(from, to)).isFalse();

        Files.writeString(from, "k=changed");
        assertThat(PathUtil.copyFile(from, to)).isTrue();
        assertThat(to).hasContent("k=changed");
    }
}
