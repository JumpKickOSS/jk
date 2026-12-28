// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.util.Suggest;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlTable;

/**
 * Where a {@code jk.toml} keeps what is a JVM project's own: the table {@code [java]}, and the
 * {@code java} table inside {@code [workspace]} and each {@code [profiles.<name>]}. The top level
 * holds what a project of any language has (docs/manifest.md). {@code [test]}, {@code [publish]} and
 * {@code [format]} are split: each has a half here with keys of its own.
 */
public final class JavaTable {

    private JavaTable() {}

    /** The table's name, in the manifest and in every dotted key under it. */
    public static final String NAME = "java";

    /** {@code [java] version}: the Java level. */
    public static final String VERSION = "version";

    /**
     * {@code [java.includes]}: other workspaces whose members this one builds from source in place of
     * their published coordinates (a composite build). The pack host reads it.
     */
    public static final String INCLUDES = "includes";

    static final TomlTable EMPTY = Toml.parse("");

    /** The top-level keys the manifest keeps for a project of any language. */
    static final Set<String> CORE = Set.of(
            "name",
            "version",
            "description",
            "pack",
            "workspace",
            WorkspaceGroup.TABLE,
            "uses",
            "env",
            "config",
            "profiles",
            "format",
            "guards",
            "release",
            "test",
            "publish",
            "image",
            "graph",
            "run",
            "dev",
            "audit");

    /** {@code [java]} of {@code root}, empty when the manifest has none. */
    public static TomlTable of(TomlTable root) {
        return in(root, "[" + NAME + "] " + VERSION + " = 25");
    }

    /** {@code [java]} of the manifest {@code file}, empty when it has none; the same instance while the file stands. */
    public static TomlTable read(Path file) throws IOException {
        return of(JkBuildParser.document(file));
    }

    /** The language pack the manifest {@code file} names as its member's; this one when it names none. */
    public static String pack(Path file) throws IOException {
        return JkBuildParser.document(file).get(List.of("pack")) instanceof String pack ? pack : NAME;
    }

    /** Those of {@code keys}, each a dotted path from the root, that the manifest {@code file} writes. */
    public static List<String> written(Path file, List<String> keys) throws IOException {
        TomlTable root = JkBuildParser.document(file);
        return keys.stream()
                .filter(key -> root.get(List.of(key.split("\\."))) != null)
                .toList();
    }

    /** {@code [workspace.java]} of {@code root}, empty when absent. */
    static TomlTable ofWorkspace(TomlTable root) {
        return root.get(List.of("workspace")) instanceof TomlTable workspace
                ? in(workspace, "[workspace.java.dependencies]")
                : EMPTY;
    }

    /** {@code java} of {@code [profiles.<name>]}, given as {@code profile}; empty when absent. */
    static TomlTable ofProfile(TomlTable profile, String name) {
        return in(profile, "[profiles." + name + ".java] javac = [\"-g\"]");
    }

    private static TomlTable in(TomlTable table, String example) {
        Object value = table.get(List.of(NAME));
        if (value == null) return EMPTY;
        if (value instanceof TomlTable java) return java;
        throw JkBuildParseException.at(table, NAME, "`" + NAME + "` must be a table: " + example);
    }

    /** {@code key}, a dotted path inside {@code [java]}, as a path from the manifest's root. */
    public static String key(String key) {
        return NAME + "." + key;
    }

    /**
     * The keys of {@code [java]} but the tables of third-party plugins, which only those plugins name:
     * the Java level and the other keys and tables of docs/manifest.md, "The Java table", every
     * dependency table, and the table of each plugin jk ships. The pack's descriptor lists them for
     * jkd's suggestions. Made on each call: nothing of it is held for the process's life.
     */
    public static List<String> keys() {
        List<String> t = new ArrayList<>(modelKeys());
        for (String table : PluginTableRegistry.builtInTables().values()) {
            if (!t.contains(table)) t.add(table);
        }
        return List.copyOf(t);
    }

    /** The keys and tables of {@code [java]} the model reads itself; any other table is a plugin's. */
    static List<String> modelKeys() {
        List<String> t = new ArrayList<>(List.of(
                VERSION,
                "group",
                "jdk",
                "layout",
                "sources",
                "javadoc",
                "kotlin",
                "groovy",
                "scala",
                ManifestTables.MULTI_RELEASE,
                ManifestNode.TABLE,
                "repositories",
                "javac",
                ManifestKotlinc.TABLE,
                "application",
                "install",
                "native",
                "build",
                TaskNames.BUILD_INFO,
                ManifestResources.TABLE,
                ManifestJar.TABLE,
                "jvm",
                ManifestJlink.TABLE,
                "image",
                ManifestNullness.TABLE,
                "manifest",
                ManifestTables.WAR,
                "plugins",
                "variants",
                "features",
                "resolve",
                "deny",
                "cache",
                "m2",
                "forge",
                "dokka",
                "kotlin-plugins",
                INCLUDES,
                "test",
                "publish",
                "format"));
        for (Scope scope : Scope.values()) t.add(scope.tomlSection());
        return List.copyOf(t);
    }

    /**
     * Refuses a key in the wrong place: one of {@code [java]}'s at the top level, one {@code [java]}
     * does not take, one {@code [workspace.java]} does not take. A table or an array of tables that
     * is unknown under {@code [java]} and no misspelling may be a third-party plugin's, which {@link
     * ManifestBuild#checkUnownedTables} judges once the module's plugins are known. A top-level table
     * nothing here names is another language's.
     */
    static void checkKeys(TomlTable root) {
        List<String> known = keys();
        for (String key : root.keySet()) {
            if (key.equals(NAME) || CORE.contains(key) || !known.contains(key) || key.equals(ManifestNode.TABLE)) {
                continue;
            }
            throw JkBuildParseException.at(
                    root, key, "unknown top-level key `" + key + "` — did you mean [" + key(key) + "]?");
        }
        TomlTable java = of(root);
        boolean thirdParty = java.get(List.of("plugins")) instanceof TomlTable plugins && !plugins.isEmpty();
        for (String key : java.keySet()) {
            if (known.contains(key) || PluginTableRegistry.byTable(key).isPresent()) continue;
            Object value = java.get(List.of(key));
            boolean table = value instanceof TomlTable || value instanceof TomlArray;
            if (table && (thirdParty || Suggest.closest(key, known).isEmpty())) continue;
            throw TomlTableReader.unknownKey(java, key, "[" + NAME + "]", known);
        }
        TomlTableReader.rejectUnknownKeys(ofWorkspace(root), List.of("dependencies"), "[workspace." + NAME + "]");
    }
}
