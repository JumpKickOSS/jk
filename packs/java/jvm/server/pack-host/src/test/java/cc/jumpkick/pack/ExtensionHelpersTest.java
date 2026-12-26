// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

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
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * An annotation processor of a sibling member calls helpers in others: {@code proc} runs on {@code
 * helper}, which runs on {@code deep}; {@code plain} is an ordinary library the app reads too.
 */
class ExtensionHelpersTest {

    @TempDir
    Path dir;

    private static final List<String> IDS = List.of("deep", "helper", "proc", "plain", "app");

    @Test
    void thePlanNamesWhatEachSiblingOnTheClasspathRunsOn() throws Exception {
        Map<String, Object> compile = compile("app");
        Map<String, Object> jar = J.obj("id", "app:java:jar", "inputs", J.list());
        ExtensionHelpers.plan(members(), new ArrayList<>(List.of(compile, jar)));
        assertThat(spec(compile).get(ExtensionHelpers.SPEC))
                .isEqualTo(Map.of(
                        "proc:java:compile", List.of("helper:java:compile"),
                        "helper:java:compile", List.of("deep:java:compile")));
        assertThat(jar).doesNotContainKey("run");
    }

    /** What the compile says it read of the siblings' content, by what one of them registers. */
    @ParameterizedTest
    @CsvSource({
        "proc,META-INF/services/javax.annotation.processing.Processor,'helper:java:compile,deep:java:compile'",
        "helper,META-INF/services/com.sun.source.util.Plugin,deep:java:compile",
        "deep,META-INF/services/javax.annotation.processing.Processor,",
        "plain,META-INF/services/javax.annotation.processing.Processor,",
        "proc,META-INF/services/java.sql.Driver,",
    })
    void aCompileReportsTheTreesAnExtensionCallsInto(String member, String service, String read) throws Exception {
        Map<String, Object> compile = compile("app");
        ExtensionHelpers.plan(members(), new ArrayList<>(List.of(compile)));
        List<Object> inputs = new ArrayList<>();
        for (Map<String, Object> in : J.maps(compile, "inputs")) {
            Path tree = Files.createDirectories(
                    dir.resolve("out").resolve(J.str(in, "name", "").replace(':', '_')));
            inputs.add(J.obj("role", "classpath", "name", J.str(in, "name"), "path", tree.toString()));
        }
        Path registered = dir.resolve("out").resolve(member + "_java_compile").resolve(service);
        Files.createDirectories(registered.getParent());
        Files.writeString(registered, "p.P\n");
        PackWorkerMain.Exec x = new PackWorkerMain.Exec(
                new Rpc(
                        InputStream.nullInputStream(),
                        new ByteArrayOutputStream(),
                        new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8)),
                "e1",
                J.obj("inputs", inputs));

        ExtensionHelpers.report(x, spec(compile), false);

        if (read == null) assertThat(x.reads).isNull();
        else assertThat(x.reads).isEqualTo(Map.of("inputs", List.of(read.split(","))));
    }

    private Members members() throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = new ArrayList<>();
        for (String id : IDS) workspace.add(J.obj("member", id, "name", id, "packs", List.of("java")));
        for (String id : IDS) {
            Path d = Files.createDirectories(dir.resolve(id));
            String deps =
                    switch (id) {
                        case "helper" -> "deep.workspace = true\n";
                        case "proc" -> "helper.workspace = true\n";
                        case "app" -> "proc.workspace = true\nplain.workspace = true\n";
                        default -> "";
                    };
            Files.writeString(
                    d.resolve("jk.toml"),
                    "name = \"" + id + "\"\n[java]\nversion = 25\ngroup = \"g\"\n[java.dependencies]\n" + deps);
            Map<String, Object> r =
                    members.read(J.obj("member", id, "dir", d.toString(), "version", "1.0", "workspace", workspace));
            assertThat(J.maps(r, "diagnostics")).isEmpty();
        }
        return members;
    }

    /** The app's compile as a plan has it: every sibling it reaches, by interface. */
    private static Map<String, Object> compile(String member) {
        List<Object> inputs = new ArrayList<>();
        for (String id : List.of("proc", "helper", "deep", "plain")) {
            inputs.add(J.obj(
                    "role",
                    "classpath",
                    "name",
                    id + ":java:compile",
                    "action",
                    id + ":java:compile",
                    "output",
                    "classes",
                    "interface",
                    true));
        }
        return J.obj(
                "id",
                member + ":java:compile",
                "inputs",
                inputs,
                "run",
                J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", J.obj("op", "compile"))));
    }

    private static Map<String, Object> spec(Map<String, Object> action) {
        return J.map(J.map(J.map(action, "run"), "worker"), "spec");
    }
}
