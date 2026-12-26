// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

/**
 * Absolute paths for the programs jk starts by name. Windows looks for a bare program name in the
 * current directory before System32 and {@code PATH}, so a {@code reg.exe} in a cloned repository
 * would run in place of the real one; jk hands Windows the path instead. Elsewhere a bare name is
 * searched on {@code PATH} alone and is passed as written.
 */
public final class Executables {

    private Executables() {}

    /** {@code %SystemRoot%\System32\<exe>}, e.g. {@code reg.exe}; {@code C:\Windows} when the variable is unset. */
    public static String windowsSystem(String exe) {
        String root = ProcessEnv.get("SystemRoot");
        return (root == null || root.isBlank() ? "C:\\Windows" : root) + "\\System32\\" + exe;
    }
}
