// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.jspecify.annotations.NullMarked;

/**
 * Where jk's own processes keep temporary files: the pack host, its workers and what they fork
 * (compilers, plugin hosts, batch tools).
 *
 * <p>jkd names it, once, as the host's and the workers' {@code java.io.tmpdir}: a directory of its
 * own in the jk home, readable by its owner alone, that it removes when it ends and sweeps while it
 * runs. A JVM left to itself takes {@code /tmp} whatever {@code TMPDIR} says, and many
 * distributions mount that in memory: a build's argfiles, specs and training scratch would compete
 * with the build for it, and what a killed process left would stay.
 *
 * <p>Every temporary entry not made in a directory of the caller's own is made here, under a name
 * beginning {@code jk-}: that is what the sweep goes by. A JVM jk starts for its own work takes the
 * directory by {@link #jvmFlag()}. A test JVM keeps the per-run directory jk gives it, and a tool a
 * build runs is not told where to put its files.
 */
@NullMarked
public final class HostTemp {

    /** The system property the JVM reads its temporary directory from. */
    public static final String PROPERTY = "java.io.tmpdir";

    /** What the name of every entry made here begins with. */
    private static final String JK = "jk-";

    private HostTemp() {}

    /** The directory jk's processes put temporary files in. */
    public static Path dir() {
        return Path.of(System.getProperty(PROPERTY));
    }

    /** A new directory {@code jk-<name>-*}; the caller deletes it. */
    public static Path directory(String name) throws IOException {
        return Files.createTempDirectory(JK + name + "-");
    }

    /** A new file {@code jk-<name>-*<suffix>}, readable by its owner alone; the caller deletes it. */
    public static Path file(String name, String suffix) throws IOException {
        return Files.createTempFile(JK + name + "-", suffix);
    }

    /** What gives a JVM started for jk's own work this one's temporary directory. */
    public static String jvmFlag() {
        return "-D" + PROPERTY + "=" + dir();
    }

    /** Whether {@code args} already name the JVM's temporary directory: theirs wins. */
    public static boolean named(Iterable<String> args) {
        for (String a : args) {
            if (a != null && (a.startsWith("-D" + PROPERTY + "=") || a.startsWith("-J-D" + PROPERTY + "="))) {
                return true;
            }
        }
        return false;
    }
}
