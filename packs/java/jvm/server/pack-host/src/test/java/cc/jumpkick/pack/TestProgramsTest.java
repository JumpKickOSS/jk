// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.SearchPath;
import java.io.File;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

class TestProgramsTest {

    @Test
    void anAbsoluteProgramIsItsFile() {
        Path abs = Path.of(File.separator, "sbin", "ldconfig").toAbsolutePath();
        TestPrograms.Resolved r = TestPrograms.resolve(List.of(abs.toString()), null);
        assertThat(r.unknowable()).isNull();
        assertThat(r.files()).containsExactly(abs.normalize());
    }

    @Test
    @DisabledOnOs(OS.WINDOWS)
    void aBareNameIsTheFirstExecutableOnThePathWithEveryEntryBeforeIt(@TempDir Path dir) throws Exception {
        Path first = Files.createDirectories(dir.resolve("first"));
        Path second = Files.createDirectories(dir.resolve("second"));
        Path third = Files.createDirectories(dir.resolve("third"));
        Files.writeString(first.resolve("tool"), "not executable");
        Path tool = Files.writeString(second.resolve("tool"), "#!/bin/sh\n");
        assertThat(tool.toFile().setExecutable(true)).isTrue();
        Files.writeString(third.resolve("tool"), "#!/bin/sh\n").toFile().setExecutable(true);
        String path = String.join(
                SearchPath.SEPARATOR,
                dir.resolve("none").toString(),
                first.toString(),
                second.toString(),
                third.toString());
        TestPrograms.Resolved r = TestPrograms.resolve(List.of("tool"), path, false);
        assertThat(r.unknowable()).isNull();
        // The absent and the non-executable entry before it key too: a program put there is another.
        assertThat(r.files()).containsExactly(dir.resolve("none/tool"), first.resolve("tool"), tool);
    }

    @Test
    void aProgramJkCannotFindTheSameWayAgainIsUnknowable(@TempDir Path dir) throws Exception {
        assertThat(TestPrograms.unknowable("bin/tool", false)).contains("relative to the directory it ran in");
        assertThat(TestPrograms.unknowable("tool.exe", true)).contains("bare name");
        assertThat(TestPrograms.unknowable("bin\\tool.exe", true)).contains("relative");
        Path noExtension = Path.of(File.separator, "tools", "tool").toAbsolutePath();
        assertThat(TestPrograms.unknowable(noExtension.toString(), true)).contains("no extension");
        assertThat(TestPrograms.unknowable(noExtension + ".exe", true)).isNull();
        assertThat(TestPrograms.resolve(List.of("tool"), null, false).unknowable())
                .contains("no PATH");
        assertThat(TestPrograms.resolve(List.of("tool"), dir.toString(), false).unknowable())
                .contains("not found on the PATH");
        assertThat(TestPrograms.resolve(List.of("tool"), "relative" + SearchPath.SEPARATOR + dir, false)
                        .unknowable())
                .contains("relative to where it ran");
        Files.createDirectories(dir.resolve("tool"));
        assertThat(TestPrograms.resolve(List.of("tool"), dir.toString(), false).unknowable())
                .contains("is a directory");
        // One unknowable program leaves the whole run uncached.
        assertThat(TestPrograms.resolve(List.of(dir.toAbsolutePath().toString(), "bin/x"), null, false)
                        .files())
                .isEmpty();
    }
}
