// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import cc.jumpkick.layout.TestSuites;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;

/** Whether a directory that could be a test suite's holds tests, read from its sources' text. */
final class TestSources {

    private TestSources() {}

    /** The packages of the frameworks jk runs tests of. */
    private static final List<String> FRAMEWORKS = List.of(
            "org.junit", "junit.framework", "org.testng", "spock.lang", "kotlin.test", "io.kotest", "org.scalatest");

    /** Whether a source of {@code suite}'s directory in {@code module} names a test framework. */
    static boolean anyIn(Path module, boolean compact, String suite) {
        Set<Path> roots = new LinkedHashSet<>(TestSuites.javaRoots(module, compact, suite));
        roots.addAll(TestSuites.kotlinRoots(module, compact, suite));
        roots.addAll(TestSuites.groovyRoots(module, compact, suite));
        roots.addAll(TestSuites.scalaRoots(module, compact, suite));
        try {
            for (Path root : roots) {
                for (String ext : List.of(".java", ".kt", ".groovy", ".scala")) {
                    for (Path source : TestSuites.collectExt(root, ext)) {
                        String text = new String(Files.readAllBytes(source), StandardCharsets.ISO_8859_1);
                        if (FRAMEWORKS.stream().anyMatch(text::contains)) return true;
                    }
                }
            }
        } catch (IOException unread) {
            // Asked only to say that tests were left out: what cannot be read is said to be some.
            Log.debug("the sources of " + suite + " in " + module + " are not read", unread);
            return true;
        }
        return false;
    }
}
