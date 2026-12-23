// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.config.SessionContext;
import cc.jumpkick.plugin.protocol.SpecWriter;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.List;

/**
 * Forks a jk plugin process and bridges its JSONL event stream back to the caller. A plugin is
 * launched as {@code <java> <jvmFlags> -cp <classpath> cc.jumpkick.plugin.process.PluginMain
 * <args>}: {@code PluginMain} {@code ServiceLoader}-loads the single {@link
 * cc.jumpkick.plugin.Plugin} on that classpath, runs it, and the plugin emits {@code
 * <prefix>}-tagged protocol lines on stdout.
 *
 * <p>jk has no host JVM and the CLI is a closed-world native image, so plugins never run in-process
 * — every plugin is its own JVM, dispatched directly. The caller supplies the plugin's classpath
 * (which must carry the plugin jar plus whatever it needs — e.g. the user's test classes + engines
 * for the test runner), the JVM tuning flags ({@link cc.jumpkick.engine.plugin.JvmOptions}), and the
 * protocol prefix the plugin emits.
 */
public final class PluginLoader {

    private PluginLoader() {}

    /**
     * Append the session's {@code --offline} decision to the spec a worker is about to read. The
     * invariant is the <em>seal</em>, not any one launcher: every spec a worker JVM decodes
     * carries a stated network policy, because a worker cannot see the engine's ambient
     * {@link SessionContext} and its fail-closed default ({@code offline = true} when unstated)
     * is indistinguishable from a stated refusal. Seal a spec in
     * exactly one place — the producer or the fork, never both.
     */
    public static void sealNetworkPolicy(Path spec) throws IOException {
        List<String> line =
                new SpecWriter().offline(SessionContext.current().offline()).lines();
        Files.write(spec, line, StandardCharsets.UTF_8, StandardOpenOption.APPEND);
    }
}
