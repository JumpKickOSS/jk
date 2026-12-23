// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.run.ContextPropagator;
import java.nio.file.Path;
import java.util.Collection;
import java.util.HashSet;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * A lock held in hand in place of a file's: {@link LockfileReader#read} answers with it for the paths
 * it stands for. The pack host's guard run binds the workspace's lock, whose file jkd writes in its
 * own form.
 */
public final class HeldLock {

    private record Held(Set<Path> files, Lockfile lock) {}

    private static final ScopedValue<Held> HELD = ScopedValue.newInstance();

    static {
        ContextPropagator.carry(HELD);
    }

    private HeldLock() {}

    /** A body run with a lock held. */
    @FunctionalInterface
    public interface Body<T> {
        T run() throws Exception;
    }

    /** {@code body}'s result, each of {@code files} read as {@code lock}. */
    public static <T> T reading(Collection<Path> files, Lockfile lock, Body<T> body) throws Exception {
        Set<Path> keys = new HashSet<>();
        for (Path f : files) keys.add(f.toAbsolutePath().normalize());
        return ScopedValue.where(HELD, new Held(Set.copyOf(keys), lock)).call(body::run);
    }

    /** The lock held for {@code file} (absolute, normalized), or null to read the file. */
    static @Nullable Lockfile of(Path file) {
        Held held = ContextPropagator.get(HELD);
        return held != null && held.files().contains(file) ? held.lock() : null;
    }
}
