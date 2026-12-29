// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.MemberFolders;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.NamedRoots;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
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
 * would pass for theirs. Tests that run on an Android device are said too, as what nobody has to act
 * on, and so are the sources of Gradle's fixtures folder where the manifest does not name it.
 */
final class UnrunTests {

    private UnrunTests() {}

    /** A folder with a build of its own, a Maven plugin's test project say, is not this module's. */
    private static final List<String> BUILDS =
            List.of("pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts");

    /** A sentence on one folder, and whether the person must act on it. */
    record Said(boolean act, String text) {}

    /** One for each folder of {@code src} that holds such tests or fixtures. */
    static List<Said> said(Members.Member m, Planner.Picked picked) {
        Path dir = SiblingGraph.norm(m.dir());
        Path src = dir.resolve("src");
        if (m.simpleLayout() || !Files.isDirectory(src)) return List.of();
        boolean fixtures = !BuildBlock.NO_FIXTURES.equals(m.build().build().fixtures());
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
                String rel = dir.relativize(file).toString().replace('\\', '/');
                String[] names = rel.split("/", 3);
                boolean fixture = names[1].equals(TestSuites.GRADLE_FIXTURES);
                if (fixture ? !fixtures : !TestSources.namesFramework(file)) return;
                left.computeIfAbsent(names.length < 3 ? "src" : "src/" + names[1], k -> new TreeSet<>())
                        .add(rel);
            });
        } catch (IOException unread) {
            Log.debug("the folders of " + src + " are not all read for tests nothing runs", unread);
        }
        List<Said> out = new ArrayList<>();
        left.forEach((folder, files) -> out.add(sentence(folder, files)));
        return out;
    }

    private static Said sentence(String folder, TreeSet<String> files) {
        String name = folder.substring(folder.indexOf('/') + 1);
        if (TestSuites.onDevice(name)) {
            return new Said(
                    false, "the tests in " + folder + " need a device or an emulator, and jk does not run them");
        }
        if (name.equals(TestSuites.GRADLE_FIXTURES)) {
            return new Said(true, folder + " is not compiled: name it, [java.test] fixtures = \"" + folder + "/java\"");
        }
        String which = files.size() == 1
                ? files.first() + " is a test that nothing runs"
                : files.first() + " and " + (files.size() - 1) + " more in " + folder + " are tests that nothing runs";
        String it = files.size() == 1 ? "it" : "them";
        String text = which + ": a suite's are in src/<suite>/java (kotlin, groovy, scala), its name of "
                + TestSuites.NAME_RULE + ". Move " + it + " there, or name the folder in [java.test] extra-src";
        return new Said(true, text);
    }
}
