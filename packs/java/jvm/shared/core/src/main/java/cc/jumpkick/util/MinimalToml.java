// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.util;

import java.util.LinkedHashMap;
import java.util.Map;
import java.util.regex.Pattern;

/**
 * TOML basic-string quoting ({@code \"} {@code \\} {@code \n}/{@code \r}/{@code \t},
 * and {@code \\uXXXX} for other controls).
 */
public final class MinimalToml {

    private static final Pattern BARE_KEY = Pattern.compile("[A-Za-z0-9_-]+");

    private MinimalToml() {}

    /** {@code value} as a TOML basic string, including the surrounding double quotes. */
    public static String quote(String value) {
        StringBuilder sb = new StringBuilder(value.length() + 2);
        sb.append('"');
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            switch (c) {
                case '"' -> sb.append("\\\"");
                case '\\' -> sb.append("\\\\");
                case '\n' -> sb.append("\\n");
                case '\r' -> sb.append("\\r");
                case '\t' -> sb.append("\\t");
                default -> {
                    if (c < 0x20 || c == 0x7f) sb.append(String.format("\\u%04x", (int) c));
                    else sb.append(c);
                }
            }
        }
        return sb.append('"').toString();
    }

    /** {@code name} as a TOML key: bare when the bare-key alphabet ({@code A-Za-z0-9_-}) holds it, else quoted. */
    public static String key(String name) {
        return BARE_KEY.matcher(name).matches() ? name : quote(name);
    }

    /**
     * Inverse of {@link #quote} for the minimal scanners: strip the surrounding quotes of a scalar
     * value and decode the escapes {@code quote} produces (backslash, quote, newline, CR, tab, and backslash-u escapes, plus
     * {@code \b \f} for TOML completeness). Literal ({@code '…'}) strings decode nothing. An
     * unquoted value keeps its old semantics: trailing same-line {@code #} comment dropped,
     * whitespace stripped. Unknown escapes pass through verbatim — a lenient scanner must not eat
     * bytes it doesn't understand.
     */
    public static String unquote(String v) {
        if (v.length() >= 2 && v.charAt(0) == '\'') {
            int end = v.indexOf('\'', 1);
            return end > 0 ? v.substring(1, end) : v.substring(1);
        }
        if (v.length() >= 2 && v.charAt(0) == '"') {
            StringBuilder sb = new StringBuilder(v.length());
            for (int i = 1; i < v.length(); i++) {
                char c = v.charAt(i);
                if (c == '"') break;
                if (c == '\\' && i + 1 < v.length()) {
                    char e = v.charAt(++i);
                    switch (e) {
                        case '"' -> sb.append('"');
                        case '\\' -> sb.append('\\');
                        case 'n' -> sb.append('\n');
                        case 'r' -> sb.append('\r');
                        case 't' -> sb.append('\t');
                        case 'b' -> sb.append('\b');
                        case 'f' -> sb.append('\f');
                        case 'u' -> {
                            if (i + 4 < v.length() && isHex4(v, i + 1)) {
                                sb.append((char) Integer.parseInt(v, i + 1, i + 5, 16));
                                i += 4;
                            } else {
                                sb.append('\\').append(e);
                            }
                        }
                        default -> sb.append('\\').append(e);
                    }
                    continue;
                }
                sb.append(c);
            }
            return sb.toString();
        }
        int hash = v.indexOf('#');
        return (hash >= 0 ? v.substring(0, hash) : v).strip();
    }

    /**
     * The root-level {@code key = scalar} pairs of {@code text}, values {@link #unquote unquoted}, in
     * file order. Reading stops at the first {@code [table]} header; comments and blank lines are
     * skipped. For the small state records jk writes with {@link #writeFlat}.
     */
    public static Map<String, String> readFlat(String text) {
        Map<String, String> out = new LinkedHashMap<>();
        for (String raw : text.split("\\R")) {
            String line = raw.strip();
            if (line.isEmpty() || line.startsWith("#")) continue;
            if (line.startsWith("[")) break;
            int eq = line.indexOf('=');
            if (eq <= 0) continue;
            String key = unquote(line.substring(0, eq).strip());
            out.put(key, unquote(line.substring(eq + 1).strip()));
        }
        return out;
    }

    /** {@code values} as root-level {@code key = "value"} lines; keys must be bare TOML keys. */
    public static String writeFlat(Map<String, String> values) {
        StringBuilder sb = new StringBuilder();
        for (var e : values.entrySet()) {
            sb.append(e.getKey()).append(" = ").append(quote(e.getValue())).append('\n');
        }
        return sb.toString();
    }

    private static boolean isHex4(String s, int from) {
        for (int k = from; k < from + 4; k++) {
            char c = s.charAt(k);
            boolean hex = (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F');
            if (!hex) return false;
        }
        return true;
    }
}
