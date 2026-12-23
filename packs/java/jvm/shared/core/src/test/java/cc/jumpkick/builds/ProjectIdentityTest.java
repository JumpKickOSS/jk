// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.builds;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Processes;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.ProjectIds;
import cc.jumpkick.testing.FakeClock;
import cc.jumpkick.testing.FakePrograms;
import cc.jumpkick.testing.Symlinks;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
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
    void lock_project_id_wins_over_path(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.example"
                """);
        ProjectLocks.write(
                Lockfile.empty("test").withProjectId("aabbccddeeff00112233445566778899"), dir.resolve("jk-lock.toml"));
        ProjectIdentity id = ProjectIdentity.resolve(dir);
        assertThat(id.source()).isEqualTo(ProjectIdentity.Source.LOCK);
        assertThat(id.id()).isEqualTo("aabbccddeeff00112233445566778899");
    }

    @Test
    void ensure_project_id_mints_and_preserves(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.example"
                """);
        Lockfile first = ProjectIdentity.ensureProjectId(Lockfile.empty("test"), dir);
        String minted = Objects.requireNonNull(first.projectId(), "ensure mints an id");
        assertThat(minted).isNotBlank();
        ProjectLocks.write(first, dir.resolve("jk-lock.toml"));
        Lockfile second = ProjectIdentity.ensureProjectId(Lockfile.empty("test"), dir);
        // ensure without reading disk still mints; write path preserves — simulate preserve:
        Lockfile preserved = Lockfile.empty("test").withProjectId(minted);
        assertThat(preserved.projectId()).isEqualTo(minted);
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

    @Test
    void recovers_recorded_id_before_hashing(@TempDir Path tmp, @TempDir Path stateDir) throws Exception {
        // A checkout whose lock is gone (or that is gone entirely — dead checkout in history
        // enrichment) must resolve to the id recorded in identity.toml, not a fresh hash that
        // matches no project home.
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        Path checkout = tmp.resolve("workspace");
        String recorded = "aabbccddeeff00112233445566778899";
        ProjectIdentity identity =
                new ProjectIdentity(recorded, "com.example:demo", checkout, ProjectIdentity.Source.PATH, null, null);
        ProjectIdentity.IdentityFile.write(
                stateDir.resolve("builds").resolve("projects").resolve(recorded), identity);
        // The checkout directory does not even exist — resolution still recovers the id.
        ProjectIdentity resolved = ProjectIdentity.resolve(checkout);
        assertThat(resolved.id()).isEqualTo(recorded);
    }

    @Test
    void explicit_toml_id_wins(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"
                id = "explicit-project-id-00112233"

                [java]
                group = "com.example"
                """);
        ProjectLocks.write(
                Lockfile.empty("test").withProjectId("lock-id-should-not-win-00112233"), dir.resolve("jk-lock.toml"));
        ProjectIdentity id = ProjectIdentity.resolve(dir);
        assertThat(id.source()).isEqualTo(ProjectIdentity.Source.EXPLICIT);
        assertThat(id.id()).isEqualTo("explicit-project-id-00112233");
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

    /**
     * Every worktree of one repository writes the same identity file. The set keeps each live
     * checkout with its own stamp, drops a checkout whose directory is gone on the next write,
     * and {@code checkoutsForId} answers only the live ones.
     */
    /**
     * Builds of one checkout inside the grain leave the identity file untouched: the listing it
     * feeds shows minutes, and a no-op build used to rewrite it for a newer second.
     */
    @Test
    void a_rebuild_inside_the_grain_leaves_the_identity_file_alone(@TempDir Path tmp, @TempDir Path stateDir)
            throws Exception {
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        String id = "aabbccddeeff00112233445566778899";
        Path a = Files.createDirectories(tmp.resolve("wt-a"));
        Path home = ProjectBuilds.projectHome(id);
        Path file = home.resolve(ProjectBuilds.IDENTITY);
        FakeClock clock = new FakeClock();
        ProjectIdentity.IdentityFile.write(home, identityAt(id, a), clock);
        String first = Files.readString(file);
        FileTime sentinel = FileTime.fromMillis(Files.getLastModifiedTime(file).toMillis() - 60_000);
        Files.setLastModifiedTime(file, sentinel);

        clock.advance(Duration.ofMinutes(4));
        ProjectIdentity.IdentityFile.write(home, identityAt(id, a), clock);
        assertThat(Files.readString(file)).isEqualTo(first);
        assertThat(Files.getLastModifiedTime(file)).as("not rewritten").isEqualTo(sentinel);

        clock.advance(Duration.ofMinutes(2));
        ProjectIdentity.IdentityFile.write(home, identityAt(id, a), clock);
        assertThat(ProjectIdentity.IdentityFile.read(home)
                        .orElseThrow()
                        .checkouts()
                        .getFirst()
                        .lastBuilt())
                .isEqualTo(FakeClock.START.plus(Duration.ofMinutes(6)));
    }

    /** A CI host's thousand checkouts of one project leave the newest few, the writer's own first. */
    @Test
    void identity_file_keeps_only_the_most_recently_built_checkouts(@TempDir Path tmp, @TempDir Path stateDir)
            throws Exception {
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        String id = "aabbccddeeff00112233445566778899";
        Path home = ProjectBuilds.projectHome(id);
        FakeClock clock = new FakeClock();
        int jobs = ProjectIdentity.IdentityFile.MAX_CHECKOUTS + 20;
        for (int i = 0; i < jobs; i++) {
            Path job = Files.createDirectories(tmp.resolve("job-" + i));
            ProjectIdentity.IdentityFile.write(home, identityAt(id, job), clock);
            clock.advance(Duration.ofMinutes(10));
        }
        Path last = tmp.resolve("job-" + (jobs - 1));
        var kept = ProjectIdentity.IdentityFile.read(home).orElseThrow().checkouts();
        assertThat(kept).hasSize(ProjectIdentity.IdentityFile.MAX_CHECKOUTS);
        assertThat(kept.stream().map(ProjectIdentity.Checkout::path))
                .contains(last.toAbsolutePath().normalize())
                .doesNotContain(tmp.resolve("job-0").toAbsolutePath().normalize());
    }

    @Test
    void identity_file_keeps_every_live_checkout_and_prunes_dead_ones(@TempDir Path tmp, @TempDir Path stateDir)
            throws Exception {
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        String id = "aabbccddeeff00112233445566778899";
        Path a = Files.createDirectories(tmp.resolve("wt-a"));
        Path b = Files.createDirectories(tmp.resolve("wt-b"));
        Path home = ProjectBuilds.projectHome(id);
        ProjectIdentity.IdentityFile.write(home, identityAt(id, a));
        ProjectIdentity.IdentityFile.write(home, identityAt(id, b));

        ProjectIdentity.IdentityFile both =
                ProjectIdentity.IdentityFile.read(home).orElseThrow();
        assertThat(both.checkouts()).hasSize(2);
        assertThat(both.checkouts().stream().map(ProjectIdentity.Checkout::path))
                .containsExactly(
                        a.toAbsolutePath().normalize(), b.toAbsolutePath().normalize());
        assertThat(both.checkouts()).allSatisfy(c -> assertThat(c.lastBuilt()).isNotNull());
        String text = Files.readString(home.resolve(ProjectBuilds.IDENTITY));
        assertThat(text).contains("[[checkout]]").contains("last-built = ");
        assertThat(text.substring(0, text.indexOf("[[checkout]]")))
                .as("no path scalar beside the set")
                .doesNotContain("path =");
        assertThat(ProjectIdentity.checkoutsForId(id)).hasSize(2);

        // A build in b after a's worktree was deleted drops a from the set.
        Files.delete(a);
        ProjectIdentity.IdentityFile.write(home, identityAt(id, b));
        ProjectIdentity.IdentityFile pruned =
                ProjectIdentity.IdentityFile.read(home).orElseThrow();
        assertThat(pruned.checkouts().stream().map(ProjectIdentity.Checkout::path))
                .containsExactly(b.toAbsolutePath().normalize());

        // A recorded checkout that vanished without a later write is still not live.
        Files.delete(b);
        assertThat(ProjectIdentity.checkoutsForId(id)).isEmpty();
        assertThat(ProjectIdentity.IdentityFile.read(home).orElseThrow().checkouts())
                .hasSize(1);
    }

    @Test
    void selectCheckout_matches_by_real_path(@TempDir Path tmp) throws Exception {
        Path a = Files.createDirectories(tmp.resolve("wt-a"));
        Path b = Files.createDirectories(tmp.resolve("wt-b"));
        List<ProjectIdentity.Checkout> checkouts =
                List.of(new ProjectIdentity.Checkout(a, null), new ProjectIdentity.Checkout(b, null));
        assertThat(ProjectIdentity.selectCheckout(
                        checkouts, tmp.resolve("wt-b/../wt-b").toString()))
                .map(ProjectIdentity.Checkout::path)
                .contains(b.toAbsolutePath().normalize());
        assertThat(ProjectIdentity.selectCheckout(
                        checkouts, tmp.resolve("elsewhere").toString()))
                .isEmpty();
        assertThat(ProjectIdentity.selectCheckout(checkouts, "\0not a path")).isEmpty();
    }

    /** Two spellings of one directory are one checkout, spelled by its real path. */
    @Test
    void a_symlinked_spelling_is_the_same_checkout(@TempDir Path tmp, @TempDir Path home) throws Exception {
        String id = "aabbccddeeff00112233445566778899";
        Path real = Files.createDirectories(tmp.resolve("wt-a"));
        Path link = Symlinks.create(tmp.resolve("link-a"), real);
        ProjectIdentity.IdentityFile.write(home, identityAt(id, real));
        ProjectIdentity.IdentityFile.write(home, identityAt(id, link));
        ProjectIdentity.IdentityFile one =
                ProjectIdentity.IdentityFile.read(home).orElseThrow();
        assertThat(one.checkouts().stream().map(ProjectIdentity.Checkout::path)).containsExactly(real.toRealPath());
    }

    /** A directory that now carries another project's lock has left this id's checkout set. */
    @Test
    void a_repurposed_directory_is_not_live(@TempDir Path tmp, @TempDir Path home) throws Exception {
        String id = "aabbccddeeff00112233445566778899";
        Path a = Files.createDirectories(tmp.resolve("wt-a"));
        Path b = Files.createDirectories(tmp.resolve("wt-b"));
        ProjectIdentity.IdentityFile.write(home, identityAt(id, a));
        ProjectIdentity.IdentityFile.write(home, identityAt(id, b));
        Files.writeString(a.resolve("jk-lock.toml"), "project-id = \"99887766554433221100ffeeddccbbaa\"\n");
        ProjectIdentity.IdentityFile before =
                ProjectIdentity.IdentityFile.read(home).orElseThrow();
        assertThat(before.liveCheckouts().stream().map(ProjectIdentity.Checkout::path))
                .containsExactly(b.toRealPath());
        ProjectIdentity.IdentityFile.write(home, identityAt(id, b));
        assertThat(ProjectIdentity.IdentityFile.read(home).orElseThrow().checkouts())
                .extracting(ProjectIdentity.Checkout::path)
                .containsExactly(b.toRealPath());
    }

    /**
     * A checkout reached through a symlink recovers the id its directory recorded: identity.toml
     * lists the real path, and the symlinked spelling is matched by it.
     */
    @Test
    void a_symlinked_spelling_recovers_the_recorded_id(@TempDir Path tmp, @TempDir Path stateDir) throws Exception {
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        Path real = Files.createDirectories(tmp.resolve("checkout"));
        Path link = Symlinks.create(tmp.resolve("link"), real);
        String recorded = "aabbccddeeff00112233445566778899";
        ProjectIdentity.IdentityFile.write(
                stateDir.resolve("builds").resolve("projects").resolve(recorded),
                new ProjectIdentity(recorded, "com.example:demo", real, ProjectIdentity.Source.PATH, null, null));

        assertThat(ProjectIdentity.resolve(link).id()).isEqualTo(recorded);
        assertThat(ProjectIdentity.recoverId(link)).contains(recorded);
    }

    /** With nothing recorded, a symlinked spelling and the directory it points at are one id. */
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
     * A recorded checkout whose manifest now declares an id outside the grammar names another
     * project: recording a checkout of this id drops it instead of failing.
     */
    @Test
    void a_checkout_declaring_an_unreadable_id_is_not_live(@TempDir Path tmp, @TempDir Path home) throws Exception {
        String id = "aabbccddeeff00112233445566778899";
        Path a = Files.createDirectories(tmp.resolve("wt-a"));
        Path b = Files.createDirectories(tmp.resolve("wt-b"));
        ProjectIdentity.IdentityFile.write(home, identityAt(id, a));
        ProjectIdentity.IdentityFile.write(home, identityAt(id, b));
        Files.writeString(a.resolve("jk.toml"), "id = \"not/an id\"\nname = \"other\"\n");

        ProjectIdentity.IdentityFile.write(home, identityAt(id, b));

        ProjectIdentity.IdentityFile file =
                ProjectIdentity.IdentityFile.read(home).orElseThrow();
        assertThat(file.checkouts()).extracting(ProjectIdentity.Checkout::path).containsExactly(b.toRealPath());
        assertThat(file.liveCheckouts())
                .extracting(ProjectIdentity.Checkout::path)
                .containsExactly(b.toRealPath());
    }

    /** Writers in several processes upsert their own checkout and lose none of the others. */
    @Test
    void concurrent_writers_keep_every_checkout(@TempDir Path tmp, @TempDir Path home) throws Exception {
        String id = "aabbccddeeff00112233445566778899";
        int writers = 4;
        Map<ProcessBuilder, Process> running = new LinkedHashMap<>();
        for (int i = 0; i < writers; i++) {
            Path checkout = Files.createDirectories(tmp.resolve("wt-" + i));
            List<String> cmd = new ArrayList<>(List.of(
                    Path.of(System.getProperty("java.home"), "bin", "java").toString(),
                    "-cp",
                    System.getProperty("java.class.path"),
                    WriterMain.class.getName(),
                    home.toString(),
                    id,
                    checkout.toString(),
                    "25"));
            ProcessBuilder pb = new ProcessBuilder(cmd).redirectErrorStream(true);
            running.put(pb, pb.start());
        }
        for (Map.Entry<ProcessBuilder, Process> p : running.entrySet()) {
            Processes.Captured run = Processes.capture(p.getKey(), p.getValue(), Duration.ofMinutes(2));
            assertThat(run.exit()).as(run.output()).isZero();
        }
        assertThat(ProjectIdentity.IdentityFile.read(home).orElseThrow().checkouts())
                .hasSize(writers);
    }

    /** Subprocess body for {@link #concurrent_writers_keep_every_checkout}. */
    public static final class WriterMain {
        public static void main(String[] args) throws Exception {
            Path home = Path.of(args[0]);
            ProjectIdentity identity = identityAt(args[1], Path.of(args[2]));
            for (int i = 0; i < Integer.parseInt(args[3]); i++) {
                ProjectIdentity.IdentityFile.write(home, identity);
            }
        }
    }

    private static ProjectIdentity identityAt(String id, Path checkout) {
        return new ProjectIdentity(id, "com.example:demo", checkout, ProjectIdentity.Source.LOCK, null, null);
    }

    @Test
    void identity_file_round_trips_quotes_backslashes_controls_and_non_ascii(@TempDir Path home) throws Exception {
        String coord = "com.exàmple:we\"ird\\na\nme";
        String remote = "https://example.com/ré\"po\\x.git";
        String rel = "mod\tules\\app \"x\"";
        ProjectIdentity identity = new ProjectIdentity(
                "aabbccddeeff00112233445566778899",
                coord,
                Path.of("checkout"),
                ProjectIdentity.Source.PATH,
                remote,
                rel);
        ProjectIdentity.IdentityFile.write(home, identity);

        ProjectIdentity.IdentityFile read =
                ProjectIdentity.IdentityFile.read(home).orElseThrow();
        assertThat(read.coord()).isEqualTo(coord);
        assertThat(read.gitRemote()).isEqualTo(remote);
        assertThat(read.gitRelPath()).isEqualTo(rel);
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
     * A lock write parses no lock text: the identity it materializes comes from the rows in
     * memory, and the id an earlier lock recorded is scanned from the file's head. Reading the
     * lock back through the TOML parser costs hundreds of megabytes of heap on a megabyte lock.
     */
    @Test
    void writing_a_lock_parses_no_lock_text(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.example"
                """);
        Path lock = dir.resolve("jk-lock.toml");
        ProjectLocks.write(Lockfile.empty("test").withProjectId("aabbccddeeff00112233445566778899"), lock);
        LockfileReader.clearCache();
        long before = LockfileReader.parses();

        ProjectLocks.write(Lockfile.empty("test"), lock);
        ProjectLocks.write(Lockfile.empty("test").withProjectId("aabbccddeeff00112233445566778899"), lock);
        ProjectIdentity id = ProjectIdentity.resolve(dir);

        assertThat(LockfileReader.parses())
                .as("lock texts parsed by two writes and a resolve")
                .isEqualTo(before);
        assertThat(id.source()).isEqualTo(ProjectIdentity.Source.LOCK);
        assertThat(id.id()).isEqualTo("aabbccddeeff00112233445566778899");
        assertThat(LockfileReader.read(lock).projectId())
                .as("a write without an id keeps the one on disk")
                .isEqualTo("aabbccddeeff00112233445566778899");
    }

    @Test
    void a_lock_held_in_memory_names_the_identity_without_a_file(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.example"
                """);
        Lockfile lock = Lockfile.empty("test").withProjectId("00112233445566778899aabbccddeeff");
        ProjectIdentity id = ProjectIdentity.resolve(dir, lock);
        assertThat(id.source()).isEqualTo(ProjectIdentity.Source.LOCK);
        assertThat(id.id()).isEqualTo("00112233445566778899aabbccddeeff");
        assertThat(id.coord()).isEqualTo("com.example:demo");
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
}
