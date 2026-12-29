// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.NamedRoots;
import cc.jumpkick.layout.TestSuites;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Predicate;

/**
 * Tests under a traditional module's {@code src} that no suite has: a folder whose name cannot be a
 * suite's ({@code src/integration.test/java}), or a suite's with its sources where no language's folder
 * is ({@code src/e2e/com/shop}). No run can take them, so each plan of tests says them: a green run
 * would pass for theirs.
 */
final class UnrunTests {

    private UnrunTests() {}

    /** A folder with a build of its own, a Maven plugin's test project say, is not this module's. */
    private static final List<String> BUILDS =
            List.of("pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts");

    /** One sentence for each folder of {@code src} that holds such tests. */
    static List<String> said(Members.Member m, Planner.Picked picked) {
        Path dir = SiblingGraph.norm(m.dir());
        Path src = dir.resolve("src");
        if (m.simpleLayout() || !Files.isDirectory(src)) return List.of();
        List<Path> taken = new ArrayList<>(NamedRoots.of(dir));
        for (Part part : Part.values()) for (String root : Langs.roots(m, part)) taken.add(dir.resolve(root));
        for (String suite : TestSuites.discover(dir, false)) taken.addAll(TestSuites.roots(dir, false, suite));
        // jk guard says these; resources are read, not compiled.
        taken.addAll(TestSuites.roots(dir, false, TestSuites.GUARD));
        Predicate<Path> member = MemberFolders.skip(src);
        Predicate<Path> skip = at -> {
            Path rel = src.relativize(at);
            return taken.contains(at)
                    || rel.startsWith("main")
                    || rel.getNameCount() == 2 && rel.endsWith("resources")
                    || member.test(at)
                    || BUILDS.stream().anyMatch(b -> Files.exists(at.resolve(b)));
        };
        Map<String, TreeSet<String>> left = new TreeMap<>();
        try {
            PathUtil.forEachRegularFile(src, skip, (file, attrs) -> {
                if (!TestSuites.isSource(file)) return;
                picked.readFiles.add(file.toString());
                if (!TestSources.namesFramework(file)) return;
                String rel = dir.relativize(file).toString().replace('\\', '/');
                String[] names = rel.split("/", 3);
                left.computeIfAbsent(names.length < 3 ? "src" : "src/" + names[1], k -> new TreeSet<>())
                        .add(rel);
            });
        } catch (IOException unread) {
            Log.debug("the folders of " + src + " are not all read for tests nothing runs", unread);
        }
        List<String> out = new ArrayList<>();
        left.forEach((folder, files) -> out.add(sentence(folder, files)));
        return out;
    }

    private static String sentence(String folder, TreeSet<String> files) {
        String which = files.size() == 1
                ? files.first() + " is a test that nothing runs"
                : files.first() + " and " + (files.size() - 1) + " more in " + folder + " are tests that nothing runs";
        String it = files.size() == 1 ? "it" : "them";
        return which + ": a suite's are in src/<suite>/java (kotlin, groovy, scala), its name of "
                + TestSuites.NAME_RULE + ". Move " + it + " there, or name the folder in [java.test] extra-src";
    }
}
