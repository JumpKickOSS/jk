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
import java.util.ArrayList;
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

    /** jvm-args names an agent by its module; the plan makes its jar an input and the run its path. */
    @Test
    void anArgumentNamesAJarOfTheTestsClasspath() {
        List<String> args = List.of("-javaagent:${jar:org.jmockit:jmockit}=x", "-Xss1m");
        List<Resolutions.Pkg> packages =
                List.of(new Resolutions.Pkg("maven:org.jmockit:jmockit", "1.49", "", "", null, null, "", 0, null));
        List<Object> ins = new ArrayList<>();
        StepJvmArgs.jars(ins, out, args, packages);
        assertThat(ins)
                .containsExactly(J.obj(
                        "role",
                        StepJvmArgs.ROLE_JAR,
                        "name",
                        "org.jmockit:jmockit",
                        "package",
                        "maven:org.jmockit:jmockit",
                        "version",
                        "1.49"));
        PackWorkerMain.Exec x = exec(J.obj(
                "role",
                StepJvmArgs.ROLE_JAR,
                "name",
                "org.jmockit:jmockit",
                "path",
                out.resolve("j.jar").toString()));
        assertThat(StepJvmArgs.after(J.obj("jvmArgs", args), x, List.of(), out))
                .containsExactly("-javaagent:" + out.resolve("j.jar") + "=x", "-Xss1m");
        assertThatThrownBy(() -> StepJvmArgs.jars(new ArrayList<>(), out, args, List.of()))
                .isInstanceOfSatisfying(
                        StepJvmArgs.NoSuchJar.class, e -> assertThat(e.file).isEqualTo(out.resolve("jk.toml")))
                .hasMessage(
                        "[java.test] jvm-args names ${jar:org.jmockit:jmockit}, and org.jmockit:jmockit is not on the"
                                + " tests' runtime class path: jk add org.jmockit:jmockit --test, or name one that is");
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
        return exec(
                J.obj("role", Plugins.ROLE_TEST_CLASSPATH, "name", "classpath", "path", out.toString()),
                J.obj("role", Plugins.ROLE_TEST_JVM_ARGS, "name", "jvm.args", "path", out.toString()));
    }

    private static PackWorkerMain.Exec exec(Object... inputs) {
        return new PackWorkerMain.Exec(
                new Rpc(
                        InputStream.nullInputStream(),
                        new ByteArrayOutputStream(),
                        new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8)),
                "e1",
                J.obj("inputs", List.of(inputs)));
    }
}
