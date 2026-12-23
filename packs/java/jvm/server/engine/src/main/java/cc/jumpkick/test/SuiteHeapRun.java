// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * One suite run's heap-retry state: where its JVMs mark a heap exhaustion of their own, which only
 * the JVM itself can do ({@link #onOutOfMemory}), and whether the run climbed the heap ladder.
 */
public final class SuiteHeapRun {

    /**
     * The flag that has a suite JVM mark its own heap exhaustion: HotSpot runs {@code
     * -XX:OnOutOfMemoryError} when the VM itself first throws an {@link OutOfMemoryError}, never for
     * one a test constructs or prints, and replaces {@code %p} with its pid. Null when {@code dir}
     * cannot be quoted into a shell command (it holds a quote character), so the suite is then never
     * retried on a larger heap.
     */
    public static @Nullable String onOutOfMemory(Path dir, boolean windows) {
        String marker = dir.resolve("oom-%p").toString();
        if (marker.indexOf('\'') >= 0 || marker.indexOf('"') >= 0 || marker.indexOf(';') >= 0) return null;
        // HotSpot runs the command with /bin/sh -c, or cmd /c on Windows.
        return "-XX:OnOutOfMemoryError=" + (windows ? "type nul > \"" + marker + "\"" : "touch '" + marker + "'");
    }

    /** Whether a suite JVM marked a heap exhaustion of its own in {@code dir}. */
    public static boolean ranOut(@Nullable Path dir) {
        if (dir == null || !Files.isDirectory(dir)) return false;
        boolean[] seen = {false};
        try {
            PathUtil.forEachChild(dir, (child, attrs) -> {
                if (child.getFileName().toString().startsWith("oom-")) seen[0] = true;
                return !seen[0];
            });
        } catch (IOException unreadable) {
            return false;
        }
        return seen[0];
    }

    /** Forget the marks in {@code dir}, so the next JVM's verdict is its own. */
    public static void forget(@Nullable Path dir) {
        if (dir == null || !Files.isDirectory(dir)) return;
        List<Path> marks = new ArrayList<>();
        try {
            PathUtil.forEachChild(dir, (child, attrs) -> {
                if (child.getFileName().toString().startsWith("oom-")) marks.add(child);
                return true;
            });
            for (Path mark : marks) Files.deleteIfExists(mark);
        } catch (IOException kept) {
            Log.debug("suite retry: heap marks not cleared in " + dir, kept);
        }
    }
}
