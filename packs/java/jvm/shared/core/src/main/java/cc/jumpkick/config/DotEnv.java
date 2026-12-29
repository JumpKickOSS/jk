// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * {@code .env} files family,so a project needs no {@code direnv},
 * {@code dotenv-cli}, or wrapper script to set its own variables.
 *
 * <h2>Dialect</h2>
 *
 * There is no {@code .env} specification and implementations disagree, so jk's is stated rather
 * than inferred:
 *
 * <ul>
 * <li>{@code KEY=value}, one per line; surrounding whitespace on both sides is trimmed
 * <li>{@code #} begins a comment; blank lines are ignored
 * <li>single quotes, double quotes or backticks may wrap a value, over several lines too, and are
 * removed; only blanks and a {@code #} comment may follow the closing one. A quote that is not closed
 * is part of a value that ends with its line, so the lines after it are read. Node's {@code
 * --env-file} and the dotenv package do the same
 * <li>escapes ({@code \\n}, {@code \\t}, {@code \\"}, {@code \\\\}) are honoured <b>only</b> inside
 * double quotes — the others are literal, as single quotes are in the shell
 * <li>a leading {@code export } is tolerated and ignored, so a file can double as something you
 * {@code source}
 * <li><b>no variable expansion inside the file.</b> {@code BAR=${FOO}/x} stores that text
 * verbatim. The file stays dumb; expansion happens in {@code jk.toml}, at whitelisted
 * positions only, where it can be reasoned about
 * </ul>
 *
 * <h2>What this deliberately does not do</h2>
 *
 * It does not read the environment, decide precedence, or search directories — {@link EnvLookup}
 * owns that. This class only turns bytes into a map, which is what makes the dialect testable on
 * its own. The Go side reads the same dialect ({@code internal/secrets/dotenv.go}).
 */
public final class DotEnv {

    private DotEnv() {}

    /** Parse {@code file}; a missing file is an empty map, not an error. */
    public static Map<String, String> read(Path file) {
        try {
            if (!Files.isRegularFile(file)) return Map.of();
            return parse(Files.readAllLines(file));
        } catch (IOException e) {
            // An unreadable.env must not fail a build: it is supplementary configuration, and the
            // variables it would have set surface as "unset" where they are actually used.
            return Map.of();
        }
    }

    /** Parse already-read lines. Later assignments to the same key win, as in every shell. */
    public static Map<String, String> parse(List<String> lines) {
        Map<String, String> out = new LinkedHashMap<>();
        for (int i = 0; i < lines.size(); i++) {
            String line = lines.get(i);
            if (i == 0 && line.startsWith("\ufeff")) line = line.substring(1); // Windows' editors write one
            line = line.stripLeading();
            if (line.startsWith("#")) continue;
            if (line.startsWith("export ") || line.startsWith("export\t")) {
                line = line.substring("export ".length()).stripLeading();
            }
            int eq = line.indexOf('=');
            if (eq < 0) continue; // not an assignment
            String key = line.substring(0, eq).strip();
            String raw = line.substring(eq + 1).stripLeading();
            int closes = closingLine(raw, lines, i);
            String value;
            if (closes > i) {
                String last = lines.get(closes);
                List<String> parts = new ArrayList<>();
                parts.add(raw.substring(1));
                parts.addAll(lines.subList(i + 1, closes));
                parts.add(last.substring(0, nextQuote(last, 0, raw.charAt(0))));
                value = unquoted(String.join("\n", parts), raw.charAt(0));
                i = closes;
            } else {
                value = value(raw.stripTrailing());
            }
            if (isValidKey(key)) out.put(key, value);
        }
        return out;
    }

    /**
     * The value a line alone holds. An unquoted one keeps a trailing inline comment out: {@code
     * FOO=bar # note} is {@code bar}, matching the shell and every dotenv implementation.
     */
    private static String value(String raw) {
        if (quoted(raw)) {
            char quote = raw.charAt(0);
            for (int at = nextQuote(raw, 1, quote); at > 0; at = nextQuote(raw, at + 1, quote)) {
                if (endsValue(raw, at + 1)) return unquoted(raw.substring(1, at), quote);
            }
        }
        int hash = raw.indexOf(" #");
        return hash >= 0 ? raw.substring(0, hash).strip() : raw;
    }

    /**
     * The line that closes the quote {@code raw}, the end of line {@code from}, opens and does not close
     * itself; -1 for none. The next such quote is the one that closes, and where something else follows it
     * none does.
     */
    private static int closingLine(String raw, List<String> lines, int from) {
        if (!quoted(raw) || nextQuote(raw, 1, raw.charAt(0)) > 0) return -1;
        for (int i = from + 1; i < lines.size(); i++) {
            int at = nextQuote(lines.get(i), 0, raw.charAt(0));
            if (at >= 0) return endsValue(lines.get(i), at + 1) ? i : -1;
        }
        return -1;
    }

    private static boolean quoted(String raw) {
        return !raw.isEmpty() && "'\"`".indexOf(raw.charAt(0)) >= 0;
    }

    /** Where the first quote of {@code line} at or after {@code from} is that may close a value, or -1. */
    private static int nextQuote(String line, int from, char quote) {
        for (int i = from; i < line.length(); i++) {
            char c = line.charAt(i);
            if (c == '\\' && quote == '"') {
                i++;
            } else if (c == quote) {
                return i;
            }
        }
        return -1;
    }

    /** Whether only blanks and a comment stand in {@code line} from {@code from} on. */
    private static boolean endsValue(String line, int from) {
        String rest = line.substring(from).strip();
        return rest.isEmpty() || rest.startsWith("#");
    }

    /** What {@code text}, between two quotes, stands for: escapes count inside double quotes alone. */
    private static String unquoted(String text, char quote) {
        return quote == '"' ? unescape(text) : text;
    }

    private static String unescape(String s) {
        StringBuilder out = new StringBuilder(s.length());
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c != '\\' || i + 1 >= s.length()) {
                out.append(c);
                continue;
            }
            char next = s.charAt(++i);
            switch (next) {
                case 'n' -> out.append('\n');
                case 't' -> out.append('\t');
                case 'r' -> out.append('\r');
                case '"' -> out.append('"');
                case '\\' -> out.append('\\');
                default -> out.append('\\').append(next); // unknown escape stays as written
            }
        }
        return out.toString();
    }

    /** Environment names: a letter or underscore, then letters, digits, underscores. */
    private static boolean isValidKey(String key) {
        if (key.isEmpty()) return false;
        char first = key.charAt(0);
        if (!Character.isLetter(first) && first != '_') return false;
        for (int i = 1; i < key.length(); i++) {
            char c = key.charAt(i);
            if (!Character.isLetterOrDigit(c) && c != '_') return false;
        }
        return true;
    }
}
