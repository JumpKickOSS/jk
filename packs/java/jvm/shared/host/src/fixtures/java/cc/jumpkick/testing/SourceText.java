// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testing;

import java.io.IOException;
import java.nio.file.FileVisitResult;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.SimpleFileVisitor;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;

/**
 * Reading Java source as <em>code</em>, for the tests that enforce a house rule by scanning it.
 *
 * <p>Every such test needs the same two things and gets them wrong the same two ways. A banned
 * token named in a javadoc line is documentation, not a defect, so comments have to go first — and
 * blanking them <em>in place</em>, preserving length and newlines, is what keeps a reported line
 * number meaning something. Second, a scan that walks a source tree by hand picks its own root, and
 * a root picked from the working directory differs between a module-rooted run and a workspace
 * {@code jk test} (which is what {@link RepoRoot} exists for).
 *
 * <p>One lexer, with the string question as a parameter, is the same fact stated once: a private
 * copy per scan differs in whether it keeps string bodies and whether it preserves offsets.
 */
public final class SourceText {

    private SourceText() {}

    /**
     * Every {@code *.java} file under {@code root}, sorted, outside any {@linkplain
     * RepoRoot#otherCheckout other checkout} nested in it. An absent directory contributes none.
     */
    public static List<Path> javaUnder(Path root) throws IOException {
        if (!Files.isDirectory(root)) return List.of();
        List<Path> out = new ArrayList<>();
        Files.walkFileTree(root, new SimpleFileVisitor<>() {
            @Override
            public FileVisitResult preVisitDirectory(Path dir, BasicFileAttributes attrs) {
                return RepoRoot.otherCheckout(dir, root) ? FileVisitResult.SKIP_SUBTREE : FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFile(Path file, BasicFileAttributes attrs) {
                if (attrs.isRegularFile() && file.getFileName().toString().endsWith(".java")) out.add(file);
                return FileVisitResult.CONTINUE;
            }
        });
        out.sort(Path::compareTo);
        return List.copyOf(out);
    }

    /** {@code path} relative to {@code root}, with forward slashes on every platform. */
    public static String rel(Path root, Path path) {
        return root.relativize(path).toString().replace('\\', '/');
    }

    /**
     * {@code src} with its comments, and its string / char / text-block <em>bodies</em>, blanked.
     *
     * <p>For a scan whose target could appear inside a fixture string: an exit code in a text block
     * is some other program's exit code, and a class name inside a JSONL fixture is data.
     */
    public static String codeOnly(String src) {
        return blank(src);
    }

    private static String blank(String src) {
        int n = src.length();
        StringBuilder out = new StringBuilder(n);
        int i = 0;
        boolean line = false;
        boolean block = false;
        boolean text = false;
        boolean str = false;
        boolean chr = false;
        while (i < n) {
            char c = src.charAt(i);
            char next = i + 1 < n ? src.charAt(i + 1) : ' ';
            boolean triple = c == '"' && next == '"' && i + 2 < n && src.charAt(i + 2) == '"';
            if (line) {
                if (c == '\n') {
                    line = false;
                    out.append(c);
                } else {
                    out.append(' ');
                }
                i++;
            } else if (block) {
                if (c == '*' && next == '/') {
                    block = false;
                    out.append("  ");
                    i += 2;
                } else {
                    out.append(c == '\n' ? '\n' : ' ');
                    i++;
                }
            } else if (text) {
                if (triple) {
                    text = false;
                    out.append(" ".repeat(3));
                    i += 3;
                } else {
                    out.append(c == '\n' ? '\n' : ' ');
                    i++;
                }
            } else if (str || chr) {
                if (c == '\\') {
                    out.append(" ".repeat(Math.min(2, n - i)));
                    i += 2;
                } else {
                    if (str && c == '"') str = false;
                    if (chr && c == '\'') chr = false;
                    out.append(' ');
                    i++;
                }
            } else if (c == '/' && next == '/') {
                line = true;
                out.append("  ");
                i += 2;
            } else if (c == '/' && next == '*') {
                block = true;
                out.append("  ");
                i += 2;
            } else if (triple) {
                text = true;
                out.append(" ".repeat(3));
                i += 3;
            } else if (c == '"' || c == '\'') {
                if (c == '"') str = true;
                else chr = true;
                out.append(' ');
                i++;
            } else {
                out.append(c);
                i++;
            }
        }
        return out.toString();
    }
}
