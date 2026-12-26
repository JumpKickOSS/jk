// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;

/**
 * Absolute paths for the programs jk starts by name. Windows looks for a bare program name in the
 * current directory before System32 and {@code PATH}, so a {@code reg.exe} in a cloned repository
 * would run in place of the real one; jk hands Windows the path instead. Elsewhere a bare name is
 * searched on {@code PATH} alone and is passed as written.
 */
public final class Executables {

    private Executables() {}

    /**
     * A copy of {@code fetched} in {@code dir}, called {@code name} ({@code <name>.exe} on Windows)
     * and executable: a bare binary from a Maven repository carries no such bit, and the store's
     * files are read-only. An earlier copy is replaced.
     */
    public static Path stage(Path fetched, Path dir, String name) throws IOException {
        boolean windows = Os.isWindows();
        Path staged = dir.resolve(windows ? name + ".exe" : name);
        Files.copy(fetched, staged, StandardCopyOption.REPLACE_EXISTING);
        if (!staged.toFile().setExecutable(true) && !windows) {
            throw new IOException("cannot mark " + name + " executable: " + staged);
        }
        return staged;
    }

    /** {@code %SystemRoot%\System32\<exe>}, e.g. {@code reg.exe}; {@code C:\Windows} when the variable is unset. */
    public static String windowsSystem(String exe) {
        String root = ProcessEnv.get("SystemRoot");
        return (root == null || root.isBlank() ? "C:\\Windows" : root) + "\\System32\\" + exe;
    }
}
