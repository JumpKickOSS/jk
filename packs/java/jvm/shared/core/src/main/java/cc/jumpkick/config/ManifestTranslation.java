// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.util.Suggest;
import java.time.LocalDate;
import java.time.LocalDateTime;
import java.time.LocalTime;
import java.time.OffsetDateTime;
import java.time.format.DateTimeFormatter;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlTable;

/**
 * The jk.toml format read as the flat text jk's own model knows: the Java pack's one reader, so the
 * engine code it reuses ({@link JkBuildParser}, {@link TomlScan} and everything above them) never
 * learns the format. What writes a jk.toml (the import's renderer, the templates, {@code jk add})
 * writes the format itself; nothing translates into it.
 *
 * <p>The format keeps at the top level only what every language has and puts the JVM settings
 * under the pack's table, {@code [java]}. The reading: {@code [java] version} becomes {@code java};
 * every other {@code java.<key>} becomes {@code <key>}, so {@code [java.test]} and {@code
 * [java.publish]} merge into {@code [test]} and {@code [publish]}; {@code [workspace.java]} and
 * {@code [profiles.<name>.java]} lose their {@code java} segment; and, for a workspace jk's engine
 * reads as its own (one with a jk-format lock), {@code [workspace] members} becomes {@code modules}.
 * A key written in both halves of a split table is an error, and so is a key {@code [java]},
 * {@code [java.test]} or {@code [workspace.java]} does not take ({@link #checkPackKeys}): the core
 * hands the pack its table unjudged, and jk's model reads no scalar at its top level it does not
 * know, so a misspelt one would otherwise be dropped in silence.
 *
 * <p>The text is re-encoded: comments go, the order of keys within each table stays (dependency
 * order is classpath order), and positions in a message from jk's model refer to the read text,
 * not the file.
 */
public final class ManifestTranslation {

    private ManifestTranslation() {}

    /** The pack's table, and so the segment the translation removes. */
    public static final String PACK = "java";

    /**
     * {@code [java.includes]}: other workspaces whose members this one builds from source in place of
     * their published coordinates (a composite build). The pack host reads it from jkd's tables; jk's
     * model has no such table, so the translation leaves it out.
     */
    public static final String INCLUDES = "includes";

