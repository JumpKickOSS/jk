// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.TestSelection;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Os;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A suite's read list as it may leave the machine: workspace files by workspace path, never a
 * checkout path, and a list from elsewhere held to the same spellings.
 */
class SuiteReadListsTest {

    @Test
    void a_list_names_workspace_files_by_workspace_path_and_reads_back_on_another_checkout(@TempDir Path tmp)
            throws Exception {
        Path a = workspace(tmp.resolve("a"));
        Path b = workspace(tmp.resolve("elsewhere/b"));
        SuiteReads.Discovered read =
                new SuiteReads.Discovered(Set.of(a.resolve("data/fixture.txt")), Set.of(), Set.of());

        List<String> names = requireNonNull(SuiteReadLists.portable(a.resolve("m"), read));

        assertThat(names).containsExactly("ws:data/fixture.txt");
        String real = tmp.toRealPath().toString();
        assertThat(names).noneMatch(n -> n.contains(tmp.toString()) || n.contains(real));
        assertThat(requireNonNull(SuiteReadLists.fromPortable(b.resolve("m"), names))
                        .files())
                .containsExactly(b.resolve("data/fixture.txt"));
    }

    @Test
    void reads_no_name_can_carry_have_no_list(@TempDir Path tmp) throws Exception {
        Path a = workspace(tmp.resolve("a"));
        Path outside = Files.writeString(tmp.resolve("outside.txt"), "x").toRealPath();
        assertThat(SuiteReadLists.portable(
                        a.resolve("m"), new SuiteReads.Discovered(Set.of(outside), Set.of(), Set.of())))
                .as("a file outside the workspace and jk's roots")
                .isNull();
        assertThat(SuiteReadLists.portable(
                        a.resolve("m"),
                        new SuiteReads.Discovered(
                                Set.of(a.resolve("data/fixture.txt")), Set.of(), Set.of("example.com"))))
                .as("a suite that reached the network")
                .isNull();
        assertThat(SuiteReadLists.portable(
                        a.resolve("m"),
                        new SuiteReads.Discovered(
                                Set.of(a.resolve("data/fixture.txt")),
                                Set.of(Path.of(System.getProperty("user.home"), ".jdks/temurin-27/bin/java")
                                        .toString()),
                                Set.of())))
                .as("a program in the user's home names the user")
                .isNull();
        assertThat(SuiteReadLists.portable(a.resolve("m"), SuiteReads.Discovered.NONE))
                .isNull();
    }

    @Test
    void a_list_from_elsewhere_names_nothing_outside_the_workspace_and_jks_roots(@TempDir Path tmp) throws Exception {
        Path a = workspace(tmp.resolve("a"));
        for (String bad : List.of(
                "ws:../secret",
                "ws:data/../../secret",
                "/etc/passwd",
                "ws:/etc/passwd",
                "C:/Windows/win.ini",
                "ws:data\\\\fixture.txt",
                "home:.ssh/id_rsa",
                "ws:",
                "ws:data//fixture.txt")) {
            assertThat(SuiteReadLists.fromPortable(a.resolve("m"), List.of("ws:data/fixture.txt", bad)))
                    .as(bad)
                    .isNull();
        }
        assertThat(SuiteReadLists.fromPortable(a.resolve("m"), List.of("store:repos/central/x.jar")))
                .isNotNull();
    }

    /**
     * The programs a suite started travel with its list: a tool by its bare name, a POSIX
     * utility named by path as a system path (read back with this host's separators), a workspace script and the store's node by their
     * root, a program named relative to the test's directory as written; another checkout reads
     * each back as its own.
     */
    @Test
    void a_list_names_the_programs_a_suite_started_and_reads_them_back_on_another_checkout(@TempDir Path tmp)
            throws Exception {
        Path a = workspace(tmp.resolve("a"));
        Path b = workspace(tmp.resolve("elsewhere/b"));
        Path script = a.resolve("data/gen.sh");
        Path node = JkDirs.store().resolve("tools/node/24.22.0/bin/node");
        Path system = Path.of(Os.isWindows() ? "C:/Windows/System32/cmd.exe" : "/bin/sh");
        SuiteReads.Discovered read = new SuiteReads.Discovered(
                Set.of(a.resolve("data/fixture.txt")),
                Set.of("git", system.toString(), "./jk", script.toString(), node.toString()),
                Set.of());

        List<String> names = requireNonNull(SuiteReadLists.portable(a.resolve("m"), read));

        assertThat(names)
                .containsExactlyInAnyOrder(
                        "ws:data/fixture.txt",
                        "proc:git",
                        Os.isWindows() ? "proc:sys:C:/Windows/System32/cmd.exe" : "proc:sys:bin/sh",
                        "proc:rel:.%2Fjk",
                        "proc:ws:data/gen.sh",
                        "proc:store:tools/node/24.22.0/bin/node");
        assertThat(names).noneMatch(n -> n.contains(tmp.toString()));
        assertThat(requireNonNull(SuiteReadLists.fromPortable(b.resolve("m"), names))
                        .commands())
                .containsExactlyInAnyOrder(
                        "git",
                        system.toString(),
                        "./jk",
                        b.resolve("data/gen.sh").toString(),
                        node.toString());
    }

