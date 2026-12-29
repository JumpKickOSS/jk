// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.util.MinimalToml;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;

/**
 * Takes string values out of a rendered {@code jk.toml}, or rewrites them, leaving the rest of its
 * text as it is. A value that goes takes with it what means nothing without it: its key; the whole
 * argv it is an argument of; the repository whose {@code url} it was.
 */
final class TomlEdits {

    /** What becomes of the string {@code value} under {@code key} (a dotted path): null takes it out. */
    interface Rule {
        @Nullable
        String keep(String key, String value);
    }

    private record Edit(int from, int to, String text) {}

    private final String src;
    private final Rule rule;
    private final List<Edit> edits = new ArrayList<>();
    private int at;

    private TomlEdits(String src, Rule rule) {
        this.src = src;
        this.rule = rule;
    }

    static String apply(String toml, Rule rule) {
        TomlEdits walk = new TomlEdits(toml, rule);
        walk.document();
        StringBuilder out = new StringBuilder(toml);
        for (int i = walk.edits.size() - 1; i >= 0; i--) {
            Edit e = walk.edits.get(i);
            out.replace(e.from(), e.to(), e.text());
        }
        return out.toString();
    }

    private void document() {
        String table = "";
        while (at < src.length()) {
            int start = at;
            blanks();
            if (at >= src.length()) return;
            char c = src.charAt(at);
            if (c == '#') {
                line();
            } else if (c == '[') {
                int head = at;
                line();
                table = String.join(
                        ".", Toml.parseDottedKey(src.substring(head, at).replaceAll("^\\[+|\\]+\\s*(#.*)?\\s*$", "")));
            } else {
                String key = table.isEmpty() ? key() : table + "." + key();
                int before = edits.size();
                boolean stays = value(key);
                line();
                if (!stays) cut(before, start, at, "");
            }
        }
    }

    /** Reads the value at {@link #at}; false when it goes. */
    private boolean value(String key) {
        blanks();
        char c = src.charAt(at);
        if (c == '"' || c == '\'') return string(key);
        if (c == '[') return array(key);
        if (c == '{') return inlineTable(key);
        while (at < src.length() && ",]}#\n".indexOf(src.charAt(at)) < 0) at++;
        return true;
    }

    private boolean string(String key) {
        int from = at;
        String value = text();
        String kept = rule.keep(key, value);
        if (kept == null) return false;
        if (!kept.equals(value)) edits.add(new Edit(from, at, MinimalToml.quote(kept)));
        return true;
    }

    private boolean array(String key) {
        int open = at++;
        int gone = 0;
        int size = 0;
        int option = -1; // where an element that is an option's name starts: the next one is its value
        for (int start = at; ; start = at) {
            blanks();
            if (src.charAt(at) == ']') break;
            char kind = src.charAt(at);
            String said = kind == '"' || kind == '\'' ? peek() : "";
            int before = edits.size();
            boolean stays = value(key);
            blanks();
            boolean comma = src.charAt(at) == ',';
            if (comma) at++;
            size++;
            if (!stays) {
                gone++;
                cut(before, entry(option >= 0 && !said.startsWith("-") ? option : start, comma), at, "");
            }
            option = stays && said.startsWith("-") && said.indexOf('=') < 0 ? start : -1;
        }
        at++;
        // An argument list within a list is a command: without one of its arguments it is another command.
        return gone == 0 || gone < size && !nested(open);
    }

    /** Whether the array that opens at {@code open} is an element of another. */
    private boolean nested(int open) {
        int i = open - 1;
        while (i >= 0 && Character.isWhitespace(src.charAt(i))) i--;
        return i >= 0 && (src.charAt(i) == '[' || src.charAt(i) == ',');
    }

    private boolean inlineTable(String key) {
        at++;
        boolean whole = true;
        for (int start = at; ; start = at) {
            blanks();
            if (src.charAt(at) == '}') break;
            String name = key();
            int before = edits.size();
            boolean stays = value(key + "." + name);
            blanks();
            boolean comma = src.charAt(at) == ',';
            if (comma) at++;
            if (stays) continue;
            if (name.equals("url")) whole = false;
            cut(before, entry(start, comma), at, comma ? "" : " ");
        }
        at++;
        return whole;
    }

    /** Where the entry at {@code start} is cut from: the last one, with no comma after it, takes the one before. */
    private int entry(int start, boolean comma) {
        return !comma && src.charAt(start - 1) == ',' ? start - 1 : start;
    }

    /** Takes {@code from} to {@code to} out, in place of the edits within it, which follow {@code before}. */
    private void cut(int before, int from, int to, String text) {
        while (edits.size() > before) edits.removeLast();
        while (!edits.isEmpty() && edits.getLast().to() > from)
            from = Math.min(from, edits.removeLast().from());
        edits.add(new Edit(from, to, text));
    }

    /** A key, dotted or not, and its {@code =}. */
    private String key() {
        int from = at;
        while (src.charAt(at) != '=') {
            char c = src.charAt(at);
            if (c == '"' || c == '\'') text();
            else at++;
        }
        return String.join(".", Toml.parseDottedKey(src.substring(from, at++).strip()));
    }

    private String peek() {
        int from = at;
        String value = text();
        at = from;
        return value;
    }

    /** The string that starts at {@link #at}, which moves past it. */
    private String text() {
        int from = at;
        char quote = src.charAt(at);
        String close = String.valueOf(quote);
        if (src.startsWith(close.repeat(3), at)) close = close.repeat(3);
        at += close.length();
        while (!src.startsWith(close, at)) at += quote == '"' && src.charAt(at) == '\\' ? 2 : 1;
        at += close.length();
        while (close.length() == 3 && at < src.length() && src.charAt(at) == quote) at++;
        return String.valueOf(Toml.parse("v = " + src.substring(from, at)).getString("v"));
    }

    private void line() {
        int end = src.indexOf('\n', at);
        at = end < 0 ? src.length() : end + 1;
    }

    private void blanks() {
        while (at < src.length()) {
            if (Character.isWhitespace(src.charAt(at))) at++;
            else if (src.charAt(at) == '#') line();
            else return;
        }
    }
}
