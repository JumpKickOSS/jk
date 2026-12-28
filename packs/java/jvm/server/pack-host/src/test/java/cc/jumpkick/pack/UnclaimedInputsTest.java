// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** An input the worker finds under none of the plan's roots fails its action, naming the file: it is never left out. */
class UnclaimedInputsTest {

    @TempDir
    Path dir;

    private final ByteArrayOutputStream events = new ByteArrayOutputStream();

    @Test
    void aResourceUnderNoRootFails() throws Exception {
        PackWorkerMain.Exec x = given("resource", "res/a.txt", "stray/b.txt");
        Path classes = dir.resolve("classes");

        assertThatThrownBy(() ->
                        PackWorkerMain.copyResources(x, J.obj("resourceRoots", J.list("res")), classes, f -> true))
                .isInstanceOf(IOException.class)
                .hasMessageContaining(dir.resolve("stray/b.txt").toString())
                .hasMessageContaining("[res]");
        PackWorkerMain.copyResources(
                x, J.obj("resourceRoots", J.list("res"), "rootFiles", J.list("stray/b.txt")), classes, f -> true);
        assertThat(classes.resolve("a.txt")).exists();
        assertThat(classes.resolve("stray/b.txt")).exists();
    }

    @Test
    void aSourceTemplateUnderNoTemplateFails() throws Exception {
        PackWorkerMain.Exec x = given("template", "tpl/A.java", "stray/B.java");

        PackWorkerMain.Outcome o =
                SourceTemplates.run(x, J.obj("templates", J.list(J.obj("from", "tpl")), "delimiters", J.list("${*}")));

        assertThat(o.status()).isEqualTo("failed");
        assertThat(events.toString(StandardCharsets.UTF_8)).contains("B.java").doesNotContain("A.java");
    }

    /** An execution in the directory whose inputs are {@code files}, written there. */
    private PackWorkerMain.Exec given(String role, String... files) throws IOException {
        Object[] inputs = new Object[files.length];
        for (int i = 0; i < files.length; i++) {
            Path file = dir.resolve(files[i]);
            Files.createDirectories(file.getParent());
            Files.writeString(file, "x");
            inputs[i] = J.obj("role", role, "path", file.toString());
        }
        Map<String, Object> params = J.obj(
                "cwd",
                dir.toString(),
                "inputs",
                J.list(inputs),
                "outputs",
                J.list(J.obj("name", "java", "path", dir.resolve("generated").toString(), "kind", "dir")));
        Rpc rpc = new Rpc(
                InputStream.nullInputStream(),
                events,
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        return new PackWorkerMain.Exec(rpc, "e1", params);
    }
}
