// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.tool;

import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import org.jspecify.annotations.Nullable;

/**
 * Consent gate for third-party {@code [java.plugins]} workers: the plugin's jar digest ({@code
 * sha256:<64 hex>}) must be listed in {@code trusted-plugins.toml}. An entry is a jar's bytes,
 * never a name or a group; any other entry trusts nothing. A list another account could have
 * written trusts nothing. First-party plugins are always trusted.
 */
public final class TrustedPlugins {

    /** The trust list's file under the state directory. */
    public static final String FILE_NAME = "trusted-plugins.toml";

    private final Path file;
    private final List<String> entries;

    private TrustedPlugins(Path file, List<String> entries) {
        this.file = file;
        this.entries = entries;
    }

    /**
     * The list {@code entries}, as another process read it from {@code file} after checking it
     * (the Java pack's host takes jkd's, {@code trust/plugins}, and never opens the file itself).
     */
    public static TrustedPlugins of(Path file, List<String> entries) {
        return new TrustedPlugins(file, new ArrayList<>(entries));
    }

    /**
     * {@code key} as an entry: {@code sha256:<64 hex>}, lower-cased; null for anything else (a
     * name, a group, a path alias), which trusts nothing.
     */
    static @Nullable String digestKey(String key) {
        String k = normalize(key);
        if (!k.startsWith("sha256:")) return null;
        String hex = k.substring("sha256:".length()).strip();
        return hex.matches("[0-9a-f]{64}") ? "sha256:" + hex : null;
    }

    /** True when the jar digest {@code key} ({@code sha256:<hex>}) is an entry, compared without case. */
    public boolean isTrusted(String key) {
        String k = digestKey(key);
        if (k == null) return false;
        for (String entry : entries) if (normalize(entry).equals(k)) return true;
        return false;
    }

    private static String normalize(String s) {
        return s.trim().toLowerCase(Locale.ROOT);
    }
}
