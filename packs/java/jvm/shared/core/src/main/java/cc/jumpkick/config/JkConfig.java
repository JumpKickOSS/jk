// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import lombok.With;
import org.jspecify.annotations.Nullable;

/**
 * The invocation-wide settings the pack reads. {@code null} means unset: use the default the {@code
 * …Or(fallback)} readers below supply.
 */
public record JkConfig(
        @With @Nullable Boolean offline,
        /** Bypass all caching for this invocation (recompile, re-resolve, rerun tests). */
        @With @Nullable Boolean force) {

    /** Empty config — every setting unset. */
    public static JkConfig empty() {
        return new JkConfig(null, null);
    }

    public boolean offlineOr(boolean fallback) {
        return offline != null ? offline : fallback;
    }

    /** True when {@code -F}/{@code --force} / {@code JK_FORCE} was set for this invocation. */
    public boolean forceOr(boolean fallback) {
        return force != null ? force : fallback;
    }
}
