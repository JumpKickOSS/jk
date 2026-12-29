// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.UnreadableDirectory;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.function.UnaryOperator;
import org.jspecify.annotations.Nullable;

/**
 * The sources in a compile's folders that the compile does not take, so that a build says of each
 * what it leaves out: Java under {@code src/main/kotlin}, which Gradle does not compile
 * either, and Kotlin, Groovy or Scala in a folder whose Java alone is compiled ({@code extra-src}, a
 * suite's of its own). A class missing from the jar, or a test that never ran, is a passing build
 * otherwise.
 */
final class UncompiledSources {

    /** The languages by their files' suffix. */
    private static final Map<String, String> LANGUAGES = new LinkedHashMap<>();

    static {
        LANGUAGES.put(".java", "Java");
        LANGUAGES.put(".kt", "Kotlin");
        LANGUAGES.put(".groovy", "Groovy");
        LANGUAGES.put(".scala", "Scala");
    }

    private UncompiledSources() {}

    /**
     * What to say of the sources under {@code java} and {@code others} (member-relative folders, there
     * or not) that no compile takes: one sentence for each folder and language. {@code java} are the
     * folders whose {@code .java} files are compiled, {@code others} those whose Kotlin, Groovy and
     * Scala are; a folder may be there for being looked in alone ({@code beside}). {@code home}
     * gives the folder a language's sources belong in ({@code kotlin}: {@code src/main/kotlin}), {@code
     * extra} is the manifest's key that adds a folder of Java, null when there is none.
     */
    static List<String> said(
            Path member,
            Collection<String> java,
            Collection<String> others,
            Collection<String> beside,
            UnaryOperator<String> home,
            @Nullable String extra) {
        Set<Path> javaRoots = under(member, java);
        Set<Path> otherRoots = under(member, others);
        Set<String> folders = new LinkedHashSet<>(java);
        folders.addAll(others);
        folders.addAll(beside);
        List<String> out = new ArrayList<>();
        Set<Path> walked = new LinkedHashSet<>();
        for (String folder : folders) {
            Path root = SiblingGraph.norm(member.resolve(folder));
            boolean javaHere = within(root, javaRoots);
            if (javaHere && within(root, otherRoots)) continue;
            if (!Files.isDirectory(root) || within(root, walked)) continue;
            walked.add(root);
            Map<String, Set<String>> left = new LinkedHashMap<>();
            try {
                PathUtil.forEachRegularFile(root, MemberFolders.skip(root), (file, attrs) -> {
                    String name = file.getFileName().toString();
                    int dot = name.lastIndexOf('.');
                    String ext = dot < 0 ? "" : name.substring(dot);
                    if (!LANGUAGES.containsKey(ext)) return;
                    if (within(file, ext.equals(".java") ? javaRoots : otherRoots)) return;
                    left.computeIfAbsent(ext, e -> new TreeSet<>())
                            .add(SiblingGraph.norm(member)
                                    .relativize(file)
                                    .toString()
                                    .replace('\\', '/'));
                });
            } catch (IOException e) {
                throw UnreadableDirectory.of(root, e);
            }
            left.forEach((ext, files) -> out.add(sentence(ext, files, home, extra)));
        }
        return out;
    }

    private static String sentence(String ext, Set<String> files, UnaryOperator<String> home, @Nullable String extra) {
        String language = Objects.requireNonNull(LANGUAGES.get(ext));
        String belongs = home.apply(language.toLowerCase(Locale.ROOT));
        String first = files.iterator().next();
        String which = files.size() == 1
                ? first + " is not compiled"
                : first + " and " + (files.size() - 1) + " more " + language + " file" + (files.size() == 2 ? "" : "s")
                        + " are not compiled";
        String it = files.size() == 1 ? "it" : "them";
        if (ext.equals(".java")) {
            return which + ": Java is compiled from " + belongs + ". Move " + it + " there"
                    + (extra == null ? "" : ", or name the folder in " + extra);
        }
        return which + ": " + language + " is compiled from " + belongs + " alone. Move " + it + " there";
    }

    private static Set<Path> under(Path member, Collection<String> roots) {
        Set<Path> out = new LinkedHashSet<>();
        for (String r : roots) out.add(SiblingGraph.norm(member.resolve(r)));
        return out;
    }

    private static boolean within(Path p, Set<Path> roots) {
        for (Path r : roots) if (p.startsWith(r)) return true;
        return false;
    }
}
