// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Os;
import cc.jumpkick.testing.Sleepers;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.HexFormat;
import java.util.List;
import java.util.Set;
import java.util.stream.Stream;
import org.junit.jupiter.api.Assumptions;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The startup caches' retention: a snapshot keeps what was mapped in the last 12 hours, a release
 * keeps everything of its own version, another version's go, and a critical volume takes unused
 * ones oldest first. Every case runs on an injected clock, versions and file times.
 */
class StartupCachesTest {

    private static final long HOUR = Duration.ofHours(1).toMillis();
    private static final long NOW = 1_800_000_000_000L;
    private static final String SNAPSHOT = "0.54.0-SNAPSHOT";
    private static final String RELEASE = "0.54.0";
    private static final StartupCaches.Deleter DELETE = Files::deleteIfExists;

    /** No recording is being written anywhere. */
    private static final StartupCaches.Recorders NO_RECORDER = (pid, cache, mtime) -> false;

    private int keys;

    /** A worker cache of {@code tool} for {@code version} and JDK tag {@code jdk}, last mapped {@code hoursAgo}. */
    private Path worker(Path state, String tool, String version, String jdk, long hoursAgo, int bytes)
            throws IOException {
        String key = HexFormat.of().toHexDigits((long) ++keys);
        Path dir = Files.createDirectories(state.resolve("aot"));
        return aged(
                Files.write(dir.resolve(tool + "-" + version + "-" + jdk + "-" + key + ".aot"), new byte[bytes]),
                hoursAgo);
    }

    private static Path aged(Path p, long hoursAgo) throws IOException {
        Files.setLastModifiedTime(p, FileTime.fromMillis(NOW - hoursAgo * HOUR));
        return p;
    }

    private static List<Path> left(Path state) throws IOException {
        try (Stream<Path> s = Files.list(StartupCaches.dir(state))) {
            return s.toList();
        }
    }

    private static Set<Path> held(Path... paths) {
        Set<Path> s = new HashSet<>();
        for (Path p : paths) s.add(p.toAbsolutePath().normalize());
        return s;
    }

    /**
     * Ten installs of one snapshot version two hours apart, each a new key for every tool:
     * what stays is the live set and what was mapped in the last 12 hours, nothing older.
     * On the base every one of them stayed for 14 days.
     */
    @Test
    void repeated_installs_of_one_snapshot_leave_the_live_set_and_the_last_12_hours(@TempDir Path state)
            throws IOException {
        List<Path> recent = new ArrayList<>();
        List<Path> old = new ArrayList<>();
        for (int install = 0; install < 10; install++) {
            long hoursAgo = 2L * (10 - install) + 1; // 21, 19, … 3 hours ago
            List<Path> set = List.of(
                    worker(state, "java-compiler", SNAPSHOT, "aaaaaaaa", hoursAgo, 10),
                    worker(state, "formatter", SNAPSHOT, "aaaaaaaa", hoursAgo, 10),
                    worker(state, "graph", SNAPSHOT, "aaaaaaaa", hoursAgo, 10),
                    worker(state, "scalac", SNAPSHOT, "aaaaaaaa", hoursAgo, 10));
            (hoursAgo < 12 ? recent : old).addAll(set);
        }
        Path liveWorker = worker(state, "java-compiler", SNAPSHOT, "aaaaaaaa", 30, 10);
        Path liveEngine = worker(state, "scalac", SNAPSHOT, "aaaaaaaa", 30, 10);

        StartupCaches.Report r =
                StartupCaches.sweep(state, SNAPSHOT, held(liveWorker, liveEngine), NOW, DELETE, NO_RECORDER);

        List<Path> expected = new ArrayList<>(recent);
        expected.add(liveWorker);
        expected.add(liveEngine);
        assertThat(left(state)).containsExactlyInAnyOrderElementsOf(expected);
        assertThat(r.deleted()).isEqualTo(old.size());
        assertThat(r.skipped()).isZero();
    }

    @Test
    void a_cache_in_use_survives_whatever_its_age(@TempDir Path state) throws IOException {
        Path mapped = worker(state, "kotlinc", SNAPSHOT, "aaaaaaaa", 24 * 30, 10);
        Path unmapped = worker(state, "kotlinc", SNAPSHOT, "aaaaaaaa", 13, 10);
        Path recorded = worker(state, "kotlinc", SNAPSHOT, "aaaaaaaa", 0, 10);

        StartupCaches.sweep(state, SNAPSHOT, held(mapped), NOW, DELETE, NO_RECORDER);

        assertThat(mapped).exists();
        assertThat(unmapped).doesNotExist();
        assertThat(recorded)
                .as("another engine of this home recorded it seconds ago: its mtime is fresh")
                .exists();
    }

    /** A release deletes nothing by age, not even another JDK's cache; on the base both went after 14 days. */
    @Test
    void a_release_keeps_its_caches_unmapped_for_60_days_on_any_jdk(@TempDir Path state) throws IOException {
        Path sameJdk = worker(state, "java-compiler", RELEASE, "aaaaaaaa", 24 * 60, 10);
        Path otherJdk = worker(state, "java-compiler", RELEASE, "bbbbbbbb", 24 * 60, 10);
        Path sibling = worker(state, "java-compiler", RELEASE, "aaaaaaaa", 24 * 61, 10);
        Path ownEngine = worker(state, "scalac", RELEASE, "aaaaaaaa", 24 * 60, 10);

        StartupCaches.Report r = StartupCaches.sweep(state, RELEASE, Set.of(), NOW, DELETE, NO_RECORDER);

        assertThat(r.deleted()).isZero();
        assertThat(left(state)).containsExactlyInAnyOrder(sameJdk, otherJdk, sibling, ownEngine);
    }

