// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.Request;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.schema.Lane;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Arrays;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TextFilesTest {

    @Test
    void a_file_over_the_size_cap_is_outside_the_corpus(@TempDir Path root) throws IOException {
        Files.createDirectories(root.resolve("src"));
        Files.writeString(root.resolve("src/Small.java"), "class Small {}\n");
        byte[] big = new byte[(int) TextFiles.MAX_BYTES + 1];
        Arrays.fill(big, (byte) 'x');
        Files.write(root.resolve("src/model.json"), big);
        byte[] atCap = new byte[(int) TextFiles.MAX_BYTES];
        Arrays.fill(atCap, (byte) 'y');
        Files.write(root.resolve("src/at-cap.txt"), atCap);
        assertThat(TextFiles.corpus(root))
                .extracting(TextFiles.Entry::rel)
                .containsExactly("src/Small.java", "src/at-cap.txt");
    }

    /** A video under the size cap is still a binary: its extension keeps the walk from reading it. */
    @Test
    void media_under_the_size_cap_is_outside_the_corpus(@TempDir Path root) throws IOException {
        Files.createDirectories(root.resolve("hosting/public"));
        Files.writeString(root.resolve("hosting/public/index.html"), "<p>jk</p>\n");
        for (String name : List.of("demo.webm", "demo.mp4", "clip.mov", "beep.mp3", "beep.wav", "beep.ogg")) {
            Files.writeString(root.resolve("hosting/public").resolve(name), "no NUL in the first bytes\n");
        }
        assertThat(TextFiles.corpus(root))
                .extracting(TextFiles.Entry::rel)
                .containsExactly("hosting/public/index.html");
    }

    /** A linked git worktree has a {@code .git} pointer file where a checkout has a directory. */
    @Test
    void a_git_pointer_file_is_outside_the_corpus_like_the_directory(@TempDir Path root) throws IOException {
        Files.createDirectories(root.resolve("src"));
        Files.writeString(root.resolve("src/Small.java"), "class Small {}\n");
        Files.writeString(root.resolve(".git"), "gitdir: /somewhere/.git/worktrees/feature-branch\n");
        assertThat(TextFiles.corpus(root)).extracting(TextFiles.Entry::rel).containsExactly("src/Small.java");
    }

    /** VS Code's test cache holds downloaded editors and extensions, never this tree's source. */
    @Test
    void the_vscode_test_cache_is_outside_the_corpus(@TempDir Path root) throws IOException {
        Files.createDirectories(root.resolve("clients/vscode/.vscode-test/run/extensions/x"));
        Files.writeString(
                root.resolve("clients/vscode/.vscode-test/run/extensions/x/readme.md"), "a downloaded extension\n");
        Files.createDirectories(root.resolve("clients/vscode/src"));
        Files.writeString(root.resolve("clients/vscode/src/extension.ts"), "export {};\n");
        assertThat(TextFiles.corpus(root))
                .extracting(TextFiles.Entry::rel)
                .containsExactly("clients/vscode/src/extension.ts");
    }

    @Test
    void a_nul_byte_marks_a_file_binary_before_it_is_decoded(@TempDir Path root) throws IOException {
        Path text = root.resolve("Ok.java");
        Files.writeString(text, "class Ok { String s = \"héllo\"; }\n");
        Path binary = root.resolve("model.dat");
        byte[] bytes = new byte[4096];
        Arrays.fill(bytes, (byte) 'a');
        bytes[100] = 0;
        Files.write(binary, bytes);
        Path invalid = root.resolve("latin1.txt");
        Files.write(invalid, new byte[] {(byte) 'c', (byte) 'a', (byte) 0xE9});
        assertThat(TextFiles.read(text)).isEqualTo("class Ok { String s = \"héllo\"; }\n");
        assertThat(TextFiles.read(binary)).isNull();
        assertThat(TextFiles.read(invalid)).as("not UTF-8 either").isNull();
        assertThat(TextFiles.sniff(Arrays.copyOf(bytes, TextFiles.SNIFF_BYTES))).isFalse();
        assertThat(TextFiles.sniff("plain".getBytes(StandardCharsets.UTF_8))).isTrue();
    }

    /** Within a request the lanes read one walk: a module's corpus is its part of the root's. */
    @Test
    void a_module_s_corpus_is_read_from_the_root_s(@TempDir Path dir) throws Exception {
        Path root = dir.toAbsolutePath().normalize();
        Path app = Files.createDirectories(root.resolve("app/src/main/java/p"));
        Files.writeString(app.resolve("A.java"), "class A {}");
        Files.writeString(root.resolve("app/jk.toml"), "name = \"app\"");
        Files.writeString(root.resolve("README.md"), "x");
        Path module = root.resolve("app");
        EvalContext ctx = new EvalContext(
                Lane.TREE, root, "", null, List.of(module), () -> FactsIndex.EMPTY, () -> null, List::of);
        List<TextFiles.Entry> own = TextFiles.corpus(module);
        Request.of(1, new IoLedger()).call(() -> {
            TreeCorpus.scan(root);
            assertThat(TextFiles.corpus(ctx, module)).isEqualTo(own).isNotEmpty();
            assertThat(TextFiles.corpus(ctx, root)).isEqualTo(TextFiles.corpus(root));
            // Another lane of the request walks nothing: a file written since is not of this run.
            Files.writeString(app.resolve("Late.java"), "class Late {}");
            EvalContext next = new EvalContext(
                    Lane.TREE, root, "", null, List.of(module), () -> FactsIndex.EMPTY, () -> null, List::of);
            assertThat(TextFiles.corpus(next, module)).isEqualTo(own);
            return "";
        });
    }
}
