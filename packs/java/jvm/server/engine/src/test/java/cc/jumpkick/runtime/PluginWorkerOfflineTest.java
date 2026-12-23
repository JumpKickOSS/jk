// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.Session;
import cc.jumpkick.host.Processes;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.testing.ChildJvm;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@code --offline} reaches a forked plugin worker.
 *
 * <p>The engine has always put the flag on the wire and bound it into the request's
 * {@link Session}; what it never did was hand it to the worker, and a worker JVM cannot see the
 * engine's {@code SessionContext}. So these tests assert on what a <em>separate process</em> read
 * back out of the spec it was launched with — see {@link OfflineEchoWorker} — rather than on what
 * the engine wrote. Only the second of those two claims was ever true.
 *
 * <p>The invariant is the <em>seal</em> ({@code PluginLoader.sealNetworkPolicy}), not one
 * launcher: every path that writes a worker's spec stamps it.
 *
 * <p>Each case asserts the decoded value <em>and</em> whether the spec stated a policy at all. Only
 * the second distinguishes the stamp from the fail-closed default: with the stamp removed an
 * offline job still decodes as offline, so a value-only assertion passes on a build that has the
 * defect — verified by reverting it.
 */
class PluginWorkerOfflineTest {

    /**
     * The complement of the stamped cases, and the reason the stamp is safe to centralise: a spec
     * that never passed through a seal site carries no policy, and a worker that is told nothing
     * refuses to reach out rather than assuming it may.
     */
    @Test
    void a_spec_that_never_reached_the_launcher_is_offline(@TempDir Path dir) throws Exception {
        Path spec = writeSpec(dir.resolve("unstamped.spec"));
        assertThat(Files.readString(spec)).doesNotContain(PluginProtocol.OFFLINE);
        assertThat(runEchoWorker(spec)).isEqualTo("offline=true stated=false");
    }

    /** Fork a real JVM that decodes {@code spec} with the production reader and reports one line. */
    private static String runEchoWorker(Path spec) throws IOException, InterruptedException {
        List<String> command = new ArrayList<>(List.of(
                JdkFingerprint.java(JavaHomes.runningJavaHome()).toString(),
                "-cp",
                System.getProperty("java.class.path"),
                OfflineEchoWorker.class.getName(),
                spec.toAbsolutePath().toString()));
        Processes.Captured run = Processes.capture(ChildJvm.plain(new ProcessBuilder(command)), Duration.ofMinutes(1));
        assertThat(run.exit())
                .describedAs("echo worker exit (%s)", run.output())
                .isZero();
        return run.output().strip();
    }

    private static Path writeSpec(Path spec) throws IOException {
        return Files.write(
                spec,
                new SpecWriter().op(PluginProtocol.OP_RUN_STEP, "probe", "fx").lines(),
                StandardCharsets.UTF_8);
    }
}
