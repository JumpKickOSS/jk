// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.testing.ChildJvm;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.jar.Attributes;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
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

    /** An agent refuses before the program runs, each in words of its own. */
    @Test
    void a_jvm_its_agent_refused_keeps_the_options_it_was_given(@TempDir Path dir) throws Exception {
        Manifest manifest = new Manifest();
        manifest.getMainAttributes().put(Attributes.Name.MANIFEST_VERSION, "1.0");
        manifest.getMainAttributes().putValue("Premain-Class", "no.Such");
        Path agent = dir.resolve("agent.jar");
        try (JarOutputStream jar = new JarOutputStream(Files.newOutputStream(agent), manifest)) {
            jar.finish();
        }
        try (ServerSocket taken = new ServerSocket(0, 1, InetAddress.getLoopbackAddress())) {
            for (String options : List.of(
                    "-agentlib:jdwp=transport=dt_socket,server=y,suspend=n,address=127.0.0.1:" + taken.getLocalPort(),
                    "-agentlib:jdwp=bogus",
                    "-javaagent:" + agent.toString().replace('\\', '/'),
                    "-javaagent:" + dir.resolve("none.jar").toString().replace('\\', '/'))) {
                ProcessBuilder java = ChildJvm.plain(new ProcessBuilder(
                                JdkFingerprint.java(Path.of(System.getProperty("java.home")))
                                        .toString(),
                                "-version"))
                        .directory(dir.toFile())
                        .redirectErrorStream(true);
                java.environment().put("JAVA_TOOL_OPTIONS", options);
                Processes.Captured refused = Processes.capture(java, Duration.ofMinutes(1));
                assertThat(refused.exit()).as(options).isNotZero();
                assertThat(PickedUpOptions.drop(refused.output()))
                        .isEqualTo(refused.output())
                        .contains("Picked up JAVA_TOOL_OPTIONS: " + options);
            }
        }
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
