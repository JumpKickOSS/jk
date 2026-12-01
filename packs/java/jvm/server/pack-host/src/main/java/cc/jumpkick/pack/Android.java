// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.FileVisitResult;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.SimpleFileVisitor;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * Android is not built by this release (the owner's decision of 2026-12-01 for 0.70.0; planned
 * after it, docs/roadmap.md decision 7). A member with an {@code [android]} table, and a Gradle
 * build that applies the Android Gradle Plugin, are refused before anything is resolved, fetched,
 * evaluated or written, with what to do meanwhile.
 */
final class Android {

    private Android() {}

    /** Why: the sentence every refusal carries (jk-examples' Android scenarios match it). */
    static final String NOT_BUILT = "Android is not built by this release of JumpKick";

    /** What to do meanwhile, after the reason. */
    static final String MEANWHILE = "build it with Gradle and the Android Gradle Plugin meanwhile;"
            + " Android is planned after the first release (docs/roadmap.md, decision 7)";

    /** The Android Gradle Plugin's ids, and a version catalog's or a script's alias of one. */
    private static final Pattern AGP = Pattern.compile(
            "[\"']com\\.android\\.(application|library|test|dynamic-feature|asset-pack|kotlin\\.multiplatform\\.library)[\"']"
                    + "|\\bcom\\.android\\.tools\\.build:gradle\\b"
                    + "|\\blibs\\.plugins\\.android\\.(application|library|test|dynamic\\.feature)\\b");

    /** Directories a Gradle build's sources never live in. */
    private static final Set<String> SKIP = Set.of(".git", ".gradle", "build", "node_modules", ".idea", "target");

    /**
     * The files under {@code projectDir} (Gradle scripts, and the version catalogs under
     * {@code gradle/}) that apply or declare the Android Gradle Plugin, relative to it: empty for a
     * build without Android. A read only: nothing runs.
     */
    static List<String> gradleFiles(Path projectDir) throws IOException {
        List<String> found = new ArrayList<>();
        if (!Files.isDirectory(projectDir)) return found;
        Files.walkFileTree(projectDir, Set.of(), 12, new SimpleFileVisitor<>() {
            @Override
            public FileVisitResult preVisitDirectory(Path d, BasicFileAttributes attrs) {
                Path n = d.getFileName();
                return !d.equals(projectDir) && n != null && SKIP.contains(n.toString())
                        ? FileVisitResult.SKIP_SUBTREE
                        : FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFile(Path f, BasicFileAttributes attrs) throws IOException {
                String n = f.getFileName().toString();
                boolean script = n.endsWith(".gradle") || n.endsWith(".gradle.kts");
                boolean catalog = n.endsWith(".versions.toml")
                        && f.getParent() != null
                        && f.getParent().getFileName() != null
                        && f.getParent().getFileName().toString().equals("gradle");
                if ((script || catalog) && attrs.isRegularFile() && attrs.size() < (4 << 20)) {
                    String text = new String(Files.readAllBytes(f), StandardCharsets.UTF_8);
                    if (AGP.matcher(text).find())
                        found.add(projectDir.relativize(f).toString().replace('\\', '/'));
                }
                return FileVisitResult.CONTINUE;
            }

            @Override
            public FileVisitResult visitFileFailed(Path f, IOException e) {
                return FileVisitResult.CONTINUE;
            }
        });
        found.sort(null);
        return found;
    }

    /** The refusal of an import whose Gradle build applies the Android Gradle Plugin in {@code files}. */
    static String importRefusal(List<String> files) {
        int shown = Math.min(files.size(), 5);
        String named = String.join(", ", files.subList(0, shown))
                + (files.size() > shown ? " and " + (files.size() - shown) + " more" : "");
        return "jk import: not imported: " + NOT_BUILT + " (the Android Gradle Plugin in " + named
                + "), so nothing was imported or written: keep building it with Gradle and the Android"
                + " Gradle Plugin meanwhile; Android is planned after the first release"
                + " (docs/roadmap.md, decision 7)";
    }
}
