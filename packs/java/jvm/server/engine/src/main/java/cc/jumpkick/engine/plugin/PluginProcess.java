// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.host.ChildEnv;
import java.io.IOException;
import java.util.List;

/**
 * What a child-JVM plugin is forked from and talked to through: its process builder, and the
 * {@link Conversation} its commands go over. Every worker starts with its stdin closed.
 */
public final class PluginProcess {

    private PluginProcess() {}

    /** A handle for talking back to a running plugin over its command channel. */
    public interface Conversation {
        /** Send one command line to the plugin (a newline is appended and flushed). */
        void send(String line);

        /** Close the plugin's command channel, signalling end-of-input (EOF). */
        void closeInput();
    }

    /**
     * The one {@code ProcessBuilder} a worker is forked from: stderr merged, and the environment
     * replaced wholesale by what {@code env} composes — never the engine's own plus extras.
     */
    public static ProcessBuilder builder(List<String> command, WorkerEnv env) {
        ProcessBuilder pb = new ProcessBuilder(command).redirectErrorStream(true);
        return ChildEnv.replace(pb, env.environment());
    }

    /** Give {@code process} end-of-input on its stdin; commands never travel there. */
    public static void closeStdin(Process process) {
        try {
            process.getOutputStream().close();
        } catch (IOException ignored) {
            // Already closed: the process is gone.
        }
    }
}
