// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.http;

import cc.jumpkick.host.ProcessEnv;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import org.jspecify.annotations.Nullable;

/**
 * The Java side of jk's opt-in phase trace ({@code JK_PHASES=<file>}, Go's internal/phases): one
 * line per phase appended to the file, in the Go side's shape,
 *
 * <pre>pack &lt;pid&gt; &lt;start, Unix µs&gt; &lt;duration µs&gt; &lt;phase&gt; [key=value ...]</pre>
 *
 * so a resolve's member solves and HTTP requests sit on the same time line as jk's and jkd's
 * phases. Off (the variable unset) every call is a load and a branch; nothing changes behaviour
 * either way, and a file that cannot be opened turns the trace off.
 */
public final class PhaseTrace {

    private static final @Nullable String PATH = blankToNull(ProcessEnv.get("JK_PHASES"));
    private static final long PID = ProcessHandle.current().pid();
    private static final Object LOCK = new Object();
    private static @Nullable OutputStream out;
    private static boolean bad;

    private PhaseTrace() {}

    /** Whether phases are traced. */
    public static boolean on() {
        return PATH != null;
    }

    /** Now, in Unix microseconds: a phase's start, handed back to {@link #mark}. 0 when off. */
    public static long start() {
        if (PATH == null) return 0;
        Instant now = Instant.now();
        return now.getEpochSecond() * 1_000_000L + now.getNano() / 1_000;
    }

    /** One phase that started at {@code start} (from {@link #start}) and ends now; {@code kv} are key, value pairs. */
    public static void mark(String name, long start, Object... kv) {
        if (PATH == null) return;
        long end = start();
        StringBuilder b = new StringBuilder(96)
                .append("pack ")
                .append(PID)
                .append(' ')
                .append(start)
                .append(' ')
                .append(end - start)
                .append(' ')
                .append(name);
        for (int i = 0; i + 1 < kv.length; i += 2) {
            b.append(' ').append(kv[i]).append('=').append(word(String.valueOf(kv[i + 1])));
        }
        b.append('\n');
        byte[] line = b.toString().getBytes(StandardCharsets.UTF_8);
        synchronized (LOCK) {
            if (out == null && !bad) {
                try {
                    out = new FileOutputStream(PATH, true);
                } catch (IOException e) {
                    bad = true;
                }
            }
            if (out != null) {
                try {
                    out.write(line);
                } catch (IOException e) {
                    bad = true;
                }
            }
        }
    }

    /** A value as one word of the line: blanks become underscores. */
    private static String word(String s) {
        return s.isEmpty() ? "-" : s.replace(' ', '_').replace('\n', '_').replace('\t', '_');
    }

    private static @Nullable String blankToNull(@Nullable String s) {
        return s == null || s.isBlank() ? null : s;
    }
}
