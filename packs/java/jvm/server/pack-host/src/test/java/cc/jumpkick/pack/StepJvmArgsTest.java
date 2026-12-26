// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What a plugin step's files hand a test JVM, whichever machine wrote them. */
class StepJvmArgsTest {

    @TempDir
    Path out;

    /** IntelliJ's test environment restored where the distribution lies elsewhere leads there. */
    @Test
    void aToolALineNamesIsWhereThisMachineHasIt() throws Exception {
        Files.writeString(out.resolve("classpath"), "${extra:intellij-ide}/plugins/todo/lib/todo.jar\n\n/abs/x.jar\n");
        Files.writeString(
                out.resolve("jvm.args"),
                "-Xbootclasspath/a:${extra:intellij-ide}/lib/nio-fs.jar\n-Dide.system=${test.tmp}/system\n");
        PackWorkerMain.Exec x = exec();
        Map<String, Object> here = tools("/here/ide", "one").into();

        assertThat(StepJvmArgs.classpath(x, here)).containsExactly("/here/ide/plugins/todo/lib/todo.jar", "/abs/x.jar");
        assertThat(StepJvmArgs.after(here, x, List.of(), Path.of("/run")))
                .containsExactly("-Dmine=1", "-Xbootclasspath/a:/here/ide/lib/nio-fs.jar", "-Dide.system=/run/system");
        assertThatThrownBy(() -> StepJvmArgs.classpath(x, J.obj()))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("intellij-ide");
    }

    /** The files no longer say which distribution they name, so the test action's key does, by content alone. */
    @Test
    void theToolsAreKeyedByContentAndNeverByPlace() {
        String one = tools("/here/ide", "one").tools().token();
        assertThat(one).isNotNull();
        assertThat(tools("/there/ide", "one").tools().token()).isEqualTo(one);
        assertThat(tools("/here/ide", "two").tools().token()).isNotEqualTo(one);
        assertThat(new StepJvmArgs.Tools().token()).isNull();
    }

    private record Fed(StepJvmArgs.Tools tools) {
        Map<String, Object> into() {
            return J.obj("jvmArgs", List.of("-Dmine=1"), StepJvmArgs.SPEC, tools.spec());
        }
    }

    private static Fed tools(String path, String digest) {
        StepJvmArgs.Tools tools = new StepJvmArgs.Tools();
        tools.add(
                Map.of("intellij-ide", path),
                List.of("repositories=x", Plugins.TOOL + "intellij-ide=" + digest, "location=" + path));
        return new Fed(tools);
    }

    private PackWorkerMain.Exec exec() {
        List<Object> inputs = List.of(
                J.obj("role", Plugins.ROLE_TEST_CLASSPATH, "name", "classpath", "path", out.toString()),
                J.obj("role", Plugins.ROLE_TEST_JVM_ARGS, "name", "jvm.args", "path", out.toString()));
        return new PackWorkerMain.Exec(
                new Rpc(
                        InputStream.nullInputStream(),
                        new ByteArrayOutputStream(),
                        new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8)),
                "e1",
                J.obj("inputs", inputs));
    }
}
