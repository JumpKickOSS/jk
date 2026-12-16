// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Map;

/**
 * The edits a change makes to one source file, by character offsets into its text, turned into
 * the pack contract's span edits (1-based lines and byte columns, each with the text it replaces).
 * Insertions at one offset join in the order made; an insertion at the start of a replaced span
 * joins it, so no two edits overlap.
 */
final class FileEdits {

    /** One edit: {@code [start, end)} of the text becomes {@code text}. */
    record Edit(int start, int end, String text) {}

    final String path;
    final String text;
    private final List<Edit> edits = new ArrayList<>();

    FileEdits(String path, String text) {
        this.path = path;
        this.text = text;
    }

    void replace(int start, int end, String with) {
        if (start < 0 || end < start || end > text.length())
            throw new IllegalArgumentException(path + ": no span " + start + ".." + end);
        if (text.substring(start, end).equals(with)) return;
        Edit e = new Edit(start, end, with);
        if (!edits.contains(e)) edits.add(e);
    }

    void insert(int at, String with) {
        replace(at, at, with);
    }

    /** Deletes the line holding {@code [start, end)}, and one blank line after it when one is before it too. */
    void deleteLine(int start, int end) {
        int s = text.lastIndexOf('\n', start - 1) + 1;
        int e = text.indexOf('\n', end);
        e = e < 0 ? text.length() : e + 1;
        if (!text.substring(s, start).isBlank() || !text.substring(end, e).isBlank()) {
            replace(start, end, "");
            return;
        }
        boolean blankBefore =
                s == 0 || s >= 2 && text.charAt(s - 2) == '\n' || s >= 3 && text.startsWith("\r\n", s - 3);
        int next = text.indexOf('\n', e);
        if (blankBefore && next >= 0 && text.substring(e, next).isBlank()) e = next + 1;
        replace(s, e, "");
    }

    boolean isEmpty() {
        return edits.isEmpty();
    }

    /** The text after the edits. */
    String applied() {
        StringBuilder b = new StringBuilder(text);
        for (Edit e : merged().reversed()) b.replace(e.start, e.end, e.text);
        return b.toString();
    }

    /** The edits sorted, an insertion joined to the edit starting where it is. */
    List<Edit> merged() {
        List<Edit> sorted = new ArrayList<>(edits);
        sorted.sort(Comparator.comparingInt(Edit::start).thenComparingInt(e -> e.end() == e.start() ? 0 : 1));
        List<Edit> out = new ArrayList<>();
        for (Edit e : sorted) {
            if (!out.isEmpty()) {
                Edit last = out.getLast();
                if (last.start() == last.end() && last.start() == e.start()) {
                    out.set(out.size() - 1, new Edit(e.start(), e.end(), last.text() + e.text()));
                    continue;
                }
                if (e.start() < last.end())
                    throw new IllegalStateException(path + ": overlapping edits at " + e.start());
            }
            out.add(e);
        }
        return out;
    }

    /** The edits as the contract's SpanEdit objects. */
    List<Object> spanEdits() {
        List<Object> out = new ArrayList<>();
        for (Edit e : merged()) {
            int[] a = pos(e.start());
            int[] b = pos(e.end());
            out.add(J.obj(
                    "path", path,
                    "line", a[0],
                    "col", a[1],
                    "endLine", b[0],
                    "endCol", b[1],
                    "old", text.substring(e.start(), e.end()),
                    "new", e.text()));
        }
        return out;
    }

    /** The 1-based line and byte column of character offset {@code at}. */
    int[] pos(int at) {
        int line = 1;
        int lineStart = 0;
        for (int i = 0; i < at; i++) {
            if (text.charAt(i) == '\n') {
                line++;
                lineStart = i + 1;
            }
        }
        return new int[] {line, text.substring(lineStart, at).getBytes(StandardCharsets.UTF_8).length + 1};
    }

    /** Every file's span edits, the files sorted by path. */
    static List<Object> spanEdits(Map<String, FileEdits> byPath) {
        List<Object> out = new ArrayList<>();
        byPath.values().stream()
                .filter(f -> !f.isEmpty())
                .sorted(Comparator.comparing(f -> f.path))
                .forEach(f -> out.addAll(f.spanEdits()));
        return out;
    }
}