    /**
     * What a suite read of the caller's environment travels with its list by name alone:
     * a host that never ran a scoped Spring Boot suite keys its listing and the names it read as the
     * writer did. A list from elsewhere names a variable only as a shell spells one.
     */
    @Test
    void a_list_names_the_variables_a_suite_read_and_reads_them_back(@TempDir Path tmp) throws Exception {
        Path a = workspace(tmp.resolve("a"));
        SuiteReads.Discovered read = new SuiteReads.Discovered(
                Set.of(),
                Set.of(),
                Set.of(),
                new SuiteEnvReads.Record(Set.of("SPRING_PROFILES_ACTIVE", "PETCLINIC_MODE"), true, false));

        List<String> names = requireNonNull(SuiteReadLists.portable(a.resolve("m"), read));

        assertThat(names).containsExactly("env:PETCLINIC_MODE", "env:SPRING_PROFILES_ACTIVE", "env-list:names");
        assertThat(requireNonNull(SuiteReadLists.fromPortable(a.resolve("m"), names)))
                .isEqualTo(read);
        for (String bad : List.of("env:", "env:A=B", "env:A B", "env:../x", "env-list:other")) {
            assertThat(SuiteReadLists.fromPortable(a.resolve("m"), List.of("env:SPRING_X", bad)))
                    .as(bad)
                    .isNull();
        }
    }

    @Test
    void a_list_from_elsewhere_names_no_program_but_by_a_portable_name(@TempDir Path tmp) throws Exception {
        Path a = workspace(tmp.resolve("a"));
        for (String bad : List.of(
                "proc:git;rm -rf ~",
                "proc:sys:usr/../etc/x",
                "proc:sys:usr\\bin\\git",
                "proc:ws:../x",
                "proc:rel:",
                "proc:")) {
            assertThat(SuiteReadLists.fromPortable(a.resolve("m"), List.of("ws:data/fixture.txt", bad)))
                    .as(bad)
                    .isNull();
        }
    }

    @Test
    void a_stand_in_list_is_what_the_module_reads_while_a_key_is_taken(@TempDir Path tmp) throws Exception {
        Path a = workspace(tmp.resolve("a"));
        SuiteReads.Discovered read =
                new SuiteReads.Discovered(Set.of(a.resolve("data/fixture.txt")), Set.of(), Set.of());
        SuiteReads.Discovered seen =
                SuiteReadLists.as(a.resolve("m"), read, () -> SuiteReads.load(a.resolve("m"), TestSelection.DEFAULT));
        assertThat(seen).isEqualTo(read);
        SuiteReads.Discovered other =
                SuiteReadLists.as(a.resolve("m"), read, () -> SuiteReads.load(a.resolve("n"), TestSelection.DEFAULT));
        assertThat(other).as("another module's").isNotEqualTo(read);
    }

    private static Path workspace(Path ws) throws Exception {
        Files.createDirectories(ws.resolve("m"));
        Files.createDirectories(ws.resolve("n"));
        Files.createDirectories(ws.resolve("data"));
        Files.writeString(ws.resolve("data/fixture.txt"), "one");
        Files.writeString(ws.resolve("jk.toml"), """
                name = "ws"
                version = "1.0.0"

                [java]
                group = "com.example"

                [workspace]
                members = ["m", "n"]
                """);
        Files.writeString(
                ws.resolve("m/jk.toml"), "name = \"m\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\n");
        Files.writeString(
                ws.resolve("n/jk.toml"), "name = \"n\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\n");
        return ws.toRealPath();
    }
}
