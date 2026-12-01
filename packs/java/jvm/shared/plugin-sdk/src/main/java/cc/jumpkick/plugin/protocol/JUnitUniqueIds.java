// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.protocol;

import java.util.function.BiConsumer;
import org.jspecify.annotations.Nullable;

/**
 * Dependency-free string walk over a JUnit Platform {@code UniqueId}
 * ({@code [engine:…]/[class:…]/[method:…]}) — the fallback grammar both sides of the test fork
 * share. The runner ({@code JUnitUniqueId}) prefers the platform-typed
 * {@code UniqueId.parse} and falls back here for a malformed id; the engine
 * ({@code JUnitLauncher}) has no junit-platform on its classpath and uses this walk whenever a
 * JSONL event lacks the split {@code testClass}/{@code testEngine} fields. One owner, so a
 * Platform quirk (the {@code [nested-class:…]} → {@code $} join, the {@code %XX} escape set)
 * cannot diverge across the fork.
 *
 * <p>Two engine grammars are read. Jupiter names the class and method in segments of their own.
 * Vintage (JUnit 4) names the class in {@code [runner:…]} and every node below it in
 * {@code [test:…]} with the JUnit 4 display name: {@code method(class)} for a test, the bare class
 * name for a suite member.
 *
 * <p>Vendored into the runner jar, which rides the user's test JVM — this class must stay
 * release-17 clean like the rest of {@code :plugin-sdk}.
 */
public final class JUnitUniqueIds {

    private JUnitUniqueIds() {}

    /** Engine id from {@code [engine:junit-jupiter]}, or empty. */
    public static String engineOf(@Nullable String id) {
        return segment(id, "engine");
    }

    /**
     * Binary class name: {@code [class:Outer]/[nested-class:Inner]} → {@code Outer$Inner}.
     * Empty when the id carries no {@code [class:…]} segment.
     */
    public static String classOf(@Nullable String id) {
        if (id == null) return "";
        String outer = segment(id, "class");
        if (outer.isEmpty()) return vintageClassOf(id);
        StringBuilder sb = new StringBuilder(outer);
        // Multiple nested-class segments are rare; take all in order.
        int from = 0;
        while (true) {
            int i = id.indexOf("[nested-class:", from);
            if (i < 0) break;
            int start = i + "[nested-class:".length();
            int end = id.indexOf(']', start);
            if (end < 0) break;
            sb.append('$').append(percentDecode(id.substring(start, end).trim()));
            from = end + 1;
        }
        return sb.toString();
    }

    /**
     * Method label: a plain {@code [method:…]}, an ArchUnit rule field ({@code [field:…]}), or a
     * {@code @ParameterizedTest} / {@code @TestTemplate} / {@code @TestFactory} template with its
     * invocation path appended ({@code m()[#1/#2]}). Empty when the id names no method-ish segment.
     */
    public static String methodOf(@Nullable String id) {
        if (id == null) return "";
        String method = segment(id, "method");
        if (!method.isEmpty()) return method;
        String field = segment(id, "field");
        if (!field.isEmpty()) return field;
        String template = segment(id, "test-template");
        if (template.isEmpty()) template = segment(id, "test-factory");
        if (template.isEmpty()) return vintageMethodOf(id);
        String invocation = invocationPath(id);
        if (invocation.isEmpty()) return template;
        return template + "[" + invocation + "]";
    }

    /**
     * The class of a Vintage node: the innermost {@code [test:…]} that names one — as the owner of a
     * {@code method(class)} display name or as a bare class name — else the {@code [runner:…]}.
     * Read from the innermost segment out, so a node of a deeply nested suite (guava's testers)
     * costs one segment, not every one above it.
     */
    private static String vintageClassOf(String id) {
        int close = id.length();
        while (true) {
            int[] seg = lastSegment(id, close);
            if (seg == null) break;
            String type = id.substring(seg[0] + 1, seg[1]).trim();
            if (type.equals("test") || type.equals("dynamic")) {
                String value = percentDecode(id.substring(seg[1] + 1, seg[2]).trim());
                int open = junit4Display(value);
                if (open > 0) return value.substring(open + 1, value.length() - 1);
                if (isClassName(value, 0, value.length())) return value;
            }
            close = seg[0];
        }
        return segment(id, "runner");
    }

    /** The method of a Vintage test: the innermost {@code method(class)} display name's method part. */
    private static String vintageMethodOf(String id) {
        int close = id.length();
        while (true) {
            int[] seg = lastSegment(id, close);
            if (seg == null) return "";
            String type = id.substring(seg[0] + 1, seg[1]).trim();
            if (type.equals("test") || type.equals("dynamic")) {
                String value = percentDecode(id.substring(seg[1] + 1, seg[2]).trim());
                int open = junit4Display(value);
                if (open > 0) return value.substring(0, open);
            }
            close = seg[0];
        }
    }

