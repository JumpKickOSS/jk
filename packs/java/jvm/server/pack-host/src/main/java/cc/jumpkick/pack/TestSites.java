// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.test.SourceClassNames;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Where a failed case stands in the sources: the topmost frame of its stack in the test's own class
 * (or a class nested in it), as the file that declares that class and the frame's line. A frame names
 * a file without its directory, and a Kotlin or Groovy file may lie in any directory under any name,
 * so the file is the one of that name below the member's test sources that declares the class in its
 * package. None, or two, is no location: a person is never sent to the wrong file.
 */
final class TestSites {

    /** The key of a test action's spec that names the member's test sources: directories and single files. */
    static final String SPEC = "testSources";

    /**
     * The key of a test action's spec that names the directories of sources the build generates for
     * the test compile, below the member's outputs.
     */
    static final String SPEC_GENERATED = "generatedTestSources";

    private final List<Path> roots;
    private @Nullable Map<String, Set<Path>> byName;

    TestSites(List<Path> roots) {
        this.roots = List.copyOf(roots);
    }

    /** The sites of the suite {@code x} runs, whose results directory lies among the member's outputs. */
    static TestSites of(PackWorkerMain.Exec x, Map<String, Object> spec, Path results) {
        List<Path> roots = new ArrayList<>();
        for (String r : J.strs(spec, SPEC)) roots.add(x.cwd().resolve(r).normalize());
        for (String r : J.strs(spec, SPEC_GENERATED))
            roots.add(results.resolveSibling(r).normalize());
        return new TestSites(roots);
    }

    /** One frame of a stack: the class it names, the source file the class carries, the line. */
    record Frame(String className, String file, int line) {
        /** The frame {@code text} prints ({@code at app//com.example.FooTest.adds(FooTest.java:12)}), or null. */
        static @Nullable Frame parse(String text) {
            String s = text.strip();
            int open = s.lastIndexOf('(');
            int close = s.indexOf(')', open + 1);
            if (!s.startsWith("at ") || open < 0 || close < 0) return null;
            int colon = s.lastIndexOf(':', close);
            if (colon < open) return null; // Native Method, Unknown Source
            int method = s.lastIndexOf('.', open);
            if (method < 0) return null;
            String named = s.substring(3, method);
            int line;
            try {
                line = Integer.parseInt(s.substring(colon + 1, close));
            } catch (NumberFormatException e) {
                return null;
            }
            return line < 1
                    ? null
                    : new Frame(named.substring(named.lastIndexOf('/') + 1), s.substring(open + 1, colon), line);
        }

        /** The class the frame's lies in, itself when it is nested in none. */
        String topLevel() {
            int nested = className.indexOf('$');
            return nested <= 0 ? className : className.substring(0, nested);
        }
    }

    /** The location of the case in {@code container} that failed with {@code stack}, or null when it has none to show. */
    @Nullable
    Map<String, Object> locate(List<?> container, @Nullable String stack) {
        if (stack == null || container.isEmpty()) return null;
        for (String text : stack.split("\n")) {
            Frame f = Frame.parse(text);
            if (f == null || container.stream().noneMatch(c -> f.topLevel().equals(topLevel(String.valueOf(c))))) {
                continue;
            }
            Path file = declaring(f);
            return file == null ? null : J.obj("file", file.toString(), "line", f.line());
        }
        return null;
    }

    private static String topLevel(String container) {
        int nested = container.indexOf('$');
        return nested <= 0 ? container : container.substring(0, nested);
    }

    /** The one file of the frame's name that declares its class, or null. */
    private @Nullable Path declaring(Frame f) {
        Path found = null;
        for (Path file : named(f.file())) {
            if (!SourceClassNames.declares(file, f.topLevel())) continue;
            if (found != null) return null;
            found = file;
        }
        return found;
    }

    /** The test sources of this file name, the trees walked at the first failure that asks. */
    private synchronized Set<Path> named(String name) {
        Map<String, Set<Path>> index = byName;
        if (index == null) {
            index = new HashMap<>();
            for (Path root : roots) index(root, index);
            byName = index;
        }
        return index.getOrDefault(name, Set.of());
    }

    private static void index(Path root, Map<String, Set<Path>> index) {
        try {
            if (Files.isRegularFile(root)) {
                add(root, index);
            } else if (Files.isDirectory(root)) {
                PathUtil.forEachRegularFile(root, MemberFolders.skip(root), (f, a) -> add(f, index));
            }
        } catch (IOException e) {
            Log.debug("test sources below " + root + " not read for a failure's location", e);
        }
    }

    private static void add(Path file, Map<String, Set<Path>> index) {
        index.computeIfAbsent(file.getFileName().toString(), k -> new LinkedHashSet<>())
                .add(file);
    }
}
