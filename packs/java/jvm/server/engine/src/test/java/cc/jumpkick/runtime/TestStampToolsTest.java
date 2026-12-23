// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.SearchPath;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.task.ClasspathFingerprint;
import cc.jumpkick.task.ToolIdentity;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@code [test] tools} in the run-tests stamp: a declared tool's version line is an input, and
 * where it is installed is not, so an upgrade or a disappearance retests, an unchanged tool replays,
 * and two machines that install one version in two places share the stamp. The PATH is
 * the one the test JVM gets — the caller's shell rides the session, as {@code [test] env} does.
 */
@DisabledOnOs(OS.WINDOWS)
class TestStampToolsTest {

    @Test
    void a_declared_tool_s_version_is_a_stamp_input_and_an_upgrade_moves_it(@TempDir Path tmp) throws Exception {
        Path bin = Files.createDirectories(tmp.resolve("bin"));
        fakeTool(bin, "node", "v22.1.0");
        JkBuild project = project(tmp, "[test]\ntools = [\"node\"]\n");

        List<String> before = extras(project, tmp, bin);
        assertThat(before).contains("tool:node=v22.1.0");
        assertThat(extras(project, tmp, bin))
                .as("an unchanged tool costs nothing new")
                .isEqualTo(before);

        fakeTool(bin, "node", "v24.0.0");
        List<String> upgraded = extras(project, tmp, bin);
        assertThat(upgraded).contains("tool:node=v24.0.0").isNotEqualTo(before);
    }

    /**
     * Two machines: one tool installed under two prefixes that print one version. The stamp names
     * the version, not the prefix: the stamp's extras, its only tool input, are equal, so a verdict
     * from one replays on the other.
     */
    @Test
    void one_version_under_two_install_paths_stamps_alike(@TempDir Path tmp) throws Exception {
        Path brew = Files.createDirectories(tmp.resolve("opt/homebrew/bin"));
        Path mise = Files.createDirectories(tmp.resolve("home/someone/mise/installs/node/22/bin"));
        fakeTool(brew, "node", "v22.1.0");
        fakeTool(mise, "node", "v22.1.0");
        JkBuild project = project(tmp, "[test]\ntools = [\"node\"]\n");

        List<String> one = extras(project, tmp, brew);
        List<String> two = extras(project, tmp, mise);
        assertThat(one).contains("tool:node=v22.1.0").isEqualTo(two);
        assertThat(String.join("\n", one)).doesNotContain(brew.toString()).doesNotContain(mise.toString());
    }

    @Test
    void a_tool_the_path_lacks_is_stamped_missing_and_an_undeclared_one_is_not_stamped(@TempDir Path tmp)
            throws Exception {
        Path bin = Files.createDirectories(tmp.resolve("bin"));
        JkBuild declared = project(tmp, "[test]\ntools = [\"protoc\"]\n");
        assertThat(extras(declared, tmp, bin)).contains("tool:protoc=" + ToolIdentity.MISSING);

        fakeTool(bin, "protoc", "libprotoc 29.0");
        JkBuild undeclared = project(tmp, "");
        assertThat(extras(undeclared, tmp, bin)).noneMatch(s -> s.startsWith("tool:"));
    }

    @Test
    void the_identity_reads_the_first_version_line_and_resolves_the_first_path_entry(@TempDir Path tmp)
            throws Exception {
        Path first = Files.createDirectories(tmp.resolve("first"));
        Path second = Files.createDirectories(tmp.resolve("second"));
        Path git = fakeTool(first, "git", "git version 2.47.1\nbuilt from source");
        fakeTool(second, "git", "git version 2.30.0");
        String path = first + SearchPath.SEPARATOR + second;
        assertThat(ToolIdentity.of("git", path, tmp)).isEqualTo("git version 2.47.1");
        assertThat(ToolIdentity.of("git", null, tmp)).isEqualTo(ToolIdentity.MISSING);
        assertThat(ToolIdentity.of("nothing-here", path, tmp)).isEqualTo(ToolIdentity.MISSING);
    }

    /** The session carrying {@code bin} as the caller's PATH, the way the shell that ran jk does. */
    private static List<String> extras(JkBuild project, Path dir, Path bin) throws Exception {
        return SessionContext.where(
                Session.defaults().withVariant(null, Map.of("PATH", bin.toString())),
                () -> TestStampInputs.of(TestStampInputs.Facts.of(dir, project), ClasspathFingerprint.ON_DISK)
                        .extras());
    }

    private static Path fakeTool(Path bin, String name, String versionOutput) throws Exception {
        Path exe = bin.resolve(name);
        Files.writeString(exe, "#!/bin/sh\nprintf '%s\\n' '" + versionOutput.replace("\n", "' '") + "'\n");
        Files.setPosixFilePermissions(exe, PosixFilePermissions.fromString("rwxr-xr-x"));
        return exe;
    }

    private static JkBuild project(Path dir, String extra) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name    = "m"
                version = "1.0.0"

                [java]
                group   = "com.example"
                """ + extra);
        return JkBuildParser.parse(dir.resolve("jk.toml"));
    }
}
