// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.config.StampedMemo.FileStamp;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicLong;
import lombok.AccessLevel;
import lombok.RequiredArgsConstructor;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;
import org.tomlj.TomlTable;

/**
 * A TOML file for a reader that wants a few keys of it: whatever way a key is spelled (under a
 * header, dotted, in an inline table, quoted) it reads as {@link JkBuildParser} reads it, because
 * both read the same parse. An absent or unreadable file has no keys, and a malformed one those
 * before the fault; refusing it is the full parser's business.
 *
 * <p>Each file is parsed once while it stands. Every manifest, config and lock-head reader asks
 * here, so a build that asks one manifest twenty questions pays one read and one parse.
 */
@RequiredArgsConstructor(access = AccessLevel.PRIVATE)
public final class TomlFile {

    private final TomlTable root;

    private static final TomlFile ABSENT = new TomlFile(JavaTable.EMPTY);

    /** Files either memo holds before it starts over: above any one workspace's manifests. */
    private static final int MEMO_ENTRIES = 4_096;

    private static final StampedMemo<Path, Stamp, TomlParseResult> PARSED = StampedMemo.bounded(MEMO_ENTRIES);

    /** The part of each file before its first array of tables; see {@link #head}. */
    private static final StampedMemo<Path, FileStamp, TomlFile> HEADS = StampedMemo.bounded(MEMO_ENTRIES);

    private static final AtomicLong ASKED = new AtomicLong();

    private static final AtomicLong PARSES = new AtomicLong();

    /** A file's stat, and its text while the stat is too fresh to vouch for it. */
    private record Stamp(FileStamp stat, @Nullable String text) {}

    /** Where a file's text comes from, asked only when the text is needed. */
    interface Text {
        String read() throws IOException;
    }

    /** {@code file}, parsed. */
    public static TomlFile read(Path file) {
        ASKED.incrementAndGet();
        try {
            return new TomlFile(parsed(file));
        } catch (IOException unreadable) {
            return ABSENT;
        }
    }

    /**
     * The part of {@code file} before its first {@code [[array-of-tables]]}, for a lock, whose writer
     * puts its scalars and toolchain tables first: a scalar of a megabyte lock costs a few lines.
     */
    public static TomlFile head(Path file) {
        Path key = file.toAbsolutePath().normalize();
        FileStamp stamp = FileStamp.of(key);
        return stamp == null ? ABSENT : HEADS.get(key, stamp, () -> readHead(key));
    }

    private static TomlFile readHead(Path file) {
        StringBuilder head = new StringBuilder();
        try (BufferedReader reader = Files.newBufferedReader(file)) {
            for (String line = reader.readLine(); line != null; line = reader.readLine()) {
                if (line.startsWith("[[")) break;
                head.append(line).append('\n');
            }
        } catch (IOException unreadable) {
            return ABSENT;
        }
        return new TomlFile(Toml.parse(head.toString()));
    }

    /** The parse of {@code file}, its errors with it. */
    static TomlParseResult parsed(Path file) throws IOException {
        return parsed(file, () -> Files.readString(file));
    }

    /** As {@link #parsed(Path)}, the text from {@code text} when it has to be read. */
    static TomlParseResult parsed(Path file, Text text) throws IOException {
        Path key = file.toAbsolutePath().normalize();
        FileStamp stat = FileStamp.of(key);
        if (stat == null) return parse(text.read());
        String fresh = stat.settled() ? null : text.read();
        try {
            return PARSED.get(key, new Stamp(stat, fresh), () -> {
                try {
                    return parse(fresh != null ? fresh : text.read());
                } catch (IOException e) {
                    throw new UncheckedIOException(e);
                }
            });
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    private static TomlParseResult parse(String text) {
        PARSES.incrementAndGet();
        return Toml.parse(text);
    }

    /** Drops {@code file}, for a writer that has just rewritten it. */
    public static void forget(Path file) {
        Path key = file.toAbsolutePath().normalize();
        PARSED.forget(key);
        HEADS.forget(key);
    }

    /** Test seam: {@link #read}s since the last {@link #clearCache}. */
    public static long asked() {
        return ASKED.get();
    }

    /** Test seam: whole files parsed since the last {@link #clearCache}. */
    public static long parses() {
        return PARSES.get();
    }

    /** Test seam: drops every file. */
    public static void clearCache() {
        PARSED.clear();
        HEADS.clear();
        ASKED.set(0);
        PARSES.set(0);
    }

    /** The value at {@code dotted}, a path of bare keys from the root: a quoted key with a dot in it is on none. */
    private @Nullable Object value(String dotted) {
        Object at = root;
        for (String key : dotted.split("\\.")) {
            if (!(at instanceof TomlTable table)) return null;
            at = table.get(List.of(key));
        }
        return at;
    }

    /** The string, number, boolean or date at {@code key}, as text; null when there is none. */
    public @Nullable String get(String key) {
        Object value = value(key);
        return value == null || value instanceof TomlTable || value instanceof TomlArray ? null : value.toString();
    }

    /** As {@link #get}, parsed as an int; {@code fallback} when absent or no number. */
    public int getInt(String key, int fallback) {
        String v = get(key);
        if (v == null) return fallback;
        try {
            return Integer.parseInt(v);
        } catch (NumberFormatException e) {
            return fallback;
        }
    }

    /** The strings of the array at {@code key}; empty when there is no array. */
    public List<String> strings(String key) {
        if (!(value(key) instanceof TomlArray array)) return List.of();
        List<String> out = new ArrayList<>(array.size());
        for (int i = 0; i < array.size(); i++) if (array.get(i) instanceof String s) out.add(s);
        return List.copyOf(out);
    }

    /** True when {@code key} holds a value or an array, an empty one too. */
    public boolean hasKey(String key) {
        Object value = value(key);
        return value != null && !(value instanceof TomlTable);
    }

    /** True when {@code key} is a table, however it is written. */
    public boolean hasTable(String key) {
        return value(key) instanceof TomlTable;
    }
}
