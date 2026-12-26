// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compat.LibraryRegistryMirror;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.http.Http;
import cc.jumpkick.http.SafeUri;
import cc.jumpkick.repo.LibraryRegistrySync;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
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
 * LibraryRegistrySync#RETRY_AFTER}. An older copy is asked after by its ETag, so one still current
 * costs no download. Nothing refreshes it in the background: it only adds names, what a manifest
 * locks under one is in the lock, and a copy that changed between two reads would have jkd plan
 * the same manifests again. Offline with no copy, the refusal says what is missing, where it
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
        return Use.begin().reading(offline, read);
    }

    /**
     * {@link #reading} for one member's read, noting what it took of the registry: the copy here
     * when it began, whether it met a name the catalog lacked, and the copy it then read again
     * with. {@link #withReads} says it in the answer.
     */
    static final class Use {
        private final @Nullable String before;
        private boolean needed;
        private @Nullable String retried;

        private Use(@Nullable String before) {
            this.before = before;
        }

        /** A read beginning now, with the copy here now. */
        static Use begin() {
            return new Use(contentDigest());
        }

        <T> T reading(boolean offline, Read<T> read) throws IOException {
            return LibraryRegistry.reading(offline, read, this);
        }

        /**
         * {@code read} (a member/read answer) with the registry among what it read, for jkd's
         * plan cache, when the answer may depend on it. The registry only adds names the catalog
         * that ships with the pack lacks ({@code LibraryCatalog}: the bundled layer is above it),
         * so a read that began with no registry on this machine and met no name the catalog lacked
         * resolved every name without it, and the registry appearing later (fetched for another
         * member) changes nothing it answered: it is no input. A copy here when the read began is
         * (it may have answered a name), and so is the registry to a read that met a name the
         * catalog lacked (it fetched or looked for one) or that has diagnostics (a short name
         * refused for want of it). The copy's content goes with it when the copy the read last
         * began with (the one it read again with, else the one here at the start) is the one here
         * at the end: jkd then keeps the answer by that content even when another member's read
         * fetched the copy moments before, as many do when a workspace's members are read at once.
         */
        Map<String, Object> withReads(Map<String, Object> read) {
            if (before == null && !needed && J.maps(read, "diagnostics").isEmpty()) return read;
            String path = JkDirs.libraryRegistry().toAbsolutePath().normalize().toString();
            String after = contentDigest();
            String from = needed ? retried : before;
            Map<String, Object> out = new LinkedHashMap<>(read);
            // Beside what the answer says it read already (a path dependency's manifest).
            List<Object> files = new ArrayList<>(J.strs(J.map(read, "reads"), "files"));
            files.add(path);
            out.put(
                    "reads",
                    J.obj(
                            "files",
                            files,
                            "digests",
                            after != null && after.equals(from) ? J.obj(path, "sha256:" + after) : null));
            return out;
        }
    }

    private static <T> T reading(boolean offline, Read<T> read, Use use) throws IOException {
        try {
            return read.call();
        } catch (JkBuildParseException e) {
            String name = unknownName(e);
            if (name == null) throw e;
            boolean retry = ensure(offline);
            use.needed = true;
            use.retried = retry ? contentDigest() : null;
            if (retry) {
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

    /**
     * Whether {@code read} (a member/read answer {@link Use#withReads} made) still stands as far as
     * the registry goes: it used none, or the copy here holds the content it read. The host keeps
     * a member's answer under its manifests' stamp, which does not cover the registry.
     */
    static boolean stillAsRead(Map<String, Object> read) {
        Map<String, Object> reads = J.map(read, "reads");
        if (reads.isEmpty()) return true;
        String path = JkDirs.libraryRegistry().toAbsolutePath().normalize().toString();
        String now = contentDigest();
        return now != null && ("sha256:" + now).equals(J.map(reads, "digests").get(path));
    }

    /** The registry copy's sha256, or null when there is none (or it cannot be read). */
    private static @Nullable String contentDigest() {
        Path file = JkDirs.libraryRegistry();
        try {
            return Files.isRegularFile(file) ? Hashing.sha256Hex(file) : null;
        } catch (IOException | RuntimeException unread) {
            return null;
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
     * the session); whether a copy is on disk now, which the caller's refused read is to run
     * against once more.
     *
     * <p>Not whether this call changed the copy: a group's members are read at once, each in a
     * pack host of its own over one store, and another host's fetch can land between this host's
     * refused read and this call. The copy is fresh then, nothing is fetched or changed here, and a
     * read that never saw it stayed refused ("unknown library `testng`" at a group root). Reading
     * again when the copy was there all along costs one parse of a manifest naming an unknown name.
     */
    static boolean ensure(boolean offline) {
        Path file = JkDirs.libraryRegistry();
        LibraryRegistrySync.ensurePresent(offline || offline(), source(), new Http(), file);
        return present(file);
    }

    private static boolean offline() {
        return SessionContext.current().config().offlineOr(false);
    }

    private static URI source() {
        return LibraryRegistryMirror.current().source();
    }

    private static boolean present(Path file) {
        try {
            return Files.isRegularFile(file) && Files.size(file) > 0;
        } catch (IOException e) {
            return false;
        }
    }

    /** {@code e} with what is missing when the registry is not on this machine; {@code e} itself when it is. */
    static JkBuildParseException explained(boolean offline, JkBuildParseException e) {
        Path file = JkDirs.libraryRegistry();
        if (present(file)) return e;
        String why = offline || offline() ? "jk is offline" : "its fetch failed (jkd's log says why)";
        return new JkBuildParseException(
                e.getMessage() + "; the library registry that maps short names to coordinates is not on this machine ("
                        + file + " is missing, " + why + "): run the build once online to fetch it from "
                        + SafeUri.forMessage(source()) + ", or save that file there",
                e);
    }
}
