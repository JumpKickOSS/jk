// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.format;

import static org.assertj.core.api.Assertions.assertThat;

import com.diffplug.spotless.Formatter;
import com.diffplug.spotless.LineEnding;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.List;
import org.junit.jupiter.api.Assumptions;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;

/** A formatted file is written whole and only over the bytes it was formatted from. */
class CodeFormatterCommitTest {

    private static byte[] utf8(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }

    @Test
    void an_edit_saved_during_the_run_is_kept(@TempDir Path dir) throws Exception {
        Path file = Files.writeString(dir.resolve("A.java"), "class  A {}\n");
        CodeFormatter.FileResult decided = new CodeFormatter.FileResult(
                file.toFile(), "changed", null, utf8("class A {}\n"), "k", utf8("class  A {}\n"));
        Files.writeString(file, "class  A { int saved; }\n");

        CodeFormatter.FileResult r = CodeFormatter.commit(decided, null);

        assertThat(r.status()).isEqualTo("error");
        assertThat(file).hasContent("class  A { int saved; }");
    }

    @Test
    void an_unchanged_file_is_replaced_with_its_formatted_bytes_and_keeps_its_mode(@TempDir Path dir) throws Exception {
        Path file = Files.writeString(dir.resolve("A.java"), "class  A {}\n");
        boolean posix = Files.getFileStore(file).supportsFileAttributeView("posix");
        Assumptions.assumeTrue(posix);
        Files.setPosixFilePermissions(file, PosixFilePermissions.fromString("rw-r--r--"));
        CodeFormatter.FileResult decided = new CodeFormatter.FileResult(
                file.toFile(), "changed", null, utf8("class A {}\n"), "k", utf8("class  A {}\n"));

        assertThat(CodeFormatter.commit(decided, null).status()).isEqualTo("changed");
        assertThat(file).hasContent("class A {}");
        assertThat(PosixFilePermissions.toString(Files.getPosixFilePermissions(file)))
                .isEqualTo("rw-r--r--");
        try (var left = Files.list(dir)) {
            assertThat(left).as("no temporary file is left beside it").containsExactly(file);
        }
    }

    /** The shortener rewrites this file, so decoding it with replacements would write U+FFFD. */
    @Test
    void a_source_that_is_not_utf8_is_refused_and_keeps_its_bytes(@TempDir Path dir) throws Exception {
        byte[] latin = "class C {\n    // caf\u00e9\n    java.util.List<String> xs;\n}\n"
                .getBytes(StandardCharsets.ISO_8859_1);
        for (CodeFormatter.Kind kind : List.of(CodeFormatter.Kind.JAVA, CodeFormatter.Kind.GROOVY)) {
            Path file = Files.write(dir.resolve(kind + ".src"), latin);
            CodeFormatter.FileResult r = formatted(kind, file);

            assertThat(r.status()).isEqualTo("error");
            assertThat(r.msg()).contains("not UTF-8");
            assertThat(CodeFormatter.commit(r, null).bytes()).isNull();
            assertThat(file).hasBinaryContent(latin);
        }
    }

    @Test
    void a_utf8_source_is_shortened_with_every_character_kept(@TempDir Path dir) throws Exception {
        Path file = Files.writeString(
                dir.resolve("C.java"), "class C {\n    // caf\u00e9 \ud83d\ude00\n    java.util.List<String> xs;\n}\n");

        assertThat(CodeFormatter.commit(formatted(CodeFormatter.Kind.JAVA, file), null)
                        .status())
                .isEqualTo("changed");
        assertThat(Files.readString(file)).contains("// caf\u00e9 \ud83d\ude00\n", "    List<String> xs;");
    }

    /** A git that checks out CRLF gives every file that ending: it is the file's own, and no finding. */
    @ParameterizedTest
    @EnumSource(CodeFormatter.Kind.class)
    void a_file_keeps_its_own_line_ending(CodeFormatter.Kind kind, @TempDir Path dir) throws Exception {
        Path clean = Files.writeString(dir.resolve("clean"), "class C {\r\n  // x\r\n}\r\n");
        assertThat(formatted(kind, clean).status()).isEqualTo("clean");
    }

    @Test
    void a_rewritten_file_keeps_its_line_ending_and_a_mixed_one_gets_the_commoner(@TempDir Path dir) throws Exception {
        for (String[] c : new String[][] {
            {"class C {\r\n    java.util.List<String> xs;\r\n}\r\n", "\r\n"},
            {"class C {\r\n    int a;\n    int b;\r\n}\r\n", "\r\n"},
            {"class C {\r\n    int a;\r\n    int b;\n}\n", "\n"},
        }) {
            Path file = Files.writeString(dir.resolve("C.java"), c[0]);
            CodeFormatter.FileResult r = CodeFormatter.commit(formatted(CodeFormatter.Kind.JAVA, file), null);

            assertThat(r.status()).isEqualTo("changed");
            String written = Files.readString(file);
            assertThat(written.replace(c[1], "")).doesNotContain("\n", "\r");
        }
    }

    @Test
    void a_read_only_file_is_refused(@TempDir Path dir) throws Exception {
        Path file = Files.writeString(dir.resolve("A.java"), "class  A {}\n");
        Assumptions.assumeTrue(file.toFile().setWritable(false) && !Files.isWritable(file));
        CodeFormatter.FileResult decided = new CodeFormatter.FileResult(
                file.toFile(), "changed", null, utf8("class A {}\n"), "k", utf8("class  A {}\n"));

        CodeFormatter.FileResult r = CodeFormatter.commit(decided, null);

        assertThat(r.status()).isEqualTo("error");
        assertThat(r.msg()).contains("read-only");
        assertThat(file).hasContent("class  A {}");
        try (var left = Files.list(dir)) {
            assertThat(left).containsExactly(file);
        }
    }

    private static CodeFormatter.FileResult formatted(CodeFormatter.Kind kind, Path file) throws Exception {
        try (Formatter fmt = Formatter.builder()
                .lineEndingsPolicy(LineEnding.UNIX.createPolicy())
                .encoding(StandardCharsets.UTF_8)
                .steps(List.of())
                .build()) {
            return CodeFormatter.formatOne(
                    new CodeFormatter.FileRef(kind, file.toFile()),
                    fmt,
                    new CodeFormatter.Spec(),
                    null,
                    TypeIndex::jdkOnly);
        }
    }
}
