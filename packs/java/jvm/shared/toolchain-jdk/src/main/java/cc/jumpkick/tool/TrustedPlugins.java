// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.tool;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.util.MinimalToml;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Consent gate for third-party {@code [plugins]} workers: the plugin's trust key must be listed in
 * {@code trusted-plugins.toml} — a Maven pin's {@code group:artifact} (or its group as the prefix
 * {@code "com.example:"}), a path pin's {@code sha256:<hex>}. First-party plugins are always
 * trusted.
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

    public static TrustedPlugins load(Path stateDir) throws IOException {
        Path file = stateDir.resolve(FILE_NAME);
        List<String> entries = new ArrayList<>();
        if (Files.isRegularFile(file)) {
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

    public List<String> list() {
        return List.copyOf(entries);
    }

    /** True when {@code coordinate} ({@code group:artifact}) matches an entry or group prefix. */
    public boolean isTrusted(String coordinate) {
        String c = normalize(coordinate);
        for (String entry : entries) {
            String e = normalize(entry);
            if (e.isEmpty()) continue;
            // A group prefix ("com.example:") covers its group; a bare "sha256:" is no group and
            // covers no jar's bytes.
            boolean prefix = e.endsWith(":") && !e.startsWith("sha256:");
            if (prefix ? c.startsWith(e) : c.equals(e)) return true;
        }
        return false;
    }

    /** Add {@code entry}; returns false when already present. Persists on change. */
    public boolean add(String entry) throws IOException {
        String e = entry.trim();
        if (entries.stream().anyMatch(x -> normalize(x).equals(normalize(e)))) return false;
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
        sb.append("# Third-party build plugins allowed to run worker code during builds: a Maven\n");
        sb.append("# coordinate, or sha256:<hex> for a jar pinned by path. Managed by `jk trust\n");
        sb.append("# plugin|remove`; hand edits are fine. A trailing-colon entry (\"com.example:\")\n");
        sb.append("# trusts every plugin in the group.\n");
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
