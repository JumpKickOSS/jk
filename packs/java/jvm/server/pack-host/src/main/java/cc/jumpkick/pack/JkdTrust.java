// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.tool.TrustedPlugins;
import java.io.IOException;
import java.nio.file.Path;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The user's plugin trust list, as jkd checked and read it ({@code trust/plugins}). The pack never
 * opens {@code trusted-plugins.toml} itself: jkd verifies that no other account could have written
 * it (owner and mode, or owner and ACL on Windows, which this JVM cannot read: it cannot look a
 * principal up by its SID) and answers with the entries it read from the file it checked, so there
 * is one check, on every platform, and what is trusted is the bytes that were checked, never a
 * second read of the path. A connection that serves no list (no jkd, an older one) trusts nothing.
 */
final class JkdTrust {

    private JkdTrust() {}

    /** Asks jkd for the list; set by the host's and a worker's connection. */
    interface Source {
        Map<String, Object> ask() throws InterruptedException;
    }

    private static volatile @Nullable Source source;

    /** jkd's {@code trust/plugins} on {@code rpc}. */
    static void over(Rpc rpc) {
        source = () -> rpc.call("trust/plugins", J.obj());
    }

    /** Tests: the answers {@code s} gives stand for jkd's (null: no jkd). */
    static void use(@Nullable Source s) {
        source = s;
    }

    /** Where the list lives, as jk's state directory names it: what a plan read, for its cache. */
    static Path file() {
        return JkDirs.state().resolve(TrustedPlugins.FILE_NAME);
    }

    /**
     * The list jkd read, or the reason it trusts nothing: jkd refused the file (a link, or another
     * account may write it: the message names the file, that account and the fix), or no jkd
     * serves one on this connection.
     */
    static TrustedPlugins load() throws IOException {
        Source s = source;
        if (s == null) throw new IOException("no plugin trust list was handed over by jkd; jk trusts nothing");
        Map<String, Object> r;
        try {
            r = s.ask();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("interrupted while asking jkd for the plugin trust list", e);
        } catch (Rpc.Failure f) {
            throw new IOException("jkd served no plugin trust list (" + f.getMessage() + "); jk trusts nothing");
        }
        String refused = J.str(r, "refused", "");
        if (!refused.isEmpty()) throw new IOException(refused);
        String file = J.str(r, "file", "");
        return TrustedPlugins.of(file.isEmpty() ? file() : Path.of(file), J.strs(r, "entries"));
    }
}
