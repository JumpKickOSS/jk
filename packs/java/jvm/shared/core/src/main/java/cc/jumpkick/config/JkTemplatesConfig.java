// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Log;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlTable;

/**
 * Machine-scoped Giter8 template sources from {@code ~/.jk/config.toml} ({@code [templates]}).
 *
 * <pre>{@code
 * [templates]
 * # Optional: a catalogue jk new clones and lists before the templates the pack ships (default: none).
 * official = "https://git.example/corp/jk-templates.git"
 *
 * # Third-party monorepos or single-template git roots (name → url or table).
 * [templates.sources]
 * acme = "https://github.com/acme/jk-g8"
 * corp = { url = "https://git.example/corp/jk-templates.git", rev = "main" }
 * }</pre>
 *
 * <p>The templates JumpKick offers ship inside the Java pack, versioned with the release; the
 * separate catalogue the Java-only jk cloned at {@code jk new} time ({@link #RETIRED_OFFICIAL}) is
 * no longer a default, so with no {@code official} set nothing is cloned. Lenient: missing/malformed config never fails a command — falls back to no
 * official catalogue and an empty third-party list. There is no env layer here, which is why {@link
 * MachineConfig#layer} is called with one argument: the precedence is the same rule with one fewer
 * layer, not a different rule.
 */
public record JkTemplatesConfig(String officialUrl, List<Source> sources) {

    /**
     * The catalogue the Java-only jk cloned by default. Its templates now ship in the Java pack, so it
     * is no longer a default: a clone of it an earlier release left in the store is not listed
     * unless {@code [templates] official} names it again (it would shadow the shipped copies).
     */
    public static final String RETIRED_OFFICIAL = "https://github.com/JumpKickOSS/jk-templates";

    /** The {@code [templates]} table and its key. */
    public static final UserConfigTable TEMPLATES = UserConfigTable.of("templates");

    static final UserConfigTable.Key OFFICIAL_KEY = TEMPLATES.key("official");

    /** {@code [templates.sources]}: names the user chooses. */
    public static final UserConfigTable SOURCES = UserConfigTable.open("templates", "sources");

    /** {@code [templates] official}: none unless set. */
    private static final MachineConfig<String> OFFICIAL = MachineConfig.of("");

    /**
     * A named third-party (or extra) git template source. {@code rev} is an optional branch/tag for
     * shallow clone ({@code git clone --branch}); {@code null} means "the source's default branch".
     */
    public record Source(String name, String url, @Nullable String rev) {
        public Source {
            Objects.requireNonNull(name, "name");
            Objects.requireNonNull(url, "url");
            name = name.strip();
            url = url.strip();
            if (rev != null && rev.isBlank()) rev = null;
        }

        /** A source pinned to no particular revision. */
        public Source(String name, String url) {
            this(name, url, null);
        }

        /** Git ref string for clone ({@code url} or {@code url#rev}). */
        public String gitRef() {
            return rev == null ? url : url + "#" + rev.strip();
        }
    }

    public JkTemplatesConfig {
        Objects.requireNonNull(officialUrl, "officialUrl");
        sources = List.copyOf(Objects.requireNonNull(sources, "sources"));
        officialUrl = officialUrl.strip();
    }

    public static JkTemplatesConfig defaults() {
        return new JkTemplatesConfig("", List.of());
    }

    /** Whether an official catalogue is configured at all. */
    public boolean hasOfficial() {
        return !officialUrl.isEmpty();
    }

    /** Load from {@code ~/.jk/config.toml}. */
    public static JkTemplatesConfig resolve() {
        return resolve(JkDirs.userConfigFile());
    }

    /**
     * As {@link #resolve()} against an explicit config path (tests).
     *
     * @throws UserConfigParseException when the file does not parse: its sources are where {@code
     *     jk new} fetches from, and the defaults are not a stand-in for them
     */
    public static JkTemplatesConfig resolve(Path userConfig) {
        return GlobalConfig.parseConfig(userConfig)
                .map(JkTemplatesConfig::fromTomlRoot)
                .orElseGet(JkTemplatesConfig::defaults);
    }

    /** Parse from a root TOML document (tests / explicit file). */
    public static JkTemplatesConfig fromTomlRoot(@Nullable TomlTable root) {
        if (root == null) return defaults();
        TomlTable templates = TEMPLATES.in(root);
        if (templates == null) return defaults();

        List<Source> sources = new ArrayList<>();
        TomlTable sourcesTable = SOURCES.in(root);
        if (sourcesTable != null) {
            for (String name : sourcesTable.keySet()) {
                Object value = sourcesTable.get(List.of(name));
                try {
                    if (value instanceof String s && !s.isBlank()) {
                        sources.add(new Source(name, s));
                    } else if (value instanceof TomlTable t) {
                        String url = t.getString("url");
                        if (url == null || url.isBlank()) continue;
                        String rev = t.getString("rev");
                        if (rev == null || rev.isBlank()) rev = t.getString("branch");
                        sources.add(new Source(name, url, rev));
                    }
                } catch (RuntimeException e) {
                    // lenient: skip malformed entry
                    Log.debug("fromTomlRoot: lenient", e);
                }
            }
        }
        return new JkTemplatesConfig(
                OFFICIAL.layer(TomlValues.optString(templates, OFFICIAL_KEY.name())
                                .orElse(null))
                        .strip(),
                sources);
    }
}