    /**
     * The keys of the pack's table, {@code [java]}, as jkd's format spells them: {@code version}
     * (the Java level, the member's toolchain request), the keys and tables of jk's model that no
     * core table holds (docs/manifest.md, "The Java table"), the pack's halves of the split tables
     * ({@code test}, {@code publish}, {@code format}), and the table of every plugin jk ships. The
     * descriptor lists them for jkd's suggestions (a top-level {@code [dependencies]} is refused
     * with "did you mean [java.dependencies]?"); {@link #checkPackKeys} refuses any other. A
     * third-party plugin's table, which only the plugin names, is judged by jk's model, which knows
     * the plugins a module declares. Made on each call (a few dozen names): nothing of it is held
     * for the process's life.
     */
    public static List<String> packKeys() {
        List<String> t = new ArrayList<>(List.of(
                "version",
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
                "train",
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
        for (String table : PluginTableRegistry.builtInTables().values()) {
            if (!t.contains(table)) t.add(table);
        }
        return List.copyOf(t);
    }

    /** The keys of {@code [workspace.java]}: jk's {@code [workspace]} but its member list, the core's. */
    static final List<String> WORKSPACE_PACK_KEYS = ManifestTables.WORKSPACE_KEYS.stream()
            .filter(k -> !k.equals("modules"))
            .toList();

    /**
     * {@code text} (jkd's format) as jk's flat format. {@code modules}: write {@code [workspace]
     * members} as {@code modules}, so jk's own workspace locator finds the root. Text that is not
     * valid TOML comes back unchanged, for jk's parser to report at its own position.
     */
    public static String toFlat(String text, boolean modules) {
        TomlParseResult doc = Toml.parse(text);
        if (doc.hasErrors()) return text;
        checkPackKeys(doc);
        Map<String, Object> out = new LinkedHashMap<>();
        walk(doc, new ArrayList<>(), out, modules);
        StringBuilder b = new StringBuilder();
        emit(b, List.of(), out);
        return b.toString();
    }

    /**
     * Refuses, located at the key, the first key of {@code [java]}, {@code [java.test]} or {@code
     * [workspace.java]} the table does not take, naming the table, the nearest key it takes and
     * every key it takes, as jk's model refuses an unknown key inside one of its own tables.
     * Scalars, arrays and tables alike; a table or array of {@code [java]} is left to jk's model
     * when the module declares third-party plugins ({@code [java.plugins]}), one of which may own it.
     */
    static void checkPackKeys(TomlTable doc) {
        if (doc.get(List.of(PACK)) instanceof TomlTable pack) {
            boolean thirdParty = pack.get(List.of("plugins")) instanceof TomlTable plugins && !plugins.isEmpty();
            List<String> known = packKeys();
            for (String key : pack.keySet()) {
                if (known.contains(key)) continue;
                Object v = pack.get(List.of(key));
                if (thirdParty && (v instanceof TomlTable || v instanceof TomlArray)) continue;
                throw unknownKey(pack, key, "[" + PACK + "]", known);
            }
            if (pack.get(List.of("test")) instanceof TomlTable test) {
                rejectUnknown(test, "[" + PACK + ".test]", ManifestBuildTable.TEST_KEYS);
            }
        }
        if (doc.get(List.of("workspace", PACK)) instanceof TomlTable ws) {
            rejectUnknown(ws, "[workspace." + PACK + "]", WORKSPACE_PACK_KEYS);
        }
    }

    private static void rejectUnknown(TomlTable table, String where, Collection<String> known) {
        for (String key : table.keySet()) {
            if (!known.contains(key)) throw unknownKey(table, key, where, known);
        }
    }

    private static JkBuildParseException unknownKey(
            TomlTable table, String key, String where, Collection<String> known) {
        String near = Suggest.closest(key, known)
                .map(k -> " (did you mean `" + k + "`?)")
                .orElse("");
        return JkBuildParseException.at(
                table,
                key,
                where + " unknown key `" + key + "`" + near + " — expected one of: " + String.join(", ", known));
    }

    /**
     * {@code flat} (this class's output) without jkd's member list ({@code [workspace] members},
     * {@code exclude}): the text a root that lists itself is parsed with as the module it is, which
     * jk's model refuses beside those keys. Everything else of the root keeps its [workspace].
     */
    public static String withoutMemberList(String flat) {
        StringBuilder b = new StringBuilder();
        boolean inWorkspace = false;
        for (String line : flat.split("\n", -1)) {
            String t = line.strip();
            if (t.startsWith("[")) inWorkspace = t.equals("[workspace]");
            if (inWorkspace
                    && (t.startsWith("members ")
                            || t.startsWith("members=")
                            || t.startsWith("exclude ")
                            || t.startsWith("exclude="))) continue;
            b.append(line).append('\n');
        }
        return b.substring(0, Math.max(0, b.length() - 1));
    }

    /**
     * The tables of {@code text} (a root's manifest) named in {@code tables}, as jk's flat text: what
     * a member inherits from its root (the pack host's {@code RootInheritance} names them). Everything
     * else of the root (its own dependencies, its member list, another pack's tables) is left out, so
     * the text parses as a module whatever the root holds. "" when it holds none of them or is not
     * valid TOML.
     */
    public static String inheritedTables(String text, Set<String> tables) {
        TomlParseResult doc = Toml.parse(text);
        if (doc.hasErrors()) return "";
        Map<String, Object> out = new LinkedHashMap<>();
        walk(doc, new ArrayList<>(), out, false);
        out.keySet().retainAll(tables);
        StringBuilder b = new StringBuilder();
        emit(b, List.of(), out);
        return b.toString();
    }

    /** {@code text}, a jk.toml (a workspace root's members read as jk's {@code modules}), as jk's model. */
    public static JkBuild parse(String text) {
        return JkBuildParser.parse(toFlat(text, true));
    }

    private static void walk(TomlTable table, List<String> path, Map<String, Object> out, boolean modules) {
        for (Map.Entry<String, Object> e : table.entrySet()) {
            List<String> p = new ArrayList<>(path);
            p.add(e.getKey());
            if (e.getValue() instanceof TomlTable sub && !sub.isEmpty()) {
                walk(sub, p, out, modules);
                continue;
            }
            List<String> flat = flat(p, modules);
            if (flat.isEmpty()) continue;
            put(out, flat, e.getValue() instanceof TomlTable ? new LinkedHashMap<String, Object>() : e.getValue(), p);
        }
    }

    /** Where the value at {@code p} (jkd's format) sits in jk's flat format. Empty: nowhere. */
    static List<String> flat(List<String> p, boolean modules) {
        String head = p.getFirst();
        if (head.equals(PACK)) {
            if (p.size() >= 2 && p.get(1).equals(INCLUDES)) return List.of();
            if (p.size() >= 2 && p.get(1).equals("version")) {
                List<String> out = new ArrayList<>(List.of(PACK));
                out.addAll(p.subList(2, p.size()));
                return out;
            }
            return List.copyOf(p.subList(1, p.size()));
        }
        if (head.equals("workspace") && p.size() >= 2) {
            if (p.get(1).equals(PACK)) return join(List.of("workspace"), p.subList(2, p.size()));
            if (modules && p.get(1).equals("members"))
                return join(List.of("workspace", "modules"), p.subList(2, p.size()));
        }
        if (head.equals("profiles") && p.size() >= 3 && p.get(2).equals(PACK)) {
            return join(List.of("profiles", p.get(1)), p.subList(3, p.size()));
        }
        return List.copyOf(p);
    }

    private static List<String> join(List<String> a, List<String> b) {
        List<String> out = new ArrayList<>(a);
        out.addAll(b);
        return out;
    }

    @SuppressWarnings("unchecked")
    private static void put(Map<String, Object> root, List<String> path, Object value, List<String> from) {
        Map<String, Object> m = root;
        for (int i = 0; i < path.size() - 1; i++) {
            Object next = m.computeIfAbsent(path.get(i), k -> new LinkedHashMap<String, Object>());
            if (!(next instanceof Map)) throw clash(path, from);
            m = (Map<String, Object>) next;
        }
        String last = path.getLast();
        Object prev = m.get(last);
        if (prev != null) {
            if (prev instanceof Map<?, ?> pm && value instanceof Map<?, ?> vm && (pm.isEmpty() || vm.isEmpty())) return;
            throw clash(path, from);
        }
        m.put(last, value);
    }

    private static JkBuildParseException clash(List<String> path, List<String> from) {
        return new JkBuildParseException(
                "`" + String.join(".", from) + "` is also written as `" + String.join(".", path)
                        + "` in the other half of a split table ([test] and [java.test], [publish] and [java.publish], …); keep one");
    }

    @SuppressWarnings("unchecked")
    private static void emit(StringBuilder b, List<String> path, Map<String, Object> table) {
        for (Map.Entry<String, Object> e : table.entrySet()) {
            if (e.getValue() instanceof Map) continue;
            b.append(key(e.getKey())).append(" = ");
            value(b, e.getValue());
            b.append('\n');
        }
        for (Map.Entry<String, Object> e : table.entrySet()) {
            if (!(e.getValue() instanceof Map)) continue;
            List<String> p = new ArrayList<>(path);
            p.add(e.getKey());
            b.append('[');
            for (int i = 0; i < p.size(); i++) b.append(i == 0 ? "" : ".").append(key(p.get(i)));
            b.append("]\n");
            emit(b, p, (Map<String, Object>) e.getValue());
        }
    }

    private static String key(String k) {
        if (!k.isEmpty()
                && k.chars().allMatch(c -> c < 128 && (Character.isLetterOrDigit(c) || c == '_' || c == '-'))) {
            return k;
        }
        return quote(k);
    }

    private static void value(StringBuilder b, Object v) {
        switch (v) {
            case String s -> b.append(quote(s));
            case Long l -> b.append(l);
            case Double d -> b.append(d.isNaN() ? "nan" : d.isInfinite() ? (d > 0 ? "inf" : "-inf") : d.toString());
            case Boolean bool -> b.append(bool);
            case OffsetDateTime t -> b.append(DateTimeFormatter.ISO_OFFSET_DATE_TIME.format(t));
            case LocalDateTime t -> b.append(DateTimeFormatter.ISO_LOCAL_DATE_TIME.format(t));
            case LocalDate t -> b.append(DateTimeFormatter.ISO_LOCAL_DATE.format(t));
            case LocalTime t -> b.append(DateTimeFormatter.ISO_LOCAL_TIME.format(t));
            case TomlArray a -> {
                b.append('[');
                for (int i = 0; i < a.size(); i++) {
                    if (i > 0) b.append(", ");
                    value(b, a.get(i));
                }
                b.append(']');
            }
            case TomlTable t -> {
                b.append('{');
                boolean first = true;
                for (Map.Entry<String, Object> e : t.entrySet()) {
                    b.append(first ? " " : ", ").append(key(e.getKey())).append(" = ");
                    value(b, e.getValue());
                    first = false;
                }
                b.append(first ? "}" : " }");
            }
            case Map<?, ?> m when m.isEmpty() -> b.append("{}");
            default -> b.append(quote(String.valueOf(v)));
        }
    }

    private static String quote(String s) {
        StringBuilder b = new StringBuilder("\"");
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '"' -> b.append("\\\"");
                case '\\' -> b.append("\\\\");
                case '\n' -> b.append("\\n");
                case '\r' -> b.append("\\r");
                case '\t' -> b.append("\\t");
                case '\b' -> b.append("\\b");
                case '\f' -> b.append("\\f");
                default -> {
                    if (c < 0x20 || c == 0x7f) b.append(String.format("\\u%04x", (int) c));
                    else b.append(c);
                }
            }
        }
        return b.append('"').toString();
    }
}
