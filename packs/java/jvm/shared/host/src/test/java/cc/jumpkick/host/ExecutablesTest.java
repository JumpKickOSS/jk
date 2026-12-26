// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

/**
 * Windows looks for a bare program name in the current directory before System32 and {@code PATH};
 * the paths handed to it here never leave that lookup to Windows. A fetched binary is staged to run.
 */
class ExecutablesTest {

    @Test
    @EnabledOnOs(OS.WINDOWS)
    void a_windows_system_tool_is_its_system32_path() {
        Path reg = Path.of(Executables.windowsSystem("reg.exe"));
        assertThat(reg).isAbsolute().isRegularFile();
        assertThat(reg.toString()).endsWithIgnoringCase("\\System32\\reg.exe");
    }

    @Test
    void a_staged_binary_is_executable_under_its_own_name_and_replaces_an_earlier_one(@TempDir Path tmp)
            throws Exception {
        Path fetched = Files.writeString(tmp.resolve("protoc-4.33.0-linux-x86_64.bin"), "new");
        Path dir = Files.createDirectory(tmp.resolve("tools"));
        String file = Os.isWindows() ? "protoc.exe" : "protoc";
        Files.writeString(dir.resolve(file), "old");

        Path staged = Executables.stage(fetched, dir, "protoc");

        assertThat(staged).isEqualTo(dir.resolve(file)).hasContent("new").isExecutable();
    }
}
