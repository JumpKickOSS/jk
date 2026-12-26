// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import java.io.IOException;

/** The {@link Conversation} a child-JVM worker's commands go over. Every worker starts with its stdin closed. */
public final class PluginProcess {

    private PluginProcess() {}

    /** A handle for talking back to a running plugin over its command channel. */
    public interface Conversation {
        /** Send one command line to the plugin (a newline is appended and flushed). */
        void send(String line);

        /** Close the plugin's command channel, signalling end-of-input (EOF). */
        void closeInput();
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
