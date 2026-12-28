// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** Class files kept among a member's resources (classgraph's test fixtures) are laid out as any resource is. */
class LaidClassFilesTest {

    @ParameterizedTest
    @CsvSource({"false, false", "false, true", "true, false", "true, true"})
    void aClassAmongTheResourcesSurvivesEveryCompile(boolean processors, boolean state, @TempDir Path dir)
            throws Exception {
        Path member = dir.resolve("m");
        Path source = member.resolve("src/p/A.java");
        Path kept = member.resolve("res/p/Kept.class");
        Path text = member.resolve("res/p/kept.txt");
        for (Path p : List.of(source, kept)) Files.createDirectories(p.getParent());
        Files.writeString(source, "package p;\n\npublic class A {}\n");
        Files.writeString(kept, "as written");
        Files.writeString(text, "text");
        List<Object> inputs = J.list(
                J.obj("role", "source", "path", source.toString()),
                J.obj("role", "resource", "path", kept.toString()),
                J.obj("role", "resource", "path", text.toString()));
        if (processors) {
            Path path = Files.createDirectories(dir.resolve("processors"));
            inputs.add(J.obj("role", "processorpath", "path", path.toString()));
        }
        Path classes = dir.resolve("out/classes");
        Map<String, Object> params = J.obj(
                "exec",
                "e1",
                "cwd",
                member.toString(),
                "inputs",
                inputs,
                "outputs",
                J.list(J.obj("name", "classes", "path", classes.toString(), "kind", "dir")));
        if (state) params.put("stateDir", dir.resolve("state").toString());
        Rpc rpc = new Rpc(
                InputStream.nullInputStream(),
                new ByteArrayOutputStream(),
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        PackWorkerMain worker = new PackWorkerMain(rpc, PackWorkerMain.POOL_JAVAC);

        for (String body : List.of("{}", "{ int n; }")) {
            Files.writeString(source, "package p;\n\npublic class A " + body + "\n");
            PackWorkerMain.Outcome o = worker.compile(
                    new PackWorkerMain.Exec(rpc, "e1", params), J.obj("op", "compile", "resourceRoots", J.list("res")));
            assertThat(o.status()).isEqualTo("succeeded");
            assertThat(classes.resolve("p/A.class")).exists();
            assertThat(classes.resolve("p/kept.txt")).hasContent("text");
            assertThat(classes.resolve("p/Kept.class")).hasContent("as written");
        }
    }
}