    /**
     * The last whole {@code [type:value]} segment of {@code id} that ends before {@code before}: its
     * {@code [}, its {@code :} and its {@code ]}; null when none. The same segments {@link
     * #forEachSegment} reads, found from the end.
     */
    private static int @Nullable [] lastSegment(String id, int before) {
        int open = id.lastIndexOf('[', before - 1);
        while (open >= 0) {
            int colon = id.indexOf(':', open);
            int close = id.indexOf(']', open);
            if (colon >= 0 && close >= 0 && colon < close && close < before) return new int[] {open, colon, close};
            open = open == 0 ? -1 : id.lastIndexOf('[', open - 1);
        }
        return null;
    }

    /**
     * Where the {@code (} of a JUnit 4 display name {@code method(class)} is (the pattern {@code
     * (.+)\(([A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*)\)}, without its backtracking): the last one, with a binary class name after
     * it up to the closing {@code )} that ends the value and a method of one or more characters,
     * none a line terminator, before it; -1 when the value is not one.
     */
    static int junit4Display(String value) {
        int n = value.length();
        if (n < 4 || value.charAt(n - 1) != ')') return -1;
        int open = value.lastIndexOf('(', n - 2);
        if (open < 1 || !isClassName(value, open + 1, n - 1)) return -1;
        for (int i = 0; i < open; i++) {
            char c = value.charAt(i);
            if (c == '\n' || c == '\r' || c == '\u0085' || c == '\u2028' || c == '\u2029') return -1;
        }
        return open;
    }

    /** Whether {@code s[from, to)} is a binary class name: {@code [A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*}. */
    static boolean isClassName(String s, int from, int to) {
        if (from >= to) return false;
        boolean start = true;
        for (int i = from; i < to; i++) {
            char c = s.charAt(i);
            if (start) {
                if (!(isAsciiLetter(c) || c == '_' || c == '$')) return false;
                start = false;
            } else if (c == '.') {
                start = true;
            } else if (!(isAsciiLetter(c) || c == '_' || c == '$' || isWordChar(c))) {
                return false;
            }
        }
        return !start;
    }

    private static boolean isAsciiLetter(char c) {
        return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z');
    }

    /** {@code \w} as java.util.regex reads it without UNICODE_CHARACTER_CLASS: [a-zA-Z_0-9]. */
    private static boolean isWordChar(char c) {
        return isAsciiLetter(c) || c == '_' || (c >= '0' && c <= '9');
    }

    /** Every {@code [type:value]} segment in id order, values percent-decoded. */
    private static void forEachSegment(String id, BiConsumer<String, String> segment) {
        int from = 0;
        while (true) {
            int open = id.indexOf('[', from);
            if (open < 0) break;
            int colon = id.indexOf(':', open);
            int close = id.indexOf(']', open);
            if (colon < 0 || close < 0 || colon > close) break;
            segment.accept(
                    id.substring(open + 1, colon).trim(),
                    percentDecode(id.substring(colon + 1, close).trim()));
            from = close + 1;
        }
    }

    /**
     * Every invocation-ish segment's value in id order, {@code /}-joined — nested dynamic
     * containers keep their indices, so sibling dynamic tests with the same leaf index
     * ({@code #1/#2} vs {@code #3/#2}) stay distinguishable.
     */
    private static String invocationPath(String id) {
        StringBuilder sb = new StringBuilder();
        forEachSegment(id, (type, value) -> {
            switch (type) {
                case "test-template-invocation", "test-factory-invocation", "dynamic-container", "dynamic-test" -> {
                    if (sb.length() > 0) sb.append('/');
                    sb.append(value);
                }
                default -> {}
            }
        });
        return sb.toString();
    }

    /** Value of the first {@code [key:value]} segment, percent-decoded, or empty. */
    public static String segment(@Nullable String id, String key) {
        if (id == null) return "";
        String needle = "[" + key + ":";
        int i = id.indexOf(needle);
        if (i < 0) return "";
        int start = i + needle.length();
        int end = id.indexOf(']', start);
        if (end < 0) return "";
        return percentDecode(id.substring(start, end).trim());
    }

    /**
     * Decode {@code %XX} the way JUnit Platform writes unique-id strings
     * ({@code int[]} → {@code int%5B%5D}). Malformed escapes are left intact so a truncated id
     * still yields a usable label.
     */
    public static String percentDecode(@Nullable String raw) {
        if (raw == null || raw.isEmpty() || raw.indexOf('%') < 0) return raw == null ? "" : raw;
        StringBuilder out = new StringBuilder(raw.length());
        for (int i = 0; i < raw.length(); i++) {
            char c = raw.charAt(i);
            if (c == '%' && i + 2 < raw.length()) {
                int hi = hexVal(raw.charAt(i + 1));
                int lo = hexVal(raw.charAt(i + 2));
                if (hi >= 0 && lo >= 0) {
                    out.append((char) ((hi << 4) | lo));
                    i += 2;
                    continue;
                }
            }
            out.append(c);
        }
        return out.toString();
    }

    private static int hexVal(char c) {
        if (c >= '0' && c <= '9') return c - '0';
        if (c >= 'A' && c <= 'F') return c - 'A' + 10;
        if (c >= 'a' && c <= 'f') return c - 'a' + 10;
        return -1;
    }
}
