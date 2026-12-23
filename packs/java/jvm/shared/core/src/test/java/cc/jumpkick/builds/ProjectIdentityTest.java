// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.builds;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.ProjectIds;
import cc.jumpkick.testing.FakePrograms;
import cc.jumpkick.testing.Symlinks;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.Comparator;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

class ProjectIdentityTest {

    @Test
    void path_tier_is_stable_for_same_checkout() throws Exception {
        // Sandbox OUTSIDE the repo: the build's java.io.tmpdir is build/tmp, inside the checkout,
        // so a plain @TempDir has the repo's .git as an ancestor and resolve() would pick the GIT
        // tier instead of PATH.
        Path dir = Files.createTempDirectory(Path.of(System.getProperty("user.home")), ".jk-pid-test-");
        try {
            Files.writeString(dir.resolve("jk.toml"), """
                    name = "demo"
                    version = "0.1.0"

                    [java]
                    group = "com.example"
                    """);
            ProjectIdentity a = ProjectIdentity.resolve(dir);
            ProjectIdentity b = ProjectIdentity.resolve(dir);
            assertThat(a.id()).isEqualTo(b.id());
            assertThat(a.source()).isEqualTo(ProjectIdentity.Source.PATH);
            assertThat(a.coord()).isEqualTo("com.example:demo");
            assertThat(ProjectIds.isValid(a.id())).isTrue();
        } finally {
            try (var walk = Files.walk(dir)) {
                walk.sorted(Comparator.reverseOrder()).forEach(p -> {
                    try {
                        Files.deleteIfExists(p);
                    } catch (IOException ignored) {
                        // best-effort cleanup
                    }
                });
            }
        }
    }

    @Test
    void coord_rename_preserves_identity_for_lockless_projects(@TempDir Path dir, @TempDir Path stateDir)
            throws Exception {
        // Coord is display metadata, not identity material: renaming project
        // group/name must not split a lockless project into two dashboard projects.
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        Files.writeString(dir.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.example"
                """);
        ProjectIdentity before = ProjectIdentity.resolve(dir);
        Files.writeString(dir.resolve("jk.toml"), """
                name = "other"
                version = "0.1.0"

                [java]
                group = "org.renamed"
                """);
        ProjectIdentity after = ProjectIdentity.resolve(dir);
        assertThat(after.id()).isEqualTo(before.id());
        assertThat(after.coord()).isEqualTo("org.renamed:other");
    }

    /**
     * Identity is resolved by scanning, not parsing — the same route {@code coordOf} already took,
     * so the whole type stays off the CLI's reachability graph. The observable
     * consequence: a manifest jk cannot parse still has a stable identity, so history and dashboard
     * routes survive a half-edited {@code jk.toml}.
     */
    @Test
    void explicit_id_is_read_from_a_manifest_that_does_not_parse(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "demo"
                id = "explicit-project-id-44556677"

                [java.dependencies
                """);
        ProjectIdentity id = ProjectIdentity.resolve(dir);
        assertThat(id.source()).isEqualTo(ProjectIdentity.Source.EXPLICIT);
        assertThat(id.id()).isEqualTo("explicit-project-id-44556677");
    }

    @Test
    void coord_inherits_group_from_workspace_root(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "root"
                version = "0.1.0"

                [java]
                group = "com.example"

                [workspace]
                members = ["api"]
                """);
        Path api = dir.resolve("api");
        Files.createDirectories(api);
        Files.writeString(api.resolve("jk.toml"), """
                name = "api"
                version = "0.1.0"

                [java]
                group.workspace = true
                """);
        assertThat(ProjectIdentity.coordOf(api)).isEqualTo("com.example:api");
        assertThat(ProjectIdentity.coordOf(dir)).isEqualTo("com.example:root");
    }

    /** A symlinked spelling and the directory it points at are one id. */
    @Test
    void a_symlinked_spelling_hashes_to_the_same_id(@TempDir Path tmp, @TempDir Path stateDir) throws Exception {
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        Path real = Files.createDirectories(tmp.resolve("checkout"));
        Files.writeString(real.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.example"
                """);
        Path link = Symlinks.create(tmp.resolve("link"), real);

