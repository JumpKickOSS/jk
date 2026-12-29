// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import cc.jumpkick.layout.TestSuites;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;

/** Whether a directory that could be a test suite's holds tests, read from its sources' text. */
final class TestSources {

    private TestSources() {}

    /** The packages of the frameworks jk runs tests of. */
    private static final List<String> FRAMEWORKS = List.of(
            "org.junit", "junit.framework", "org.testng", "spock.lang", "kotlin.test", "io.kotest", "org.scalatest");

    /** Whether a source of {@code suite}'s directory in {@code module} names a test framework. */
    static boolean anyIn(Path module, boolean compact, String suite) {
        try {
            for (Path root : TestSuites.roots(module, compact, suite)) {
                for (Path source : TestSuites.sources(module, suite, root)) if (namesFramework(source)) return true;
            }
        } catch (IOException unread) {
            // Asked only to say that tests were left out: what cannot be read is said to be some.
            Log.debug("the sources of " + suite + " in " + module + " are not read", unread);
            return true;
        }
        return false;
    }

    /** Whether {@code source} names a test framework. */
    static boolean namesFramework(Path source) throws IOException {
        String text = new String(Files.readAllBytes(source), StandardCharsets.ISO_8859_1);
        return FRAMEWORKS.stream().anyMatch(text::contains);
    }
}
