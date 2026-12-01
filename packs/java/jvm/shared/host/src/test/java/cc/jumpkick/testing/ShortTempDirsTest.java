// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testing;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.api.Assumptions.assumeFalse;

import cc.jumpkick.host.Os;
import cc.jumpkick.host.OwnerOnlyFiles;
import cc.jumpkick.host.ProcessEnv;
import java.nio.file.FileAlreadyExistsException;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;

class ShortTempDirsTest {

    @RegisterExtension
    final ShortTempDirs dirs = new ShortTempDirs("jk-st-");

    @Test
    void path_is_under_the_environments_home_and_not_a_drive_root() {
        // The environment's home (a sandboxed run's private one), not the account's user.home.
        Path home = ShortTempDirs.home();
        String named = Os.isWindows() ? ProcessEnv.get("USERPROFILE") : ProcessEnv.get("HOME");
        if (named != null && !named.isBlank()) assertThat(home).isEqualTo(Path.of(named));
        Path p = ShortTempDirs.path();
        assertThat(p).isEqualTo(home.resolve(ShortTempDirs.DIR));
        assertThat(p.isAbsolute()).isTrue();
        assertThat(p.startsWith(home)).isTrue();
        assertThat(p.getNameCount())
                .as("C:\\ and / are drive/volume roots; fixtures must sit under the user home")
                .isGreaterThan(1);
    }

    @Test
    void create_lands_under_this_jvms_pid_dir() throws Exception {
        Path dir = dirs.create();
        assertThat(dir).isDirectory();
        Path root = ShortTempDirs.root();
        assertThat(dir.startsWith(root)).isTrue();
        assertThat(root.getFileName().toString())
                .isEqualTo(Long.toString(ProcessHandle.current().pid()));
        assertThat(root.getParent()).isEqualTo(ShortTempDirs.path());
    }

    @Test
    void sweep_drops_dead_pid_dirs_and_unrecognized_leftovers() throws Exception {
        Path ns = ShortTempDirs.path();
        Files.createDirectories(ns);
        Path leftover = ns.resolve("stale-junk");
        Files.createDirectories(leftover);
        Files.writeString(leftover.resolve("x"), "x");
        Path dead = ns.resolve("999999999");
        Files.createDirectories(dead);

        ShortTempDirs.sweepStale(ns);

        assertThat(leftover).doesNotExist();
        assertThat(dead).doesNotExist();
        assertThat(ShortTempDirs.root()).isDirectory();
    }

    @Test
    void the_socket_links_into_a_tests_directory_go_with_it_and_others_stay() throws Exception {
        assumeFalse(Os.isWindows(), "engines link sockets under /tmp only on Unix");
        Path linkRoot = ShortTempDirs.socketLinkRoot();
        if (!Files.exists(linkRoot, LinkOption.NOFOLLOW_LINKS)) {
            try {
                OwnerOnlyFiles.createDirectory(linkRoot);
            } catch (FileAlreadyExistsException raced) {
                // another JVM made it
            }
        }
        Path dir = dirs.create();
        Path other = dirs.create();
        String tag = "st-" + ProcessHandle.current().pid() + "-" + System.nanoTime();
        Path into = Symlinks.create(linkRoot.resolve(tag + "-in"), dir.resolve("engine"));
        Path elsewhere = Symlinks.create(linkRoot.resolve(tag + "-out"), other.resolve("engine"));
        try {
            ShortTempDirs.dropSocketLinksInto(dir);

            assertThat(Files.exists(into, LinkOption.NOFOLLOW_LINKS)).isFalse();
            assertThat(Files.isSymbolicLink(elsewhere)).isTrue();
        } finally {
            Files.deleteIfExists(into);
            Files.deleteIfExists(elsewhere);
        }
    }
}