        ProjectIdentity viaLink = ProjectIdentity.resolve(link);
        ProjectIdentity direct = ProjectIdentity.resolve(real);

        assertThat(viaLink.id()).isEqualTo(direct.id());
        assertThat(viaLink.gitRelPath()).isEqualTo(direct.gitRelPath());
    }

    /**
     * A git that neither exits nor closes its pipe (a credential prompt, a hung filesystem) must
     * fall to the probe's bound rather than hang the lock write that asked for the identity.
     */
    @Test
    @EnabledOnOs({OS.LINUX, OS.MAC})
    void a_stuck_probe_falls_to_its_timeout(@TempDir Path dir) throws Exception {
        Path stuck = script(dir, "stuck", "#!/bin/sh\necho partial\nsleep 30\n");
        long t0 = System.nanoTime();

        String out = ProjectIdentity.run(dir, Duration.ofMillis(300), List.of(stuck.toString()));

        assertThat(out).isNull();
        assertThat(Duration.ofNanos(System.nanoTime() - t0)).isLessThan(Duration.ofSeconds(10));
    }

    @Test
    @EnabledOnOs({OS.LINUX, OS.MAC})
    void a_finished_probe_returns_its_output_and_a_failed_one_nothing(@TempDir Path dir) throws Exception {
        Path ok = script(dir, "ok", "#!/bin/sh\nprintf 'top\\n'\n");
        Path failing = script(dir, "failing", "#!/bin/sh\necho nope\nexit 1\n");

        assertThat(ProjectIdentity.run(dir, Duration.ofSeconds(5), List.of(ok.toString())))
                .isEqualTo("top\n");
        assertThat(ProjectIdentity.run(dir, Duration.ofSeconds(5), List.of(failing.toString())))
                .isNull();
        assertThat(ProjectIdentity.run(
                        dir,
                        Duration.ofSeconds(5),
                        List.of(dir.resolve("absent").toString())))
                .isNull();
    }

    private static Path script(Path dir, String name, String body) throws IOException {
        return FakePrograms.warmed(dir.resolve(name), body);
    }

    /**
     * The id is scanned from the lock's head, so a lock this jk cannot read as a whole — one a
     * newer jk wrote in a schema this one refuses — still routes its history to the same project.
     */
    @Test
    void lock_id_is_read_from_a_lock_this_jk_cannot_parse(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.example"
                """);
        Files.writeString(dir.resolve("jk-lock.toml"), """
                version = 99
                generated-by = "jk 9.0.0"
                resolution-algorithm = "pubgrub-v1"
                project-id = "ffeeddccbbaa99887766554433221100"

                [[artifact]]
                name = "g:a:jar:"
                version = "1.0"
                source = "central"
                """);
        ProjectIdentity id = ProjectIdentity.resolve(dir);
        assertThat(id.source()).isEqualTo(ProjectIdentity.Source.LOCK);
        assertThat(id.id()).isEqualTo("ffeeddccbbaa99887766554433221100");
    }

    /** The manifest's own id first, then the one the lock records, before anything is hashed. */
    @Test
    void an_explicit_id_wins_over_the_locks_and_the_locks_over_a_hash(@TempDir Path dir) throws Exception {
        String manifest = """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.example"
                """;
        Files.writeString(dir.resolve("jk.toml"), manifest);
        Files.writeString(dir.resolve("jk-lock.toml"), "project-id = \"aabbccddeeff00112233445566778899\"\n");

        ProjectIdentity locked = ProjectIdentity.resolve(dir);
        assertThat(locked.source()).isEqualTo(ProjectIdentity.Source.LOCK);
        assertThat(locked.id()).isEqualTo("aabbccddeeff00112233445566778899");

        Files.writeString(dir.resolve("jk.toml"), "id = \"explicit-project-id-00112233\"\n" + manifest);
        ProjectIdentity explicit = ProjectIdentity.resolve(dir);
        assertThat(explicit.source()).isEqualTo(ProjectIdentity.Source.EXPLICIT);
        assertThat(explicit.id()).isEqualTo("explicit-project-id-00112233");
        assertThat(explicit.coord()).isEqualTo("com.example:demo");
    }
}
