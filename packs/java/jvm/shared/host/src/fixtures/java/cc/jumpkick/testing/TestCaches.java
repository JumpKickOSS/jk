// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testing;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;

/**
 * Where an end-to-end test keeps a cache that outlives the run — a spike's CAS, the managed Android
 * SDK, a Grails or Scala fixture's store — so a repeat run downloads nothing. Under the jk sandbox
 * that is the shared test cache beside the sandbox home, the directory the launcher names as {@code
 * -Djk.test.cache.dir}; outside it (an IDE run) it is {@code jk-test-caches/} under {@code
 * java.io.tmpdir}. Never the working directory: a sandboxed test JVM inherits the engine's, the real
 * home's state directory, and a module-rooted run's is the module inside the checkout.
 */
public final class TestCaches {

    private TestCaches() {}

    /** The persistent cache directory {@code name}, created. */
    public static Path dir(String name) {
        String shared = System.getProperty("jk.test.cache.dir");
        Path root = shared != null && !shared.isBlank()
                ? Path.of(shared)
                : Path.of(System.getProperty("java.io.tmpdir"), "jk-test-caches");
        Path dir = root.resolve(name);
        try {
            return Files.createDirectories(dir);
        } catch (IOException e) {
            throw new UncheckedIOException("creating test cache " + dir, e);
        }
    }
}
