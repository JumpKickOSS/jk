// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What annotation processors read past the compiler, found for the key and watched by the worker. */
class ProcessorFilesTest {

    private static final String LOMBOK = "maven:org.projectlombok:lombok";

    @TempDir
    Path dir;

    private Path write(String rel, String text) throws IOException {
        Path f = dir.resolve(rel);
        Files.createDirectories(f.getParent());
        return Files.writeString(f, text);
    }

    private Members.Member member() throws IOException {
        write("ws/m/jk.toml", "name = \"m\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\nversion = 25\n");
        write("ws/m/src/main/java/a/A.java", "package a;\n\nclass A {}\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", "m", "dir", dir.resolve("ws/m").toString()));
        return members.get("m");
    }

    private static Map<String, Object> action(String op, boolean discovers, List<Object> args, Object... inputs) {
        return J.obj(
                "kind",
                Planner.KIND_COMPILE,
                "inputs",
                J.list(inputs),
                "key",
                Planner.key("code"),
                "run",
                J.obj("worker", J.obj("spec", J.obj("op", op, "discoverProcessors", discovers, "args", args))));
    }

    private static Object source() {
        return J.obj("role", "source", "glob", "src/main/java/**/*.java");
    }

    private static Object lombok(String role) {
        return J.obj("role", role, "package", LOMBOK + ":jar:", "version", "1");
    }

    private static Planner.Picked picked() {
        return new Planner.Picked(TestPick.of(Map.of()), new ArrayList<>());
    }

    private static String keyed(Map<String, Object> action) {
        for (Map<String, Object> k : J.maps(J.map(action, "key"), "material")) {
            if (ProcessorFiles.KEY.equals(k.get("name"))) return J.str(k, "value", "");
        }
        return "";
    }

    private static Map<String, Object> spec(Map<String, Object> action) {
        return J.map(J.map(J.map(action, "run"), "worker"), "spec");
    }

    /** The compiles that run javac's processors are keyed on Lombok's configuration, whoever compiles; no other. */
    @Test
    void eachCompileThatRunsLombokIsKeyedOnItsConfiguration() throws Exception {
        Members.Member m = member();
        write("ws/m/src/main/java/a/lombok.config", "a = b\n");
        write("ws/lombok.config", "config.stopBubbling = true\n");
        write("lombok.config", "past the stop\n");
        List<Object> none = List.of();
        List<Map<String, Object>> keyed = List.of(
                action("compile", false, none, source(), lombok("processorpath")),
                action("compile", true, none, source(), lombok("classpath")),
                action(Langs.OP_GROOVYC, true, none, source(), lombok("classpath")));
        List<Map<String, Object>> not = List.of(
                action("compile", false, none, source(), lombok("classpath")),
                action("compile", true, none, source()),
                action(Langs.OP_KOTLINC, true, none, source(), lombok("classpath")));
        Planner.Picked picked = picked();

        ProcessorFiles.into(m, new ArrayList<>(not), picked);

        assertThat(picked.readFiles)
                .as("a compile without Lombok looks for nothing")
                .isEmpty();
        assertThat(not).allSatisfy(a -> {
            assertThat(keyed(a)).isEmpty();
            assertThat(spec(a)).doesNotContainKey(ProcessorFiles.KEY);
        });

        ProcessorFiles.into(m, new ArrayList<>(keyed), picked);

        assertThat(keyed)
                .allSatisfy(a -> assertThat(keyed(a).lines().map(l -> l.split(" ")[0]))
                        .containsExactly("m/src/main/java/a/lombok.config", "lombok.config"));
        assertThat(picked.readDigests.keySet())
                .containsExactlyInAnyOrder(
                        dir.resolve("ws/m/src/main/java/a/lombok.config").toString(),
                        dir.resolve("ws/lombok.config").toString());
        assertThat(picked.readFiles)
                .as("a file that is not there is looked for again")
                .contains(dir.resolve("ws/m/lombok.config").toString())
                .doesNotContain(dir.resolve("lombok.config").toString());
    }

    @Test
    void anImportIsFollowedFromTheFileThatNamesIt() {
        Path from = dir.resolve("a/lombok.config");

        assertThat(ProcessorFiles.imports("# import no\n  import ../b.config \r\nimport c.jar!d/e.config\nk = v\n"))
                .containsExactly("../b.config", "c.jar!d/e.config");
        assertThat(ProcessorFiles.imported(from, "../b.config")).isEqualTo(dir.resolve("b.config"));
        assertThat(ProcessorFiles.imported(from, "c.jar!d/e.config")).isEqualTo(dir.resolve("a/c.jar"));
        assertThat(ProcessorFiles.imported(from, "~/x.config"))
                .isEqualTo(Path.of(System.getProperty("user.home"), "x.config"));
        String set = System.getenv().keySet().stream()
                .filter(n -> n.equalsIgnoreCase("PATH"))
                .findFirst()
                .orElseThrow();
        assertThat(ProcessorFiles.expanded("a<" + set + ">b<JK_TEST_NOT_SET>"))
                .isEqualTo("a" + System.getenv(set) + "b<JK_TEST_NOT_SET>");
    }

    @Test
    void theLastWordOnTheStopCounts() {
        String key = "config.stopBubbling";
        assertThat(ProcessorFiles.stops("config.stopBubbling = true\n", key)).isTrue();
        assertThat(ProcessorFiles.stops("CONFIG.stopbubbling=TRUE\r\na = b", key))
                .isTrue();
        assertThat(ProcessorFiles.stops("config.stopBubbling = true\nclear config.stopBubbling\n", key))
                .isFalse();
        assertThat(ProcessorFiles.stops("# config.stopBubbling = true\n", key)).isFalse();
    }

    /** Files that import each other are read once each. */
    @Test
    void aCircleOfImportsEnds() throws Exception {
        write("ws/m/src/main/java/lombok.config", "import other.config\n");
        write("ws/m/src/main/java/other.config", "import lombok.config\n");
        Map<String, Object> a = action("compile", false, List.of(), source(), lombok("processorpath"));

        ProcessorFiles.into(member(), new ArrayList<>(List.of(a)), picked());

        assertThat(keyed(a).lines()).hasSize(2);
    }

    /** A processor's option that names a file or a directory: its content is keyed, not only its name. */
    @Test
    void whatAnOptionNamesIsKeyedByContent() throws Exception {
        Path stubs = write("ws/the stubs/a.astub", "1").getParent();
        Path lone = write("elsewhere/b.astub", "1");
        List<Object> args = List.of(
                "-Astubs=" + stubs + File.pathSeparator + lone,
                "-Aproject=" + dir.resolve("ws"),
                "-Aout=" + dir.resolve("ws/target/x"),
                "-Amode=fast",
                "-Xlint:all");
        Members.Member m = member();
        Map<String, Object> before = action("compile", false, args, source());
        Planner.Picked picked = picked();
        ProcessorFiles.into(m, new ArrayList<>(List.of(before)), picked);

        assertThat(keyed(before).lines()).hasSize(2);
        assertThat(picked.readTrees).containsExactly(stubs.toString());
        assertThat(picked.readDigests)
                .containsOnlyKeys(lone.toString(), stubs.resolve("a.astub").toString());

        write("ws/the stubs/a.astub", "2");
        Map<String, Object> after = action("compile", false, args, source());
        ProcessorFiles.into(m, new ArrayList<>(List.of(after)), picked());
        assertThat(keyed(after)).isNotEqualTo(keyed(before));
    }

    /** The state of a compile with other files goes; the result of one under which they moved is not kept. */
    @Test
    void theWorkerStartsOverAndSaysWhatMoved() throws Exception {
        Path config = write("ws/lombok.config", "a = b\n");
        Members.Member m = member();
        Path state = Files.createDirectories(dir.resolve("state"));
        Files.writeString(state.resolve("analysis"), "of no configuration");
        Map<String, Object> a = action("compile", false, List.of(), source(), lombok("processorpath"));
        ProcessorFiles.into(m, new ArrayList<>(List.of(a)), picked());

        assertThat(ProcessorFiles.startOver(spec(a), state)).isTrue();
        assertThat(state.resolve("analysis")).doesNotExist();
        Files.writeString(state.resolve("analysis"), "of this one");
        assertThat(ProcessorFiles.startOver(spec(a), state)).isFalse();
        assertThat(state.resolve("analysis")).exists();
        assertThat(ProcessorFiles.moved(spec(a), state)).isNull();

        Files.writeString(config, "a = c\n");
        assertThat(ProcessorFiles.moved(spec(a), state)).contains("changed while they ran");
        assertThat(state).doesNotExist();

        Files.createDirectories(state);
        assertThat(ProcessorFiles.startOver(Map.of(), state))
                .as("a first compile")
                .isFalse();
        assertThat(ProcessorFiles.moved(Map.of(), state)).isNull();
    }
}
