// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.model.MemberPaths.Shape;
import cc.jumpkick.plugin.build.KeyProbe;
import cc.jumpkick.runtime.PluginDeclarations;
import cc.jumpkick.runtime.TaskDecl;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class PluginsTest {

    private static final PluginDeclarations NO_PACKAGER = new PluginDeclarations(List.of(), null, List.of());

    private static @Nullable String unsupported(TaskDecl step) {
        return Plugins.unsupported(step, NO_PACKAGER);
    }

    private static TaskDecl step(
            List<String> inputs,
            List<String> outputs,
            List<String> sources,
            List<String> classes,
            List<String> testClasspath,
            @Nullable String transforms) {
        return new TaskDecl(
                "s",
                List.of(),
                inputs,
                outputs,
                classes,
                List.of(),
                sources,
                List.of(),
                testClasspath,
                List.of(),
                transforms,
                null,
                false,
                null);
    }

    /** A source generator with {@code probe} as its key probe. */
    static TaskDecl probed(@Nullable KeyProbe probe) {
        return new TaskDecl(
                "gen",
                List.of(),
                List.of("config"),
                List.of("generated/gen"),
                List.of(),
                List.of(),
                List.of("generated/gen"),
                List.of(),
                List.of(),
                List.of(),
                null,
                null,
                false,
                probe);
    }

    /** A tool's jar replaced in place, at the same size and its time put back, is another tool. */
    @Test
    void aToolReplacedInPlaceIsDigestedAgain(@TempDir Path dir) throws Exception {
        Path tool = Files.writeString(dir.resolve("tool.jar"), "one");
        FileTime old = FileTime.from(Instant.now().minusSeconds(3_600));
        Files.setLastModifiedTime(tool, old);
        String one = Plugins.toolDigest(tool);
        Files.writeString(tool, "two");
        Files.setLastModifiedTime(tool, old);
        assertThat(Plugins.toolDigest(tool)).isNotEqualTo(one);
        assertThatThrownBy(() -> Plugins.toolDigest(dir.resolve("gone.jar"))).isInstanceOf(IOException.class);
    }

    /**
     * A member's jar and a repository's are told apart by their entries, not by their coordinates,
     * which look alike: a plugin that resolves what it is given (Quarkus's augmentation) once asked
     * the repositories for the member.
     */
    @Test
    void aWorkspaceMembersEntrySaysItIsOne(@TempDir Path dir) throws Exception {
        Members members = new Members(() -> "s");
        List<Object> workspace = new ArrayList<>();
        for (String id : List.of("lib", "app"))
            workspace.add(J.obj("member", id, "name", id, "packs", List.of("java")));
        for (String id : List.of("lib", "app")) {
            Path d = Files.createDirectories(dir.resolve(id));
            String deps = id.equals("app") ? "[java.dependencies]\nlib.workspace = true\n" : "";
            Files.writeString(
                    d.resolve("jk.toml"), "name = \"" + id + "\"\n[java]\nversion = 25\ngroup = \"g\"\n" + deps);
            members.read(J.obj("member", id, "dir", d.toString(), "version", "1.0", "workspace", workspace));
        }
        Resolutions.Pkg dep =
                new Resolutions.Pkg("maven:g:dep:jar:", "1.0", "", "dep-1.0.jar", null, null, "", 1, null);
        List<Object> entries = new ArrayList<>();

        Plugins.entries(
                Objects.requireNonNull(members.get("app")),
                members,
                List.of(dep),
                Shape.of(ClasspathResolver.RUNTIME),
                new ArrayList<>(),
                entries);

        assertThat(J.maps(J.obj("entries", entries), "entries"))
                .extracting(e -> e.get("group") + ":" + e.get("artifact") + " " + J.bool(e, PluginFork.MEMBER))
                .containsExactly("g:lib true", "g:dep false");
    }

    @Test
    void aSourceGeneratorIsRun() {
        TaskDecl gen = step(
                List.of("config", "project:src/main/antlr4", "sibling:src", "step:other", "compile-classpath"),
                List.of("generated/antlr"),
                List.of("generated/antlr"),
                List.of(),
                List.of(),
                null);
        assertThat(unsupported(gen)).isNull();
    }

    @Test
    void whatTheBridgeDoesNotRunIsNamed() {
        assertThat(unsupported(step(
                        List.of("classes", "config"),
                        List.of("classes"),
                        List.of(),
                        List.of("classes"),
                        List.of(),
                        null)))
                .contains("contributes classes");
        assertThat(unsupported(
                        step(List.of("test-classes"), List.of("out"), List.of("out"), List.of(), List.of(), null)))
                .contains("reads test-classes");
        // A file of jars for the test JVMs lies below one of the step's outputs, never is one.
        assertThat(unsupported(step(List.of("config"), List.of("cp"), List.of(), List.of(), List.of("cp"), null)))
                .contains("none of its outputs");
        // A contribution must be one of the step's outputs: the compile reads it as an action output.
        assertThat(unsupported(step(List.of("config"), List.of("a"), List.of("b"), List.of(), List.of(), null)))
                .contains("none of its outputs");
    }

    /**
     * IntelliJ's test environment: a step that lists jars for every test JVM's classpath and
     * arguments for its command line, both files below its output, feeds the test JVMs and runs.
     */
    @Test
    void aStepThatListsJarsForTheTestJvmsIsRun() {
        TaskDecl env = new TaskDecl(
                "intellij-test-env",
                List.of(),
                List.of("config"),
                List.of("test-jvm"),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of("test-jvm/classpath"),
                List.of("test-jvm/jvm.args"),
                null,
                null,
                true,
                null);
        assertThat(unsupported(env)).isNull();
        assertThat(Plugins.feedsTestJvm(env)).isTrue();
        assertThat(Plugins.check(env)).isFalse();
    }

    /** Test protos: a step whose output only the test compile reads runs, its output one of its own. */
    @Test
    void aTestSourceGeneratorIsRun() {
        TaskDecl tests = new TaskDecl(
                "protoc-test",
                List.of(),
                List.of("project:src/test/proto", "config"),
                List.of("test-gen"),
                List.of(),
                List.of(),
                List.of(),
                List.of("test-gen"),
                List.of(),
                List.of(),
                null,
                null,
                false,
                null);
        assertThat(unsupported(tests)).isNull();
    }

    @Test
    void anOutputIsNamedForItsPath() {
        assertThat(Plugins.outputName("generated/antlr")).isEqualTo("generated-antlr");
        assertThat(Plugins.outputName("gen")).isEqualTo("gen");
    }

    @Test
    void theCarriedPluginsAreTheSourceGeneratorsBootLintAndTheFrameworkBatteries() {
        assertThat(Plugins.CARRIED)
                .contains(
                        "antlr",
                        "protobuf",
                        "openapi",
                        "spring-boot",
                        "lint",
                        "quarkus",
                        "hibernate",
                        "javafx",
                        "grails",
                        "intellij");
        assertThat(Plugins.CARRIED).doesNotContain("android", "helidon");
    }

    /** Hibernate's enhancer as its plugin declares it (HibernatePlugin.build). */
    static final TaskDecl ENHANCE = new TaskDecl(
            "hibernate-enhance",
            List.of(),
            List.of("classes", "runtime-classpath", "config"),
            List.of("classes"),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            "classes",
            null,
            false,
            null);

    @Test
    void aStepThatReplacesTheClassesIsRunAndIsNoCheck() {
        assertThat(unsupported(ENHANCE)).isNull();
        assertThat(Plugins.check(ENHANCE)).isFalse();
        assertThat(Plugins.product(ENHANCE, NO_PACKAGER)).isFalse();
        // One that does not read the classes it replaces, or replaces them with no output of its own.
        assertThat(unsupported(step(List.of("config"), List.of("classes"), List.of(), List.of(), List.of(), "classes")))
                .contains("without reading them");
        assertThat(unsupported(step(List.of("classes"), List.of("out"), List.of(), List.of(), List.of(), "classes")))
                .contains("none of its outputs");
        assertThat(unsupported(step(
                        List.of("classes"),
                        List.of("classes", "gen"),
                        List.of("gen"),
                        List.of(),
                        List.of(),
                        "classes")))
                .contains("contributes more besides");
    }

    /** Quarkus's steps as its plugin declares them (QuarkusPlugin.build, test, pack). */
    private static final TaskDecl AUGMENT = new TaskDecl(
            "quarkus-augment",
            List.of(),
            List.of("classes", "runtime-entries", "config", "repositories", "project:.env", "project:config"),
            List.of("quarkus-app", "native-sources"),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            null,
            null,
            false,
            null);

    private static final TaskDecl TEST_MODEL = new TaskDecl(
            "quarkus-test-model",
            List.of(),
            List.of("classes", "test-runtime-entries", "config", "repositories", "location"),
            List.of("test-model"),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            List.of("test-model/jvm.args"),
            null,
            null,
            true,
            null);

    private static final PluginDeclarations QUARKUS = new PluginDeclarations(
            List.of(AUGMENT, TEST_MODEL),
            new PluginDeclarations.PackagerDecl(
                    "quarkus-fast-jar", List.of("classes", "runtime-entries", "step:quarkus-augment", "config")),
            List.of());

    /**
     * A step that reads the classes and whose output the packager reads is a product of the
     * compile, run before the jar (Quarkus's augmentation), not a check; it may read the runtime
     * entries and the routed repositories.
     */
    @Test
    void aStepThePackagerReadsIsAProductOfTheClasses() {
        assertThat(Plugins.product(AUGMENT, QUARKUS)).isTrue();
        assertThat(Plugins.unsupported(AUGMENT, QUARKUS)).isNull();
        assertThat(Plugins.product(TEST_MODEL, QUARKUS)).isFalse();
        // Without a packager that reads it, a step that reads the runtime entries and the classes is
        // a check, as lint's are.
        assertThat(Plugins.product(AUGMENT, NO_PACKAGER)).isFalse();
    }

    /**
     * A step that hands every test JVM arguments (Quarkus's test model) runs: its file is below one
     * of its outputs, it is neither a check nor a product, and a file outside its outputs is refused.
     */
    @Test
    void aStepThatFeedsTheTestJvmsIsRun() {
        assertThat(Plugins.unsupported(TEST_MODEL, QUARKUS)).isNull();
        assertThat(Plugins.feedsTestJvm(TEST_MODEL)).isTrue();
        assertThat(Plugins.check(TEST_MODEL)).isFalse();
        assertThat(Plugins.outputOf(TEST_MODEL, "test-model/jvm.args")).isEqualTo("test-model");
        TaskDecl stray = new TaskDecl(
                "stray",
                List.of(),
                List.of("classes"),
                List.of("out"),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of(),
                List.of("elsewhere/jvm.args"),
                null,
                null,
                false,
                null);
        assertThat(Plugins.unsupported(stray, NO_PACKAGER)).contains("in none of its outputs");
    }

    @Test
    void aStepThatReadsTheClassesAndContributesNothingIsACheck() {
        // jk's lint steps: the sources, the rule set, the classes (SpotBugs) and the table.
        TaskDecl lint = step(
                List.of("project:src/main/java", "project:checkstyle.xml", "classes", "compile-classpath", "config"),
                List.of("lint/checkstyle"),
                List.of(),
                List.of(),
                List.of(),
                null);
        assertThat(Plugins.check(lint)).isTrue();
        assertThat(unsupported(lint)).isNull();
        // A generator reads no classes: not a check.
        TaskDecl gen = step(List.of("config"), List.of("gen"), List.of("gen"), List.of(), List.of(), null);
        assertThat(Plugins.check(gen)).isFalse();
        // A step that reads the classes and feeds the compile would wait on itself.
        TaskDecl cycle = step(List.of("classes"), List.of("gen"), List.of("gen"), List.of(), List.of(), null);
        assertThat(Plugins.check(cycle)).isFalse();
        assertThat(unsupported(cycle)).contains("reads classes");
    }

    /**
     * Quarkus's test model names the checkout's classes and the stores' jars by absolute path: two
     * checkouts of one module, or one with its tool elsewhere, are two keys.
     */
    @Test
    void aStepThatReadsItsLocationIsKeyedOnIt(@TempDir Path one, @TempDir Path two) {
        String here = places(TEST_MODEL, one, "/store/a");
        assertThat(places(TEST_MODEL, one, "/store/a")).isEqualTo(here).contains(one.toString());
        assertThat(places(TEST_MODEL, two, "/store/a")).isNotEqualTo(here);
        assertThat(places(TEST_MODEL, one, "/store/b")).isNotEqualTo(here);
        assertThat(places(AUGMENT, one, "/store/a")).isEmpty();
    }

    private static String places(TaskDecl step, Path root, String tool) {
        List<String> keyed = new ArrayList<>();
        StepPlaces.into(step, root, root.resolve("app"), Map.of("quarkus-bootstrap", tool), keyed);
        return String.join("\n", keyed);
    }
}
