// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;

/** The member's test classes at a {@code target/test-classes} path, as the test JVM sees them ({@link CaseRun}). */
final class TestClassesPath {

    private TestClassesPath() {}

    /** Where Maven, and jk's engine before jkd, put a module's test classes, as tools match it. */
    private static final String TEST_CLASSES_TAIL = "target/test-classes";

    /**
     * The path the test JVM is given for the member's test classes: {@code classes} itself when it
     * already ends in {@code target/test-classes} (a root member's), else the same files at {@code
     * <scratch>/target/test-classes}, hard-linked (copied where a link cannot be made). Tools tell
     * test code from main code by that path: ArchUnit's {@code ImportOption.DoNotIncludeTests}
     * matches {@code .*}{@code /target/test-classes/.*}, and jkd's {@code target/<member>/test-classes}
     * would count a workspace member's tests as main code. A directory link would not do: the
     * JDK's class loader canonicalizes a classpath entry, link and all. Where even a copy fails
     * the real path is given, and said.
     */
    static Path seen(Path classes, Path scratch, PackWorkerMain.Exec x) {
        if (classes.endsWith(TEST_CLASSES_TAIL) || !Files.isDirectory(classes)) return classes;
        Path seen = scratch.resolve(TEST_CLASSES_TAIL);
        try {
            PathUtil.copyTree(classes, seen, dir -> false, file -> false, file -> true);
            return seen;
        } catch (IOException | RuntimeException e) {
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    "warning",
                                    "code",
                                    "java:test-classes-path",
                                    "message",
                                    "the tests run from " + classes + ", not a target/test-classes path, so a tool that"
                                            + " tells tests apart by it (ArchUnit's DoNotIncludeTests) counts them as main"
                                            + " code: " + e.getMessage())));
            return classes;
        }
    }
}
