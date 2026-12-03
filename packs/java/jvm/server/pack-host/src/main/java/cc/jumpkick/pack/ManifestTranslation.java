// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildParseException;
import java.time.LocalDate;
import java.time.LocalDateTime;
import java.time.LocalTime;
import java.time.OffsetDateTime;
import java.time.format.DateTimeFormatter;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlTable;

/**
 * jkd's jk.toml format read as the flat text jk's own model knows: the pack's edge, so the engine
 * code this host reuses ({@code JkBuildParser}, {@code TomlScan} and everything above them) never
 * learns the new format.
 *
 * <p>jkd's format keeps at the top level only what every language has and puts the JVM settings
 * under the pack's table, {@code [java]}. The translation is the inverse of jkd's rewriter
 * ({@code packs/java/manifest} in the jkd repository): {@code [java] version} becomes {@code java};
 * every other {@code java.<key>} becomes {@code <key>}, so {@code [java.test]} and {@code
 * [java.publish]} merge back into {@code [test]} and {@code [publish]}; {@code [workspace.java]}
 * and {@code [profiles.<name>.java]} lose their {@code java} segment; and, for a workspace jk's
 * engine reads as its own (one with a jk-format lock), {@code [workspace] members} becomes {@code
 * modules}. A key written in both halves of a split table is an error.
 *
 * <p>The text is re-encoded: comments go, the order of keys within each table stays (dependency
 * order is classpath order), and positions in a message from jk's model refer to the translated
 * text, not the file.
 */
final class ManifestTranslation {

    private ManifestTranslation() {}

    /** The pack's table, and so the segment the translation removes. */
    static final String PACK = "java";

    /**
     * {@code text} (jkd's format) as jk's flat format. {@code modules}: write {@code [workspace]
     * members} as {@code modules}, so jk's own workspace locator finds the root. Text that is not
     * valid TOML comes back unchanged, for jk's parser to report at its own position.
     */
    static String toFlat(String text, boolean modules) {
        TomlParseResult doc = Toml.parse(text);
        if (doc.hasErrors()) return text;
        Map<String, Object> out = new LinkedHashMap<>();
        walk(doc, new ArrayList<>(), out, modules);
        StringBuilder b = new StringBuilder();
        emit(b, List.of(), out);
        return b.toString();
    }

    /**
     * {@code flat} (this class's output) without jkd's member list ({@code [workspace] members},
     * {@code exclude}): the text a root that lists itself is parsed with as the module it is, which
     * jk's model refuses beside those keys. Everything else of the root keeps its [workspace].
     */
    static String withoutMemberList(String flat) {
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
     * The tables of {@code text} (a root's manifest, in jkd's format or already flat) that its
     * members inherit, as jk's flat text: the profiles, the test suites (with the rest of {@code
     * [test]}, which nothing takes from a root), {@code [publish]}, {@code [image]} and {@code
     * [env]} ({@link RootInheritance}). Everything else of the root (its own dependencies, its member
     * list, another pack's tables) is left out, so the text parses as a module whatever the root
     * holds. "" when it holds none of them or is not valid TOML.
     */
    static String inheritedTables(String text) {
        TomlParseResult doc = Toml.parse(text);
        if (doc.hasErrors()) return "";
        Map<String, Object> out = new LinkedHashMap<>();
        walk(doc, new ArrayList<>(), out, false);
        out.keySet().retainAll(RootInheritance.TABLES);
        StringBuilder b = new StringBuilder();
        emit(b, List.of(), out);
        return b.toString();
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
