// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.runtime.TaskDecl;
import java.util.List;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;

class PluginsTest {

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

    @Test
    void aSourceGeneratorIsRun() {
        TaskDecl gen = step(
                List.of("config", "project:src/main/antlr4", "sibling:src", "step:other", "compile-classpath"),
                List.of("generated/antlr"),
                List.of("generated/antlr"),
                List.of(),
                List.of(),
                null);
        assertThat(Plugins.unsupported(gen)).isNull();
    }

    @Test
    void whatTheBridgeDoesNotRunIsNamed() {
        assertThat(Plugins.unsupported(step(
                        List.of("classes", "config"),
                        List.of("classes"),
                        List.of(),
                        List.of("classes"),
                        List.of(),
                        null)))
                .contains("contributes classes");
        assertThat(Plugins.unsupported(
                        step(List.of("runtime-entries"), List.of("out"), List.of("out"), List.of(), List.of(), null)))
                .contains("reads runtime-entries");
        assertThat(Plugins.unsupported(
                        step(List.of("config"), List.of("cp"), List.of(), List.of(), List.of("cp"), null)))
                .contains("contributes to the test classpath or JVM");
        // A contribution must be one of the step's outputs: the compile reads it as an action output.
        assertThat(Plugins.unsupported(step(List.of("config"), List.of("a"), List.of("b"), List.of(), List.of(), null)))
                .contains("none of its outputs");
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
        assertThat(Plugins.unsupported(tests)).isNull();
    }

    @Test
    void anOutputIsNamedForItsPath() {
        assertThat(Plugins.outputName("generated/antlr")).isEqualTo("generated-antlr");
        assertThat(Plugins.outputName("gen")).isEqualTo("gen");
    }

    @Test
    void theCarriedPluginsAreTheSourceGeneratorsBootAndLint() {
        assertThat(Plugins.CARRIED).contains("antlr", "protobuf", "openapi", "spring-boot", "lint");
        assertThat(Plugins.CARRIED).doesNotContain("quarkus", "android", "intellij");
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
        assertThat(Plugins.unsupported(lint)).isNull();
        // A generator reads no classes: not a check.
        TaskDecl gen = step(List.of("config"), List.of("gen"), List.of("gen"), List.of(), List.of(), null);
        assertThat(Plugins.check(gen)).isFalse();
        // A step that reads the classes and feeds the compile would wait on itself.
        TaskDecl cycle = step(List.of("classes"), List.of("gen"), List.of("gen"), List.of(), List.of(), null);
        assertThat(Plugins.check(cycle)).isFalse();
        assertThat(Plugins.unsupported(cycle)).contains("reads classes");
    }
}
