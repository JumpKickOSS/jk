// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import java.nio.file.FileStore;
import java.nio.file.Files;
import java.nio.file.Path;
import org.jspecify.annotations.Nullable;

/**
 * Machine-scoped {@code [cache]} policy from {@code ~/.jk/config.toml} (not project-overridable).
 * Precedence: {@code JK_*} env &gt; user file &gt; defaults, ranked by {@link MachineConfig}.
 * Malformed values fall back to defaults.
 *
 * <p>{@link #maxCacheSizeGb} is the <strong>action cache</strong> budget ({@code jk cache usage}:
 * key records + cache CAS) and {@link #incrementalMaxSizeGb} bounds the Zinc analysis trees
 * ({@code actions/incremental-*}) separately — one denominator each, so a large workspace's
 * incremental state cannot push the action cache over a line no key eviction could bring back.
 * Those are the only size budgets jk enforces — the artifact store and the Maven local repository
 * are never size-pruned. {@code 0} (and negatives) mean unset: the documented default applies.
 *
 * <p>Sizes are in <strong>GiB</strong> ({@code max-cache-size-gb} / {@code JK_MAX_CACHE_SIZE_GB});
 * fractional values are allowed ({@code 0.5} = 512 MiB). The logical default is 4 GiB; when {@code
 * CI=1} or {@code CI=true}, 8 GiB. On volumes with total capacity under 10 GiB, that default is
 * replaced by {@code (free × 0.8) / 2} — 40 % of free space, leaving the other half of the 80 %
 * margin for the artifact store. Explicit file/env sizes are never disk-clamped: the clamp moves
 * the floor {@link MachineConfig#layerOver} falls back to, not the precedence above it.
 */
public record JkCacheConfig(
        boolean autoPrune, int pruneIntervalDays, double maxCacheSizeGb, double incrementalMaxSizeGb) {

    /** Total and usable bytes on a volume (for default clamp tests and probes). */
    public record DiskSpace(long totalBytes, long freeBytes) {
        public DiskSpace {
            if (totalBytes < 0) totalBytes = 0;
            if (freeBytes < 0) freeBytes = 0;
        }

        /** Probe the volume hosting {@code path} (or its nearest existing ancestor). */
        public static @Nullable DiskSpace probe(Path path) {
            if (path == null) return null;
            try {
                Path p = path.toAbsolutePath().normalize();
                while (p != null && !Files.exists(p)) {
                    p = p.getParent();
                }
                if (p == null) return null;
                FileStore store = Files.getFileStore(p);
                return new DiskSpace(store.getTotalSpace(), store.getUsableSpace());
            } catch (Exception e) {
                return null;
            }
        }
    }
}
