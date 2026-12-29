// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.java.compiler.Regeneration.NotEnough;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Collection;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import sbt.internal.inc.Analysis;
import scala.jdk.javaapi.CollectionConverters;
import xsbti.FileConverter;

/**
 * Types that are new since the last compile, and the sources in which one may take the place of the
 * type a simple name meant: a class {@code Integer} beside a source is the {@code Integer} it names
 * from then on, and no longer {@code java.lang}'s; and so is, or is ambiguous, one that comes into a
 * package a source imports whole. No dependency of the last compile leads to such a source. New types
 * are those a source of the compile declares and the analysis does not know, and those in the class
 * directories on the class path, other members' and the module's own under its tests, that were not
 * there. A new version of a library's jar is not looked into.
 */
final class NewNames {

    private static final String FILE = "visible-types";

    private static final Pattern PACKAGE = Pattern.compile("(?m)^\\s*package\\s+([\\w.$\\p{L}]+)\\s*;");

    private final Path workdir;
    private final List<Path> sources;
    private final Set<Path> given;
    private final FileConverter converter;

    /** The last compile's analysis; null for a compile of every source. */
    private final @Nullable Analysis previous;

    /** {@code <package path>/<name>} of each top-level type of the class directories. */
    private final Set<String> visible = new TreeSet<>();

    private boolean listed;

    /** {@code given}: the sources this compile was already told to take. */
    NewNames(Path workdir, List<Path> sources, Set<Path> given, @Nullable Analysis previous, FileConverter converter) {
        this.workdir = workdir;
        this.sources = sources;
        this.given = given;
        this.previous = previous;
        this.converter = converter;
    }

    /** A class directory holds the file {@code name}. */
    void sees(String name) {
        if (name.endsWith(".class") && name.indexOf('$') < 0) {
            visible.add(name.substring(0, name.length() - ".class".length()));
        }
    }

    /** Every class directory was listed. */
    void onClasspath() {
        listed = true;
        if (previous == null) return;
        try {
            Path file = workdir.resolve(FILE);
            if (!Files.isRegularFile(file)) {
                // What was there last time is not known, nor then what is new.
                if (!visible.isEmpty()) throw NotEnough.whole("the class path of the last compile is not known");
                return;
            }
            List<String> was = Files.readAllLines(file, StandardCharsets.UTF_8);
            if (!was.isEmpty() && was.get(0).equals(digest())) return;
            Set<String> added = new HashSet<>(visible);
            was.forEach(added::remove);
            Map<String, Set<String>> byPackage = new HashMap<>();
            for (String type : added) {
                int slash = type.lastIndexOf('/');
                String in = slash < 0 ? "" : type.substring(0, slash).replace('/', '.');
                byPackage.computeIfAbsent(in, k -> new HashSet<>()).add(type.substring(slash + 1));
            }
            take(byPackage, Set.of());
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /** javac is about to compile {@code compiled}. */
    void starting(Collection<Path> compiled) {
        if (previous == null || compiled.size() >= sources.size()) return;
        try {
            Map<String, Set<String>> byPackage = new HashMap<>();
            for (Path source : compiled) {
                if (!source.toString().endsWith(".java")) continue;
                String text = text(source);
                Set<String> added = Declared.typeNames(text);
                added.removeAll(known(source));
                if (added.isEmpty()) continue;
                added.retainAll(Declared.membersOf(source));
                if (!added.isEmpty()) {
                    byPackage
                            .computeIfAbsent(packageOf(text), k -> new HashSet<>())
                            .addAll(added);
                }
            }
            take(byPackage, new HashSet<>(compiled));
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /** The simple names of the types the last compile had from {@code source}. */
    private Set<String> known(Path source) {
        Set<String> names = new HashSet<>();
        if (previous == null) return names;
        for (String name :
                CollectionConverters.asJava(previous.relations().classNames(converter.toVirtualFile(source)))) {
            names.add(name.substring(Math.max(name.lastIndexOf('.'), name.lastIndexOf('$')) + 1));
        }
        return names;
    }

    /** Asks for the sources that may mean one of {@code added}, by package, unless they are {@code compiled}. */
    private void take(Map<String, Set<String>> added, Set<Path> compiled) throws IOException {
        if (added.isEmpty()) return;
        Set<Path> more = new LinkedHashSet<>();
        for (Path source : sources) {
            if (compiled.contains(source) || given.contains(source)) continue;
            String text = text(source);
            for (Map.Entry<String, Set<String>> e : added.entrySet()) {
                boolean sees = packageOf(text).equals(e.getKey())
                        || text.contains("import " + e.getKey() + ".")
                        || text.contains("import static " + e.getKey() + ".");
                if (sees && e.getValue().stream().anyMatch(name -> mentions(text, name))) more.add(source);
            }
        }
        if (!more.isEmpty()) throw NotEnough.without(more);
    }

    private static boolean mentions(String text, String name) {
        for (int at = text.indexOf(name); at >= 0; at = text.indexOf(name, at + 1)) {
            int end = at + name.length();
            if ((at == 0 || !Character.isJavaIdentifierPart(text.charAt(at - 1)))
                    && (end == text.length() || !Character.isJavaIdentifierPart(text.charAt(end)))) return true;
        }
        return false;
    }

    private static String packageOf(String text) {
        Matcher m = PACKAGE.matcher(text);
        return m.find() ? m.group(1) : "";
    }

    private static String text(Path source) throws IOException {
        return new String(Files.readAllBytes(source), StandardCharsets.UTF_8);
    }

    private String digest() {
        return "# " + Hashing.sha256Hex(String.join("\n", visible));
    }

    /** Keeps what was visible to a compile that passed. */
    void passed() throws IOException {
        if (!listed) return;
        Path file = workdir.resolve(FILE);
        String digest = digest();
        if (Files.isRegularFile(file)) {
            try (var lines = Files.newBufferedReader(file, StandardCharsets.UTF_8)) {
                if (digest.equals(lines.readLine())) return;
            }
        }
        AtomicWrites.replace(file, digest + "\n" + String.join("\n", visible) + "\n");
    }
}
