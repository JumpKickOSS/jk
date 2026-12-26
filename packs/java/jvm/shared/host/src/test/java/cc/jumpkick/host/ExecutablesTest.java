// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledOnOs;
import org.junit.jupiter.api.condition.OS;

/**
 * Windows looks for a bare program name in the current directory before System32 and {@code PATH};
 * the paths handed to it here never leave that lookup to Windows.
 */
class ExecutablesTest {

    @Test
    @EnabledOnOs(OS.WINDOWS)
    void a_windows_system_tool_is_its_system32_path() {
        Path reg = Path.of(Executables.windowsSystem("reg.exe"));
        assertThat(reg).isAbsolute().isRegularFile();
        assertThat(reg.toString()).endsWithIgnoringCase("\\System32\\reg.exe");
    }
}
