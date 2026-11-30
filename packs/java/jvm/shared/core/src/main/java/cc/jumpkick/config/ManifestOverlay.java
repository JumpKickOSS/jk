// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.run.ContextPropagator;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * Manifest text read in place of the files on disk while a {@link #reading} call runs, on its thread
 * and the pool tasks and threads it starts ({@link ContextPropagator carried}): how {@code jk update}
 * resolves pin moves nobody has accepted without writing them, and how the jkd pack host reads
 * manifests written in jkd's format as the flat text this model knows, and its guard the lock's facts
 * as a {@code jk-lock.toml} of this model's format. {@link JkBuildParser}, the {@link TomlScan} line
 * scanner, the rules-file reader and {@code LockfileReader.read} consult it; while one is bound, {@link RequestScope} keeps
 * the request's facts apart for each overlay, so no fact derived from the overlay outlives the request and none from
 * disk leaks in.
 */
public final class ManifestOverlay {

    private static final ScopedValue<Map<Path, String>> TEXTS = ScopedValue.newInstance();

    static {
        ContextPropagator.carry(TEXTS);
    }

    private ManifestOverlay() {}

    /** A body run with an overlay bound. */
    @FunctionalInterface
    public interface Body<T> {
        T run() throws Exception;
    }

    /** {@code body}'s result, every file in {@code texts} (path to its text) read as that text. */
    public static <T> T reading(Map<Path, String> texts, Body<T> body) throws Exception {
        Map<Path, String> keyed = new LinkedHashMap<>();
        texts.forEach((path, text) -> keyed.put(key(path), text));
        return ScopedValue.where(TEXTS, Map.copyOf(keyed)).call(body::run);
    }

    /** The text the bound overlay holds for {@code file}, or {@code null} to read the file. */
    public static @Nullable String text(Path file) {
        Map<Path, String> texts = ContextPropagator.get(TEXTS);
        return texts == null ? null : texts.get(key(file));
    }

    /** The overlay bound now (each file's key to its text), or {@code null}. */
    static @Nullable Map<Path, String> bound() {
        return ContextPropagator.get(TEXTS);
    }

    /** True while a {@link #reading} call runs on this thread. */
    public static boolean active() {
        return ContextPropagator.get(TEXTS) != null;
    }

    private static Path key(Path file) {
        return file.toAbsolutePath().normalize();
    }
}
