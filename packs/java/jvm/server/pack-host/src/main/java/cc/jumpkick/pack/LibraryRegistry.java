// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.LibraryRegistryMirror;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.http.SafeUri;
import cc.jumpkick.repo.LibraryRegistrySync;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The library registry (short names such as {@code easymock} to {@code group:artifact}, the file
 * {@link JkDirs#libraryRegistry()} in jk's store), fetched when a manifest names a library the
 * catalog on this machine does not know: through jkd's {@code fetch/get} ({@link JkdHttp}), so
 * jkd's logins, proxies and offline setting apply as to every other download, and kept in the
 * store. jk's engine fetched it before every lock and in a background check at start; the pack has
 * neither, so a fresh home refused every short name the bundled catalog lacks.
 *
 * <p>On demand only: a manifest whose names the catalog already knows sends nothing. A copy younger
 * than {@link LibraryRegistrySync#FRESH_FOR} is not fetched again (a typo would otherwise ask the
 * network on every read), and a failed fetch is not tried again for {@link
 * LibraryRegistrySync#RETRY_AFTER}. Offline with no copy, the refusal says what is missing, where it
 * goes and how to get it.
 */
final class LibraryRegistry {

    private LibraryRegistry() {}

    /** A read of manifests. */
    interface Read<T> {
        T call() throws IOException;
    }

    /** jk's refusal of a short name ({@code ManifestDeps.unknownLibraryMessage}). */
    private static final Pattern UNKNOWN = Pattern.compile("unknown library `([^`]+)`");

    /**
     * {@code read}'s answer; when it refuses an unknown library, the registry is fetched (unless a
     * fresh copy is here, or the request is {@code offline}) and {@code read} runs once more. A
     * refusal that stands names the registry when no copy of it is on this machine.
     */
    static <T> T reading(boolean offline, Read<T> read) throws IOException {
        try {
            return read.call();
        } catch (JkBuildParseException e) {
            String name = unknownName(e);
            if (name == null) throw e;
            if (fetch(offline)) {
                try {
                    return read.call();
                } catch (JkBuildParseException again) {
                    if (unknownName(again) == null) throw again;
                    throw explained(offline, again);
                }
            }
            throw explained(offline, e);
        }
    }

    /** The short name {@code e} refuses, or null when it refuses something else. */
    static @Nullable String unknownName(Throwable e) {
        for (Throwable t : Errors.chain(e)) {
            Matcher m = UNKNOWN.matcher(String.valueOf(t.getMessage()));
            if (m.find()) return m.group(1);
        }
        return null;
    }

    /**
     * Fetches the registry unless a fresh copy is here or the request is {@code offline} (as is
     * the session); whether the copy on disk changed.
     */
    static boolean fetch(boolean offline) {
        Path file = JkDirs.libraryRegistry();
        FileTime before = stamp(file);
        LibraryRegistrySync.ensurePresent(offline || offline(), source(), JkdHttp.http(), file);
        FileTime after = stamp(file);
        return after != null && !after.equals(before);
    }

    private static boolean offline() {
        return SessionContext.current().config().offlineOr(false);
    }

    private static URI source() {
        return LibraryRegistryMirror.current().source();
    }

    private static @Nullable FileTime stamp(Path file) {
        try {
            return Files.isRegularFile(file) && Files.size(file) > 0 ? Files.getLastModifiedTime(file) : null;
        } catch (IOException e) {
            return null;
        }
    }

    /** {@code e} with what is missing when the registry is not on this machine; {@code e} itself when it is. */
    static JkBuildParseException explained(boolean offline, JkBuildParseException e) {
        Path file = JkDirs.libraryRegistry();
        if (stamp(file) != null) return e;
        String why = offline || offline() ? "jk is offline" : "its fetch failed (jkd's log says why)";
        return new JkBuildParseException(
                e.getMessage() + "; the library registry that maps short names to coordinates is not on this machine ("
                        + file + " is missing, " + why + "): run the build once online to fetch it from "
                        + SafeUri.forMessage(source()) + ", or save that file there",
                e);
    }
}
