// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.build;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.jdk.JdkFingerprint;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Assumptions;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@link TaskExec.ToolRun#command()} — the one assembly {@code run()} forks, pinned without
 * forking anything. Twenty production call sites across seven plugins go through this class.
 *
 * <p>Honesty note on the head pin: on Linux a hand-built {@code <javaHome>/bin/<tool>} produces
 * the same string as {@link JdkFingerprint#tool}, so the agree-with-owner assertion distinguishes
 * the {@code .exe} half only on Windows (fail-closed-style indistinguishability). Its value here
 * is catching a <em>divergent</em> replacement — a second resolver, a dropped segment; G1 and the
 * owner's own tests carry the suffix shape.
 */
class ToolRunTest {

    @Test
    void named_tool_head_agrees_with_the_owner(@TempDir Path tmp) {
        Path javaHome = tmp.resolve("jdk");
        List<String> command = new TaskExec.ToolRun(javaHome, "javac").command();
        assertThat(command.get(0))
                .isEqualTo(JdkFingerprint.tool(javaHome, "javac").toString());
    }

    @Test
    void explicit_executable_head_is_the_absolute_path(@TempDir Path tmp) {
        Path exe = tmp.resolve("tools").resolve("aapt2");
        List<String> command = new TaskExec.ToolRun(exe).command();
        assertThat(command.get(0)).isEqualTo(exe.toAbsolutePath().toString());
    }

    @Test
    void classpath_contributes_cp_pair_joined_by_the_owner(@TempDir Path tmp) {
        List<Path> entries = List.of(tmp.resolve("a.jar"), tmp.resolve("lib"), tmp.resolve("b.jar"));
        List<String> command = new TaskExec.ToolRun(tmp.resolve("jdk"), "java")
                .classpath(entries)
                .command();
        int cp = command.indexOf("-cp");
        assertThat(command.subList(cp, cp + 2)).containsExactly("-cp", Classpaths.join(entries));
    }

    @Test
    void args_keep_call_order_after_the_head(@TempDir Path tmp) {
        List<Path> cp = List.of(tmp.resolve("a.jar"));
        List<String> command = new TaskExec.ToolRun(tmp.resolve("jdk"), "java")
                .classpath(cp)
                .mainClass("demo.Main")
                .arg("--first")
                .args(List.of("--second", "--third"))
                .arg("--last")
                .command();
        assertThat(command)
                .containsExactly(
                        JdkFingerprint.tool(tmp.resolve("jdk"), "java").toString(),
                        "-Duser.home=" + System.getProperty("user.home"),
                        "-Djava.io.tmpdir=" + System.getProperty("java.io.tmpdir"),
                        "-cp",
                        Classpaths.join(cp),
                        "demo.Main",
                        "--first",
                        "--second",
                        "--third",
                        "--last");
    }

    /**
     * A {@code java} fork takes this JVM's {@code user.home}: the JVM would read the password
     * database's, and a plugin run under a private home (a test's) would read the account's
     * {@code ~/.m2} and git config through it.
     */
    @Test
    void a_java_fork_takes_this_jvms_user_home(@TempDir Path tmp) {
        List<String> java = new TaskExec.ToolRun(tmp.resolve("jdk"), "java")
                .mainClass("demo.Main")
                .command();
        assertThat(java.get(1)).isEqualTo("-Duser.home=" + System.getProperty("user.home"));
        List<String> javac = new TaskExec.ToolRun(tmp.resolve("jdk"), "javac")
                .arg("-version")
                .command();
        assertThat(javac).noneMatch(a -> a.startsWith("-Duser.home="));
        List<String> own = new TaskExec.ToolRun(tmp.resolve("jdk"), "java")
                .arg("-Duser.home=/elsewhere")
                .mainClass("demo.Main")
                .command();
        assertThat(own).filteredOn(a -> a.startsWith("-Duser.home=")).containsExactly("-Duser.home=/elsewhere");
    }

    @Test
    void a_java_fork_takes_this_jvms_temporary_directory_and_another_tool_does_not(@TempDir Path tmp) {
        TaskExec.ToolRun java = new TaskExec.ToolRun(tmp.resolve("jdk"), "java");
        assertThat(java.mainClass("demo.Main").command())
                .contains("-Djava.io.tmpdir=" + System.getProperty("java.io.tmpdir"));
        List<String> own = new TaskExec.ToolRun(tmp.resolve("jdk"), "java")
                .arg("-Djava.io.tmpdir=/elsewhere")
                .mainClass("demo.Main")
                .command();
        assertThat(own)
                .filteredOn(a -> a.startsWith("-Djava.io.tmpdir="))
                .containsExactly("-Djava.io.tmpdir=/elsewhere");
        assertThat(new TaskExec.ToolRun(tmp.resolve("jdk"), "javac")
                        .arg("A.java")
                        .command())
                .noneMatch(a -> a.contains("java.io.tmpdir"));
    }

    /** A forked tool that prompts reads end of input at once rather than waiting on a pipe nobody writes. */
    @Test
    @Timeout(20)
    void a_tool_that_reads_stdin_sees_end_of_input() throws Exception {
        Assumptions.assumeTrue(Files.isExecutable(Path.of("/bin/sh")), "a POSIX shell");
        List<String> lines = new ArrayList<>();
        int exit = new TaskExec.ToolRun(Path.of("/bin/sh"))
                .args(List.of("-c", "read answer || echo eof")).stream(lines::add);
        assertThat(exit).isZero();
        assertThat(lines).containsExactly("eof");
    }

    /**
     * A {@code java} tool a step forks is bounded by the step's lease, as the pack bounds its own
     * JVMs: {@code -XX:MaxRAM} of the lease and a 70 % heap, before its own args. R8 forked with no
     * ceiling committed 1.04 GiB against a 704 MiB lease.
     */
    @Test
    void a_java_tool_gets_its_heap_ceiling_from_the_step_lease(@TempDir Path tmp) {
        List<String> command = new TaskExec.ToolRun(tmp.resolve("jdk"), "java")
                .classpath(List.of(tmp.resolve("r8.jar")))
                .mainClass("com.android.tools.r8.R8")
                .command(704L << 20);
        int ram = command.indexOf("-XX:MaxRAM=" + (704L << 20));
        assertThat(ram).isPositive();
        assertThat(command.get(ram + 1)).isEqualTo("-XX:MaxRAMPercentage=70");
        assertThat(ram).isLessThan(command.indexOf("-cp"));
    }

    @Test
    void no_heap_ceiling_without_a_lease_for_other_tools_or_when_the_args_set_one(@TempDir Path tmp) {
        Path jdk = tmp.resolve("jdk");
        assertThat(new TaskExec.ToolRun(jdk, "java").mainClass("demo.Main").command(0))
                .noneMatch(a -> a.startsWith("-XX:MaxRAM"));
        assertThat(new TaskExec.ToolRun(jdk, "javac").arg("A.java").command(1L << 30))
                .noneMatch(a -> a.startsWith("-XX:MaxRAM"));
        assertThat(new TaskExec.ToolRun(tmp.resolve("protoc")).arg("x.proto").command(1L << 30))
                .noneMatch(a -> a.startsWith("-XX:MaxRAM"));
        for (String own : List.of("-Xmx2g", "-XX:MaxHeapSize=2g", "-XX:MaxRAM=4g", "-XX:MaxRAMPercentage=50")) {
            List<String> command = new TaskExec.ToolRun(jdk, "java")
                    .arg(own)
                    .mainClass("demo.Main")
                    .command(1L << 30);
            assertThat(command).as(own).contains(own).noneMatch(a -> a.equals("-XX:MaxRAMPercentage=70"));
            assertThat(command)
                    .as(own)
                    .filteredOn(a -> a.startsWith("-XX:MaxRAM="))
                    .hasSizeLessThanOrEqualTo(1);
        }
    }
}
