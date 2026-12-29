// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.host.Processes;
import java.io.File;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The names in the digests of a classes directory: each file's own, whatever the locale can spell. */
class ClasspathNamesTest {

    @Test
    void a_renamed_file_changes_them_with_no_locale(@TempDir Path dir) throws Exception {
        assumeTrue(File.separatorChar == '/', "a Windows path is text, never bytes");
        Processes.Captured run = Processes.capture(
                List.of(
                        "/usr/bin/env",
                        "LC_ALL=C",
                        Path.of(System.getProperty("java.home"), "bin", "java").toString(),
                        "-Duser.home=" + dir,
                        "-cp",
                        System.getProperty("java.class.path"),
                        Fork.class.getName(),
                        Files.createDirectories(dir.resolve("tree")).toString()),
                Duration.ofMinutes(1));

        assertThat(run.exit()).as(run.output()).isZero();
        assertThat(run.output().lines().filter(l -> l.startsWith("digest ")).distinct())
                .as(run.output())
                .hasSize(4);
    }

    /** Runs in a JVM of the C locale: the digests of a tree whose one file is called one thing, then another. */
    public static final class Fork {
        private Fork() {}

        public static void main(String[] args) throws Exception {
            Path tree = Path.of(args[0]);
            Path metaInf = Files.createDirectories(tree.resolve("META-INF"));
            for (String name : List.of("%C3%A9.json", "%C3%A8.json")) {
                Path file = Path.of(URI.create(metaInf.toUri() + name));
                Files.writeString(file, "{}");
                Files.setLastModifiedTime(file, FileTime.fromMillis(1_700_000_000_000L));
                System.out.println("digest " + ZincSetup.DirectoryAwareClasspathHash.listingHash(tree, listed -> {}));
                System.out.println("digest " + ZincWorkdir.classpathDigest(List.of(tree), null));
                Files.delete(file);
            }
        }
    }
}
