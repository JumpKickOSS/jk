// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.giter8;

import java.io.IOException;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * The published release that stands for a version of jk. A release is its own. A {@code -SNAPSHOT}
 * is never published: the newest published release at or below its base version stands for it
 * ({@code 0.51.1} for {@code 0.51.2-SNAPSHOT}). The patch releases of its own line are asked for
 * from the base down, then the latest pointer is taken if it is not newer.
 */
final class ReleasePin {

    private static final Pattern VERSION = Pattern.compile("(\\d+)\\.(\\d+)\\.(\\d+)(?:[-.][A-Za-z0-9.-]+)?");

    /** Whether a release directory serves {@code version}. */
    @FunctionalInterface
    interface Published {
        /** True when {@code version} is published; false on a 404; an exception when nobody could say. */
        boolean has(String version) throws IOException;
    }

    /** The release the latest pointer names; the fallback once the base's own line has none. */
    @FunctionalInterface
    interface Latest {
        String version() throws IOException;
    }

    private ReleasePin() {}

    /** The release that stands for jk {@code version}; null when no published release fits. */
    static @Nullable String of(String version, Published published, Latest latest) throws IOException {
        Matcher m = VERSION.matcher(version.strip());
        if (!m.matches()) return null;
        int major = Integer.parseInt(m.group(1)), minor = Integer.parseInt(m.group(2));
        int patch = Integer.parseInt(m.group(3));
        if (!version.strip().endsWith("-SNAPSHOT")) return version.strip();
        for (int p = patch; p >= 0; p--) {
            String candidate = major + "." + minor + "." + p;
            if (published.has(candidate)) return candidate;
        }
        String newest = latest.version().strip();
        Matcher l = VERSION.matcher(newest);
        if (l.matches() && compare(l, major, minor, patch) <= 0) return newest;
        return null;
    }

    private static int compare(Matcher v, int major, int minor, int patch) {
        int c = Integer.compare(Integer.parseInt(v.group(1)), major);
        if (c == 0) c = Integer.compare(Integer.parseInt(v.group(2)), minor);
        if (c == 0) c = Integer.compare(Integer.parseInt(v.group(3)), patch);
        return c;
    }
}
