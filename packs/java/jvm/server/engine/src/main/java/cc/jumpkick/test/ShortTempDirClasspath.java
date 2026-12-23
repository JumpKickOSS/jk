// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Collection;
import java.util.jar.JarFile;

/**
 * Whether a module's test classpath can load the short-path {@code @TempDir} factory.
 *
 * <p>A test launch names it to the forked JVM with {@code
 * -Djunit.jupiter.tempdir.factory.default}. Naming it for a module that cannot load it is not a
 * no-op: JUnit logs a stack trace per {@code @TempDir}. Only a classpath that carries the factory
 * can load it, so the composed classpath is the gate.
 */
final class ShortTempDirClasspath {

    static final String FACTORY = "cc/jumpkick/testing/ShortTempDirFactory.class";

    private ShortTempDirClasspath() {}

    /** True when {@code classpath} carries the factory — a classes dir holding it, or a jar with the entry. */
    static boolean carries(Collection<Path> classpath) {
        for (Path entry : classpath) {
            if (entry == null) continue;
            if (Files.isDirectory(entry)) {
                if (Files.isRegularFile(entry.resolve(FACTORY))) return true;
                continue;
            }
            if (!Files.isRegularFile(entry)) continue;
            try (JarFile jar = new JarFile(entry.toFile())) {
                if (jar.getEntry(FACTORY) != null) return true;
            } catch (IOException notAJar) {
                // A classpath entry that is not a readable jar simply does not carry them.
            }
        }
        return false;
    }
}
