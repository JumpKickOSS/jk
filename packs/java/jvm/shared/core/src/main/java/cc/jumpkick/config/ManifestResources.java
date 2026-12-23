// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.TomlTableReader.rejectUnknownKeys;

import cc.jumpkick.layout.ResourceFilter;
import cc.jumpkick.model.BuildBlock;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.tomlj.TomlArray;
import org.tomlj.TomlTable;

/** The {@code [java.resources]} table: extra and filtered resource roots, and the values and delimiters filtering uses. */
final class ManifestResources {

    static final String TABLE = "resources";

    static final List<String> KEYS = List.of(
            "dirs",
            "filtered",
            "test-dirs",
            "test-filtered",
            "properties",
            "delimiters",
            "source-templates",
            "from-classes");

    private ManifestResources() {}

    static BuildBlock.Resources parse(TomlTable java) {
        if (java.contains(TABLE) && !java.isTable(TABLE)) {
            throw new JkBuildParseException("`java.resources` must be a table — use [java.resources]");
        }
        TomlTable table = java.getTable(TABLE);
        if (table == null) return BuildBlock.Resources.EMPTY;
        rejectUnknownKeys(table, KEYS, "[java.resources]");
        Map<String, String> properties = new LinkedHashMap<>();
        if (table.contains("properties")) {
            if (!(table.get(List.of("properties")) instanceof TomlTable props)) {
                throw new JkBuildParseException("[java.resources] properties must be a table of name = \"value\"");
            }
            collect(props, "", properties);
        }
        return new BuildBlock.Resources(
                dirs(table, "dirs"),
                dirs(table, "filtered"),
                dirs(table, "test-dirs"),
                dirs(table, "test-filtered"),
                properties,
                delimiters(table),
                sourceTemplates(table),
                fromClasses(table));
    }

    private static final String FROM_CLASSES = "[java.resources] from-classes";

    /**
     * {@code from-classes = [{ from = "org/acme/D.class", to = "org/acme/d.raw" }]}: see {@link
     * BuildBlock.ClassResource}. Both are paths below the classes.
     */
    private static List<BuildBlock.ClassResource> fromClasses(TomlTable table) {
        if (!table.contains("from-classes")) return List.of();
        if (!(table.get(List.of("from-classes")) instanceof TomlArray array)) {
            throw new JkBuildParseException(
                    FROM_CLASSES + " must be an array of { from = \"...\", to = \"...\" } tables");
        }
        List<BuildBlock.ClassResource> out = new ArrayList<>();
        for (int i = 0; i < array.size(); i++) {
            if (!(array.get(i) instanceof TomlTable entry)) {
                throw new JkBuildParseException(
                        FROM_CLASSES + " entries must be tables, e.g. { from = \"org/acme/D.class\","
                                + " to = \"org/acme/d.raw\" }");
            }
            rejectUnknownKeys(entry, List.of("from", "to"), FROM_CLASSES + " entry");
            out.add(new BuildBlock.ClassResource(belowClasses(entry, "from"), belowClasses(entry, "to")));
        }
        return out;
    }

    private static String belowClasses(TomlTable entry, String key) {
        String v = entry.get(List.of(key)) instanceof String s ? s.replace('\\', '/') : null;
        if (v == null || v.isBlank() || v.startsWith("/") || v.contains("..") || v.endsWith("/")) {
            throw new JkBuildParseException(FROM_CLASSES + " " + key + " must be a file path below the classes, such as"
                    + " org/acme/Dispatcher.class");
        }
        return v;
    }

    /**
     * {@code source-templates = [{ from = "src/main/java-templates" }, { from = "…/V.java.in", to =
     * "pkg/V.java", replace = { "@v@" = "${project.version}" } }]}: see {@link
     * BuildBlock.SourceTemplate}.
     */
    private static List<BuildBlock.SourceTemplate> sourceTemplates(TomlTable table) {
        if (!table.contains("source-templates")) return List.of();
        if (!(table.get(List.of("source-templates")) instanceof TomlArray array)) {
            throw new JkBuildParseException(SOURCE_TEMPLATES + " must be an array of { from = \"...\" } tables");
        }
        List<BuildBlock.SourceTemplate> out = new ArrayList<>();
        for (int i = 0; i < array.size(); i++) {
            if (!(array.get(i) instanceof TomlTable entry)) {
                throw new JkBuildParseException(
                        SOURCE_TEMPLATES + " entries must be tables, e.g. { from = \"src/main/java-templates\" }");
            }
            rejectUnknownKeys(entry, List.of("from", "to", "replace"), SOURCE_TEMPLATES + " entry");
            String from = entry.get(List.of("from")) instanceof String f ? f : null;
            if (from == null || from.isBlank() || from.startsWith("/") || from.contains("..")) {
                throw new JkBuildParseException(SOURCE_TEMPLATES + " from must be a path inside the module");
            }
            String to = null;
            if (entry.contains("to")) {
                to = entry.get(List.of("to")) instanceof String t ? t : null;
                if (to == null || to.isBlank() || to.startsWith("/") || to.contains("..")) {
                    throw new JkBuildParseException(SOURCE_TEMPLATES + " to must be a relative path below the generated"
                            + " sources, such as com/acme/Version.java");
                }
            }
            Map<String, String> replace = new LinkedHashMap<>();
            if (entry.contains("replace")) {
                if (!(entry.get(List.of("replace")) instanceof TomlTable r)) {
                    throw new JkBuildParseException(
                            SOURCE_TEMPLATES + " replace must be a table of \"token\" = \"value\"");
                }
                for (String token : r.keySet()) {
                    if (!(r.get(List.of(token)) instanceof String v)) {
                        throw new JkBuildParseException(SOURCE_TEMPLATES + " replace `" + token + "` must be a string");
                    }
                    replace.put(token, v);
                }
            }
            out.add(new BuildBlock.SourceTemplate(from, to, replace));
        }
        return out;
    }

    private static final String SOURCE_TEMPLATES = "[java.resources] source-templates";

    /** Maven's spelling, {@code <begin>*<end>} or one token for both ends; absent, {@code ${*}} and {@code @}. */
    private static List<String> delimiters(TomlTable table) {
        if (!table.contains("delimiters")) return BuildBlock.Resources.DEFAULT_DELIMITERS;
        List<String> delimiters = JkBuildParser.optionalStringList(table, "delimiters", "java.resources.delimiters");
        for (String d : delimiters) {
            String problem = ResourceFilter.problem(d);
            if (problem != null) throw new JkBuildParseException("[java.resources] delimiters: " + problem);
        }
        return delimiters;
    }

    /** Quoted ({@code "a.b" = …}) and dotted ({@code a.b = …}) names alike, by their full name. */
    private static void collect(TomlTable table, String prefix, Map<String, String> out) {
        for (String key : table.keySet()) {
            Object value = table.get(List.of(key));
            String name = prefix + key;
            if (value instanceof TomlTable nested) {
                collect(nested, name + ".", out);
            } else if (value instanceof String s) {
                out.put(name, s);
            } else {
                throw new JkBuildParseException("[java.resources.properties] `" + name + "` must be a string");
            }
        }
    }

    private static List<String> dirs(TomlTable table, String key) {
        List<String> dirs = JkBuildParser.optionalStringList(table, key, "java.resources." + key);
        for (String dir : dirs) {
            if (dir.isBlank() || dir.startsWith("/") || dir.contains("..")) {
                throw new JkBuildParseException("[java.resources] " + key
                        + " entries must be directories inside the module, such as src/filter/resources");
            }
        }
        return dirs;
    }
}