    /** A new version deletes every cache of the old one, fresh or not: snapshot to release and back. */
    @Test
    void an_engine_of_another_version_deletes_all_of_the_old_versions(@TempDir Path state) throws IOException {
        Path snapWorker = worker(state, "graph", SNAPSHOT, "aaaaaaaa", 0, 10);
        Path snapEngine = worker(state, "scalac", SNAPSHOT, "aaaaaaaa", 0, 10);
        Path olderRelease = worker(state, "graph", "0.53.0", "aaaaaaaa", 0, 10);
        Path legacy = Files.writeString(state.resolve("aot").resolve("kotlinc-0.13.8-3d5aa37c6f2e823d.aot"), "x");
        Path notACache = Files.writeString(state.resolve("aot").resolve("aot.toml"), "x");

        StartupCaches.sweep(state, RELEASE, Set.of(), NOW, DELETE, NO_RECORDER);

        assertThat(left(state)).containsExactly(notACache);
        assertThat(snapWorker).doesNotExist();
        assertThat(snapEngine).doesNotExist();
        assertThat(olderRelease).doesNotExist();
        assertThat(legacy).doesNotExist();

        Path release = worker(state, "graph", RELEASE, "aaaaaaaa", 0, 10);
        Path releaseEngine = worker(state, "scalac", RELEASE, "aaaaaaaa", 0, 10);
        StartupCaches.sweep(state, "0.55.0-SNAPSHOT", Set.of(), NOW, DELETE, NO_RECORDER);
        assertThat(release).doesNotExist();
        assertThat(releaseEngine).doesNotExist();
    }

    /**
     * Whether a pid may still be recording is read so that a reused pid keeps a temp, never takes a
     * live one: a live process counts only if it started before the temp was last written.
     */
    @Test
    void a_reused_pid_never_counts_as_the_engine_that_named_a_temp() throws Exception {
        long own = ProcessHandle.current().pid();
        long now = System.currentTimeMillis();
        assertThat(StartupCaches.startedBefore(own, now))
                .as("this live process wrote it")
                .isTrue();
        assertThat(StartupCaches.startedBefore(own, 0))
                .as("a process that started after the write reused the pid")
                .isFalse();
        Process gone = Sleepers.sleeper(0).start();
        gone.waitFor();
        assertThat(StartupCaches.startedBefore(gone.pid(), now))
                .as("a dead pid")
                .isFalse();
    }

    /** In use is read off command lines: the flag a worker maps its cache with, nothing else. */
    @Test
    void a_command_line_names_the_caches_it_maps(@TempDir Path state) {
        Path cache = state.resolve("aot").resolve("graph-0.54.0-aaaaaaaa-0123456789abcdef.aot");
        assertThat(StartupCaches.mappedBy(List.of("java", "-XX:AOTCache=" + cache, "-Xlog:aot=off", "-cp", "w.jar")))
                .containsExactly(cache.toAbsolutePath().normalize());
        assertThat(StartupCaches.mappedBy(List.of("java", "-XX:AOTCacheOutput=" + cache, "-Dx=-XX:AOTCache=y")))
                .as("a recording's output and a mention inside another flag map nothing")
                .isEmpty();
    }

    /** A JVM that maps {@code cache} and sleeps a minute: a worker as the engine starts one. */
    static ProcessBuilder javaSleeper(Path dir, Path cache) throws IOException {
        Path src = Files.writeString(
                dir.resolve("Sleep.java"),
                "class Sleep { public static void main(String[] a) throws Exception { Thread.sleep(60_000); } }");
        String java = Path.of(System.getProperty("java.home"), "bin", Os.isWindows() ? "java.exe" : "java")
                .toString();
        return new ProcessBuilder(java, "-XX:AOTCache=" + cache, "-Xlog:aot=off", src.toString());
    }

    /**
     * Where the OS shows other processes' arguments (macOS, Linux), a cache one of them names is in
     * use too: another engine of the home and its workers.
     */
    @Test
    void a_cache_another_process_maps_is_in_use_where_the_os_shows_it(@TempDir Path state) throws Exception {
        Assumptions.assumeTrue(
                ProcessHandle.current().info().arguments().isPresent(),
                "this platform shows no process arguments; only this engine's own workers count there");
        Path cache = worker(state, "graph", SNAPSHOT, "aaaaaaaa", 30, 10);
        Process p = Sleepers.sleeperMentioning(60, "-XX:AOTCache=" + cache).start();
        Path normal = cache.toAbsolutePath().normalize();
        try {
            Set<Path> inUse = StartupCaches.inUse(WorkerLeases.engine(), StartupCaches.OTHER_PROCESSES);
            assertThat(inUse).contains(normal);
            StartupCaches.sweep(state, SNAPSHOT, inUse, NOW, DELETE, NO_RECORDER);
            assertThat(cache).exists();
        } finally {
            p.destroyForcibly().waitFor();
        }
        assertThat(StartupCaches.inUse(WorkerLeases.engine(), StartupCaches.OTHER_PROCESSES))
                .doesNotContain(normal);
    }
}
