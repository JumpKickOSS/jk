// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.testrunner.boot.TestBoot;
import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;

/**
 * The class path entry a test JVM's boot class lives in ({@link TestBoot}): a directory holding
 * that class and its runner loader alone, their bytes the ones this host runs, written under the
 * run's scratch. The runner's jar holds them too, but on the tests' class path that jar would put
 * every class of the runner before them.
 */
final class TestBootFiles {

    private TestBootFiles() {}

    /**
     * Write {@link TestBoot}'s class files (it and its runner loader) under {@code dir}; returns
     * {@code dir}, the class path entry.
     */
    static Path write(Path dir) throws IOException {
        for (Class<?> c : List.of(TestBoot.class, TestBoot.RunnerLoader.class)) {
            String file = c.getName().replace('.', '/') + ".class";
            Path out = dir.resolve(file);
            Files.createDirectories(out.getParent());
            try (InputStream in = TestBoot.class.getClassLoader().getResourceAsStream(file)) {
                if (in == null) throw new IOException("jk's test runner holds no " + file);
                Files.write(out, in.readAllBytes());
            }
        }
        return dir;
    }
}
