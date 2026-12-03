// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import java.io.IOException;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/**
 * The files the tree lane's text rules read, for the lane's key: the same walk, so a file the rules
 * read is a file the key covers ({@code .jk/} and a {@code target} package under {@code src/}
 * included) and nothing the rules skip moves it.
 */
public final class TreeCorpus {

    private TreeCorpus() {}

    /** One corpus file. */
    @FunctionalInterface
    public interface Visit {
        void visit(String rel, Path file, BasicFileAttributes attrs) throws IOException;
    }

    /** Visit every corpus file under {@code root} with its {@code /}-separated relative path. */
    public static void walk(Path root, Visit visit) throws IOException {
        TextFiles.walk(root, visit::visit);
    }

    /**
     * One walk of the corpus: every regular file in the directories it entered (absolute, with the
     * attributes the walk read: the corpus, and beside it the binaries and oversized files a text
     * rule skips but another rule may read, such as an {@code api} rule's baseline jar) and every
     * directory it entered, each with the names of the child directories it skipped. A file added
     * or removed changes the names some entered directory holds, less its skipped ones, so the files
     * and those listings together cover what the rules could read of the tree.
     */
    public record Scan(Map<Path, BasicFileAttributes> files, Map<Path, List<String>> dirs) {}

    /** {@link Scan} of the tree under {@code root}, as the corpus walk sees it. */
    public static Scan scan(Path root) throws IOException {
        Map<Path, BasicFileAttributes> files = new TreeMap<>();
        Map<Path, List<String>> dirs = new TreeMap<>();
        TextFiles.walk(
                root,
                (rel, file, attrs) -> files.put(file.toAbsolutePath().normalize(), attrs),
                new TextFiles.DirVisit() {
                    @Override
                    public void entered(Path dir) {
                        dirs.computeIfAbsent(dir.toAbsolutePath().normalize(), k -> new ArrayList<>());
                    }

                    @Override
                    public void left(Path file, BasicFileAttributes attrs) {
                        files.put(file.toAbsolutePath().normalize(), attrs);
                    }

                    @Override
                    public void skipped(Path dir) {
                        Path abs = dir.toAbsolutePath().normalize();
                        if (abs.getParent() == null || abs.getFileName() == null) return;
                        dirs.computeIfAbsent(abs.getParent(), k -> new ArrayList<>())
                                .add(abs.getFileName().toString());
                    }
                });
        return new Scan(files, dirs);
    }
}
