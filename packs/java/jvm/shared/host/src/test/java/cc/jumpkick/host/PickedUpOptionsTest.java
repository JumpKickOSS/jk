// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.testing.ChildJvm;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

class PickedUpOptionsTest {

    @ParameterizedTest
    @ValueSource(
            strings = {
                "Picked up JAVA_TOOL_OPTIONS: -Da=b",
                "Picked up _JAVA_OPTIONS: -Xmx1g",
                "NOTE: Picked up JDK_JAVA_OPTIONS: -Dc=d"
            })
    void a_child_that_said_only_this_said_nothing(String line) {
        assertThat(PickedUpOptions.is(line)).isTrue();
        assertThat(PickedUpOptions.drop(line)).isEmpty();
        assertThat(PickedUpOptions.drop(line + "\n")).isEmpty();
        assertThat(PickedUpOptions.drop(line + "\r\nA.groovy: 3: unexpected token\n"))
                .isEqualTo("A.groovy: 3: unexpected token\n");
        assertThat(PickedUpOptions.drop(List.of(line, "boom"))).containsExactly("boom");
        assertThat(Processes.lastLines(line + "\nboom", 5)).isEqualTo("boom");
    }

    @Test
    void what_the_program_said_is_kept_as_it_was() {
        String said = "a\n\nI Picked up JAVA_TOOL_OPTIONS: from the shell\n";
        assertThat(PickedUpOptions.drop(said)).isEqualTo(said);
        assertThat(PickedUpOptions.drop("")).isEmpty();
        assertThat(PickedUpOptions.drop(List.of())).isEmpty();
    }

    @Test
    void a_jvm_that_did_not_start_keeps_the_options_it_was_given() {
        String refused = "Picked up JAVA_TOOL_OPTIONS: -XX:Nope\nUnrecognized VM option 'Nope'\n"
                + "Error: Could not create the Java Virtual Machine.\n";
        assertThat(PickedUpOptions.drop(refused)).isEqualTo(refused);
        assertThat(PickedUpOptions.drop(refused.lines().toList()))
                .containsExactlyElementsOf(refused.lines().toList());
    }

    /** The spelling is the running JDK's, so it is asked for it. */
    @Test
    void every_line_this_jdk_prints_is_known() throws Exception {
        ProcessBuilder java = ChildJvm.plain(new ProcessBuilder(
                        JdkFingerprint.java(Path.of(System.getProperty("java.home")))
                                .toString(),
                        "--dry-run",
                        "-version"))
                .redirectErrorStream(true);
        for (String name : List.of("JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS"))
            java.environment().put(name, "-Dpicked.up=" + name);
        String output = Processes.capture(java, Duration.ofMinutes(1)).output();
        assertThat(output.lines().filter(PickedUpOptions::is)).hasSize(3);
        assertThat(PickedUpOptions.drop(output)).doesNotContain("Picked up").isNotBlank();
    }
}
