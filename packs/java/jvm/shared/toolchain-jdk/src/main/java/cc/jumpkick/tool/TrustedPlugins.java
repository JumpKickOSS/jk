// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.tool;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.util.MinimalToml;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermission;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * Consent gate for third-party {@code [java.plugins]} workers: the plugin's jar digest ({@code
 * sha256:<64 hex>}) must be listed in {@code trusted-plugins.toml}. An entry is a jar's bytes,
 * never a name or a group; any other entry trusts nothing. A list another account could have
 * written trusts nothing ({@link #requirePrivate}). First-party plugins are always trusted.
 */
public final class TrustedPlugins {

    /** The trust list's file under the state directory. */
    public static final String FILE_NAME = "trusted-plugins.toml";

    private static final Pattern QUOTED = Pattern.compile("\"([^\"]*)\"");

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

    public static TrustedPlugins load(Path stateDir) throws IOException {
        Path file = stateDir.resolve(FILE_NAME);
        List<String> entries = new ArrayList<>();
        requirePrivate(file);
        if (Files.isRegularFile(file, LinkOption.NOFOLLOW_LINKS)) {
            boolean inArray = false;
            for (String raw : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                String line = raw.strip();
                if (line.isEmpty() || line.startsWith("#")) continue;
                if (!inArray) {
                    if (!line.startsWith("plugins")) continue;
                    int eq = line.indexOf('=');
                    if (eq < 0) continue;
                    line = line.substring(eq + 1).strip();
                    if (line.startsWith("[")) line = line.substring(1);
                    inArray = true;
                }
                int close = line.indexOf(']', line.lastIndexOf('"') + 1);
                boolean closes = close >= 0;
                if (closes) line = line.substring(0, close);
                Matcher m = QUOTED.matcher(line);
                while (m.find()) entries.add(m.group(1));
                if (closes) break;
            }
        }
        return new TrustedPlugins(file, entries);
    }

    /**
     * Refuses a list another account could have written: a link, one this user does not own, or one
     * its group or others may write (POSIX file systems; Windows' profile ACLs are not checked). What
     * it lists runs code as this user, so a list someone else could edit trusts nothing.
     */
    static void requirePrivate(Path file) throws IOException {
        if (Files.isSymbolicLink(file)) throw new IOException(file + " is a link; jk trusts nothing from it");
        if (!Files.exists(file, LinkOption.NOFOLLOW_LINKS)) return;
        if (!file.getFileSystem().supportedFileAttributeViews().contains("posix")) return;
        Set<PosixFilePermission> perms = Files.getPosixFilePermissions(file, LinkOption.NOFOLLOW_LINKS);
        if (perms.contains(PosixFilePermission.GROUP_WRITE) || perms.contains(PosixFilePermission.OTHERS_WRITE)) {
            throw new IOException(
                    file + " may be written by its group or others; jk trusts nothing from it: chmod go-w " + file);
        }
        String owner = Files.getOwner(file, LinkOption.NOFOLLOW_LINKS).getName();
        String me = System.getProperty("user.name");
        if (me != null && !owner.equals(me)) {
            throw new IOException(file + " belongs to " + owner + ", not " + me + "; jk trusts nothing from it");
        }
    }

    public List<String> list() {
        return List.copyOf(entries);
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

    /**
     * Add the jar digest {@code entry}; returns false when already present. Persists on change.
     *
     * @throws IllegalArgumentException when {@code entry} is no {@code sha256:<64 hex>}
     */
    public boolean add(String entry) throws IOException {
        String e = digestKey(entry);
        if (e == null)
            throw new IllegalArgumentException(
                    "a plugin is trusted by its jar's bytes, never by a name or a group: sha256:<hex>, got: "
                            + entry.strip());
        for (String x : entries) if (normalize(x).equals(e)) return false;
        entries.add(e);
        save();
        return true;
    }

    /** Remove {@code entry}; returns false when it wasn't present. Persists on change. */
    public boolean remove(String entry) throws IOException {
        boolean removed = entries.removeIf(x -> normalize(x).equals(normalize(entry)));
        if (removed) save();
        return removed;
    }

    private void save() throws IOException {
        StringBuilder sb = new StringBuilder();
        sb.append("# Third-party build plugins allowed to run worker code during builds, by the\n");
        sb.append("# sha256:<hex> of a jar pinned by path. Managed by `jk trust plugin|remove`.\n");
        sb.append("plugins = [\n");
        for (String e : entries) {
            sb.append("  ").append(MinimalToml.quote(e)).append(",\n");
        }
        sb.append("]\n");
        AtomicWrites.replace(file, sb.toString());
    }

    private static String normalize(String s) {
        return s.trim().toLowerCase(Locale.ROOT);
    }
}
