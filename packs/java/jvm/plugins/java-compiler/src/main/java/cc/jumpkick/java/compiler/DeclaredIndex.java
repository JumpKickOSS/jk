// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.AtomicWrites;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.Collection;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * What every source of a module declared ({@link Declared}) when its last compile passed, and the
 * digest of the class path it was compiled against. Kept in the compile state, only of a module whose
 * processors generate files: it is what a later compile holds an edit against ({@link Regeneration}).
 *
 * <p>One line for the class path, then five for each source: its path, its two digests, and the names,
 * annotations and types as numbers into one list of words on the second line, since they repeat.
 */
record DeclaredIndex(String classpath, Map<Path, Declared> sources) {

    private static final String FILE = "declared";

    /** The index kept in {@code workdir}; null when there is none that can be read. */
    static @Nullable DeclaredIndex read(Path workdir) throws IOException {
        Path file = workdir.resolve(FILE);
        if (!Files.isRegularFile(file)) return null;
        List<String> lines = Files.readAllLines(file, StandardCharsets.UTF_8);
        if (lines.size() < 2 || lines.size() % 5 != 2) return null;
        String[] words = lines.get(1).split(" ");
        Map<Path, Declared> sources = new HashMap<>();
        try {
            for (int i = 2; i < lines.size(); i += 5) {
                String[] digests = lines.get(i + 1).split(" ");
                sources.put(
                        Path.of(GeneratedProvenance.unescape(lines.get(i))),
                        new Declared(
                                digests[0],
                                digests[1],
                                words(lines.get(i + 2), words),
                                words(lines.get(i + 3), words),
                                words(lines.get(i + 4), words)));
            }
        } catch (InvalidPathException | NumberFormatException | IndexOutOfBoundsException damaged) {
            return null; // the compile goes whole, and writes it again
        }
        return new DeclaredIndex(lines.get(0), sources);
    }

    void write(Path workdir) throws IOException {
        Map<String, Integer> words = new LinkedHashMap<>();
        StringBuilder rows = new StringBuilder();
        for (Map.Entry<Path, Declared> e : sources.entrySet()) {
            Declared d = e.getValue();
            rows.append(GeneratedProvenance.escape(e.getKey().toString())).append('\n');
            rows.append(d.content()).append(' ').append(d.declarations()).append('\n');
            for (Set<String> some : List.of(d.names(), d.annotations(), d.types())) {
                numbers(some, words, rows);
            }
        }
        AtomicWrites.replace(workdir.resolve(FILE), classpath + "\n" + String.join(" ", words.keySet()) + "\n" + rows);
    }

    static void delete(Path workdir) throws IOException {
        Files.deleteIfExists(workdir.resolve(FILE));
    }

    private static void numbers(Collection<String> some, Map<String, Integer> words, StringBuilder out) {
        String sep = "";
        for (String word : some) {
            Integer n = words.get(word);
            if (n == null) {
                n = words.size();
                words.put(word, n);
            }
            out.append(sep).append(n.intValue());
            sep = " ";
        }
        out.append('\n');
    }

    private static Set<String> words(String line, String[] words) {
        Set<String> out = new TreeSet<>();
        if (line.isEmpty()) return out;
        for (String n : line.split(" ")) out.add(words[Integer.parseInt(n)]);
        return out;
    }
}
