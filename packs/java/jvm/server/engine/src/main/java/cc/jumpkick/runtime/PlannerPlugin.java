// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import java.nio.file.Path;
import org.jspecify.annotations.Nullable;

/**
 * What a plugin says while a lock resolves its tools: notices and diagnostics.
 */
public final class PlannerPlugin {

    private PlannerPlugin() {}

    /**
     * Say {@code line} as a run notice when it is a {@link PluginProtocol#SEVERITY_NOTICE notice}:
     * {@code <module> <step>: <message>}, once per run. False, saying nothing, for any other
     * severity.
     */
    static boolean sayNotice(Path moduleDir, String module, String step, String line) {
        if (!PluginProtocol.SEVERITY_NOTICE.equals(Jsonl.str(line, "sev"))) return false;
        String message = String.valueOf(Jsonl.str(line, "msg"));
        String text = module + " " + step + ": " + message;
        RunNotices.warnOnce("step-notice:" + moduleDir + "\0" + step + "\0" + message, () -> text);
        return true;
    }

    /** A {@code diagnostic} reply's text: {@code file:line[:col]: message} when it names a file, else the message. */
    static String diagnosticText(String line) {
        StringBuilder text = new StringBuilder();
        @Nullable String file = Jsonl.str(line, "file");
        if (file != null) {
            text.append(file);
            int at = Jsonl.intValue(line, "line", 0);
            if (at > 0) {
                text.append(':').append(at);
                int col = Jsonl.intValue(line, "col", 0);
                if (col > 0) text.append(':').append(col);
            }
            text.append(": ");
        }
        text.append(String.valueOf(Jsonl.str(line, "msg")));
        return text.toString();
    }
}
