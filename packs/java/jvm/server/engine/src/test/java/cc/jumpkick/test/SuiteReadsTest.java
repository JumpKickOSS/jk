// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.TestSelection;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.Processes;
import cc.jumpkick.orchestrator.DiscoveryRules;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.NetworkInterface;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.nio.file.attribute.FileTime;
import java.nio.file.attribute.PosixFilePermissions;
import java.time.Duration;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.TimeUnit;
import java.util.regex.Pattern;
import java.util.stream.Stream;
import jdk.jfr.consumer.RecordedEvent;
import jdk.jfr.consumer.RecordingFile;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Assumptions;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A suite JVM's reads are recorded, and those no key covers are what it is found to depend on. */
class SuiteReadsTest {

    /**
     * A file under a recording's name that is no recording (a torn write, a test's stand-in) is
     * reported unreadable and left closed: RecordingFile's constructor fails after opening such a
     * file and keeps it open, which on Windows kept it, and its directory, from being deleted.
     */
    @Test
    void a_file_that_is_no_recording_reads_as_incomplete_and_is_not_held_open(@TempDir Path tmp) throws Exception {
        Path reads = Files.createDirectories(tmp.resolve("suite-reads"));
        Path torn = Files.writeString(reads.resolve("torn.jfr"), "not a recording");

        SuiteReads.Observed seen = SuiteReads.collect(reads, tmp);

        assertThat(seen.complete()).as("a torn recording vouches for nothing").isFalse();
        Files.delete(torn);
        assertThat(torn).doesNotExist();
    }

    /**
     * jk's own environment probe, which every probed test JVM reads as it loads a probe class, is
     * never an input of the suite: with {@code -Duser.timezone} on the fork it is read mid-run, and
     * keying it called it changed under every suite that ran beside another (each launch touches it).
     * A file of the same name anywhere else is read like any other.
     */
    @Test
    void the_environment_probe_jar_is_never_an_input(@TempDir Path tmp) throws Exception {
        Path probeJar =
                Files.createDirectories(tmp.resolve("cache/env-reads")).resolve("env-probe-0123456789abcdef.jar");
        Files.writeString(probeJar, "probe");
        Path lookalike = Files.writeString(tmp.resolve("env-probe-0123456789abcdef.jar"), "user's");
        SuiteReads.Observed seen =
                new SuiteReads.Observed(new TreeSet<>(List.of(probeJar, lookalike)), Set.of(), Set.of(), true);
        assertThat(DiscoveryRules.undeclared(seen.files(), List.of())).containsExactly(lookalike);
    }

    /**
     * A file of the workspace the suite read and then removed is an input still, keyed as absent, so a
     * checkout that holds it runs the suite again. One outside the workspace, gone, is some tool's
     * temporary file.
     */
    @Test
    void a_workspace_file_gone_after_the_run_is_still_an_input(@TempDir Path tmp) {
        Path ws = tmp.resolve("ws");
        Path consumed = ws.resolve("a/fixture.json");
        Path temporary = tmp.resolve("elsewhere/tool.tmp");
        Set<Path> read = new TreeSet<>(List.of(consumed, temporary));

        assertThat(DiscoveryRules.undeclared(read, List.of(), ws, 0)).containsExactly(consumed);
        assertThat(DiscoveryRules.undeclared(read, List.of(ws.resolve("a")), ws, 0))
                .as("under a root the key covers already")
                .isEmpty();
        assertThat(DiscoveryRules.undeclared(read, List.of())).isEmpty();
    }

    @Test
    void a_recorded_jvm_reports_the_files_it_read(@TempDir Path tmp) throws Exception {
        Path data = Files.writeString(tmp.resolve("data.txt"), "payload");
        Path covered = Files.createDirectories(tmp.resolve("covered"));
        Files.writeString(covered.resolve("in.txt"), "keyed");
        Path probe = Files.writeString(tmp.resolve("Probe.java"), """
                import java.nio.file.*;
                class Probe {
                    public static void main(String[] a) throws Exception {
                        Files.readAllBytes(Path.of("data.txt"));
                        Files.readAllBytes(Path.of("covered/in.txt"));
                    }
                }
                """);
        Path recordings = tmp.resolve("rec");
        String flag = SuiteReads.prepare(recordings, Runtime.version().feature());
        Path java = Path.of(System.getProperty("java.home"), "bin", "java");
        Processes.Captured run = Processes.capture(
                new ProcessBuilder(java.toString(), flag, probe.toString())
                        .directory(tmp.toFile())
                        .redirectErrorStream(true),
                Duration.ofMinutes(2));
        assertThat(run.exit()).as(run.output()).isZero();

        SuiteReads.Observed seen = SuiteReads.collect(recordings, tmp);
        assertThat(seen.files()).contains(data.toAbsolutePath().normalize());
        assertThat(seen.network()).isFalse();
        Set<Path> undeclared = DiscoveryRules.undeclared(
                seen.files(), List.of(covered, probe, Path.of(System.getProperty("java.home"))));
        assertThat(undeclared).contains(data.toAbsolutePath().normalize());
        assertThat(undeclared)
                .doesNotContain(covered.resolve("in.txt").toAbsolutePath().normalize());
    }

    /**
     * In the workspace, a golden file a test loads and then rewrites in place is an input, by what it
     * held before the run, a sibling member's as much as the module's own; a file the test writes and
     * then reads back is its own output. Outside it, a file read and then rewritten is a tool's state.
     */
    @Test
    void a_workspace_file_read_before_the_jvm_writes_it_is_an_input_and_one_written_first_is_not(@TempDir Path tmp)
            throws Exception {
        Path ws = Files.createDirectories(tmp.resolve("ws"));
        Path module = Files.createDirectories(ws.resolve("a"));
        Path golden = Files.writeString(module.resolve("golden.txt"), "expected");
        Path sibling =
                Files.writeString(Files.createDirectories(ws.resolve("b")).resolve("fixture.json"), "{}");
        Path registry =
                Files.writeString(Files.createDirectories(tmp.resolve("tool")).resolve("registry.bin"), "1");
        Path probe = Files.writeString(tmp.resolve("Probe.java"), """
                import java.io.*;
                class Probe {
                    public static void main(String[] a) throws Exception {
                        for (String f : new String[] {"golden.txt", "../b/fixture.json", "../../tool/registry.bin"}) {
                            byte[] old;
                            try (InputStream in = new FileInputStream(f)) { old = in.readAllBytes(); }
                            try (OutputStream out = new FileOutputStream(f)) { out.write(old); }
                        }
                        try (OutputStream out = new FileOutputStream("made.txt")) { out.write(1); }
                        try (InputStream in = new FileInputStream("made.txt")) { in.readAllBytes(); }
                    }
                }
                """);
        Path recordings = tmp.resolve("rec");
        String flag = SuiteReads.prepare(recordings, Runtime.version().feature());
        Path java = Path.of(System.getProperty("java.home"), "bin", "java");
        Processes.Captured run = Processes.capture(
                new ProcessBuilder(java.toString(), flag, probe.toString())
                        .directory(module.toFile())
                        .redirectErrorStream(true),
                Duration.ofMinutes(2));
        assertThat(run.exit()).as(run.output()).isZero();

        SuiteReads.Observed seen = SuiteReads.collect(recordings, module, ws, f -> true);
        assertThat(seen.files())
                .contains(
                        golden.toAbsolutePath().normalize(),
                        sibling.toAbsolutePath().normalize());
        assertThat(seen.files())
                .doesNotContain(
                        module.resolve("made.txt").toAbsolutePath().normalize(),
                        registry.toAbsolutePath().normalize());
    }

    /**
     * Outside the workspace a file the run read and then replaced with a temp file it wrote beside it
     * is a tool's state too, as the JDK keeps its font cache ({@code ~/.java/fonts}): the recording
     * names the temp file's write, never the file's. A file beside which the run left a file of its
     * own, or whose temp file it removed without replacing it, is still an input.
     */
    @Test
    void a_file_outside_the_workspace_the_jvm_replaces_through_a_temp_file_is_no_input(@TempDir Path tmp)
            throws Exception {
        Path ws = Files.createDirectories(tmp.resolve("ws"));
        Path module = Files.createDirectories(ws.resolve("a"));
        Path tool = Files.createDirectories(tmp.resolve("tool"));
        Path cache = Files.writeString(tool.resolve("cache.properties"), "old");
        Path settings = Files.writeString(tool.resolve("settings.xml"), "<settings/>");
        Path config =
                Files.writeString(Files.createDirectories(tmp.resolve("conf")).resolve("config.json"), "{}");
        Path probe = Files.writeString(tmp.resolve("Probe.java"), """
                import java.io.*;
                import java.nio.file.*;
                class Probe {
                    public static void main(String[] a) throws Exception {
                        for (String f : new String[] {"cache.properties", "settings.xml", "../conf/config.json"}) {
                            try (InputStream in = new FileInputStream("../../tool/" + f)) { in.readAllBytes(); }
                        }
                        Path tool = Path.of("../../tool");
                        File temp = Files.createTempFile(tool, "cache", null).toFile();
                        try (OutputStream out = new FileOutputStream(temp)) { out.write(2); }
                        Files.move(temp.toPath(), tool.resolve("cache.properties"), StandardCopyOption.REPLACE_EXISTING);
                        try (OutputStream out = new FileOutputStream("../../tool/tool.log")) { out.write(3); }
                        File scratch = Files.createTempFile(Path.of("../../conf"), "config", null).toFile();
                        try (OutputStream out = new FileOutputStream(scratch)) { out.write(4); }
                        Files.delete(scratch.toPath());
                    }
                }
                """);
        Path recordings = tmp.resolve("rec");
        String flag = SuiteReads.prepare(recordings, Runtime.version().feature());
        Path java = Path.of(System.getProperty("java.home"), "bin", "java");
        Processes.Captured run = Processes.capture(
                new ProcessBuilder(java.toString(), flag, probe.toString())
                        .directory(module.toFile())
                        .redirectErrorStream(true),
                Duration.ofMinutes(2));
        assertThat(run.exit()).as(run.output()).isZero();

        SuiteReads.Observed seen = SuiteReads.collect(recordings, module, ws, f -> true);
        assertThat(seen.files())
                .contains(
                        settings.toAbsolutePath().normalize(),
                        config.toAbsolutePath().normalize())
                .doesNotContain(cache.toAbsolutePath().normalize());
    }

    @Test
    void a_workspace_file_is_an_input_when_its_first_read_comes_before_its_first_write(@TempDir Path tmp) {
        Path readFirst = tmp.resolve("read-first");
        Path writtenFirst = tmp.resolve("written-first");
        Path tied = tmp.resolve("tied");
        Path readOnly = tmp.resolve("read-only");
        Path writtenOnly = tmp.resolve("written-only");
        DiscoveryRules.FirstTouches touched = new DiscoveryRules.FirstTouches(tmp);
        touched.read(readFirst, 100);
        touched.wrote(readFirst, 200);
        touched.wrote(writtenFirst, 100);
        touched.read(writtenFirst, 200);
        touched.read(tied, 150);
        touched.wrote(tied, 150);
        touched.read(readOnly, 100);
        touched.wrote(writtenOnly, 100);

        assertThat(touched.inputs())
                .as("a read stamped with its write counts as first: it may have seen the old bytes")
                .containsExactlyInAnyOrder(readFirst, tied, readOnly);
    }

    /**
     * Outside the workspace a file the run read and then wrote is some tool's own state (a daemon
     * registry, a resolver's status file), dropped whatever the order; one it only read is an input.
     */
    @Test
    void a_file_outside_the_workspace_read_then_written_is_no_input(@TempDir Path tmp) {
        Path ws = tmp.resolve("ws");
        Path registry = tmp.resolve("home/.gradle/daemon/registry.bin");
        Path config = tmp.resolve("home/.docker/config.json");
        Path sibling = ws.resolve("b/fixture.json");
        DiscoveryRules.FirstTouches touched = new DiscoveryRules.FirstTouches(ws.resolve("a/.."));
        touched.read(registry, 100);
        touched.wrote(registry, 200);
        touched.read(config, 100);
        touched.read(sibling, 100);
        touched.wrote(sibling, 200);

        assertThat(touched.inputs()).containsExactlyInAnyOrder(config, sibling);
    }

    /**
     * The recordings of several JVMs are read one after another, not in the order their events
     * happened: a write in the recording read first does not hide a read another recorded earlier,
     * and a read back that recording gave first does not make another's own output an input.
     */
    @Test
    void the_order_is_the_events_time_not_the_order_the_recordings_are_read(@TempDir Path tmp) {
        Path fixture = tmp.resolve("fixture.json");
        Path scratch = tmp.resolve("scratch.json");
        DiscoveryRules.FirstTouches touched = new DiscoveryRules.FirstTouches(tmp);
        // The first recording read: this JVM rewrites the fixture, then reads the scratch file back.
        touched.wrote(fixture, 300);
        touched.read(scratch, 400);
        touched.read(fixture, 500);
        // The second: this JVM read the fixture before the first wrote it, and wrote the scratch file first.
        touched.read(fixture, 100);
        touched.wrote(scratch, 50);

        assertThat(touched.inputs()).containsExactly(fixture);
    }

    @Test
    void a_recorded_jvm_names_a_program_whose_path_holds_a_space_whole(@TempDir Path tmp) throws Exception {
        Path java = Path.of(System.getProperty("java.home"), "bin", "java");
        Path bin = Files.createDirectories(tmp.resolve("Program Files").resolve("bin"));
        // A program that exits 0, started by its path: a batch file on Windows, a script elsewhere.
        Path tool = Os.isWindows()
                ? Files.writeString(bin.resolve("tool.cmd"), "@exit /b 0\r\n")
                : Files.writeString(bin.resolve("tool"), "#!/bin/sh\nexit 0\n");
        if (!Os.isWindows()) Files.setPosixFilePermissions(tool, PosixFilePermissions.fromString("rwxr-xr-x"));
        Path probe = Files.writeString(tmp.resolve("Probe.java"), """
                class Probe {
                    public static void main(String[] a) throws Exception {
                        Process p = new ProcessBuilder(a[0], "--flag", a[1])
                                .redirectErrorStream(true)
                                .redirectOutput(ProcessBuilder.Redirect.DISCARD)
                                .start();
                        System.exit(p.waitFor());
                    }
                }
                """);
        Path recordings = tmp.resolve("rec");
        String flag = SuiteReads.prepare(recordings, Runtime.version().feature());
        Processes.Captured run = Processes.capture(
                new ProcessBuilder(
                                java.toString(),
                                flag,
                                probe.toString(),
                                tool.toString(),
                                tmp.resolve("an arg").toString())
                        .directory(tmp.toFile())
                        .redirectErrorStream(true),
                Duration.ofMinutes(2));
        assertThat(run.exit()).as(run.output()).isZero();

        assertThat(SuiteReads.collect(recordings, tmp).commands())
                .as("JFR joins the words with spaces; the program is the words that name its file")
                .contains(tool.toString());
    }

    /** The script an interpreter runs is read by the child, which records nothing: it is a file the run read. */
    @Test
    void a_script_a_program_was_given_is_read(@TempDir Path tmp) throws Exception {
        Path dir = Files.createDirectories(tmp.resolve("my scripts"));
        Path script = Files.writeString(dir.resolve("tool.sh"), "exit 0\n");
        Path other = Files.writeString(dir.resolve("other.sh"), "exit 0\n");
        String[][] starts = {
            {"/bin/sh " + script, null},
            {"sh -e " + script + " " + other, null},
            {"sh tool.sh other.sh", dir.toString()},
            {"python3 ../my scripts/tool.sh", dir.toString()},
        };
        for (String[] start : starts) {
            DiscoveryRules.Recording seen = new DiscoveryRules.Recording(tmp, tmp, f -> true);
            seen.event("jdk.ProcessStart", 1, start);
            assertThat(seen.files()).as(start[0]).containsExactly(script);
        }

        DiscoveryRules.Recording made = new DiscoveryRules.Recording(tmp, tmp, f -> true);
        made.event("jdk.FileWrite", 1, new String[] {script.toString()});
        made.event("jdk.ProcessStart", 2, starts[0]);
        made.event("jdk.ProcessStart", 3, new String[] {"sh -c exit 0", dir.toString()});
        assertThat(made.files()).as("a script the run wrote is its own").isEmpty();
    }

    @Test
    void a_discovered_set_covers_a_run_that_read_nothing_new() {
        Path a = Path.of("/w/a.txt");
        Path b = Path.of("/w/b.txt");
        SuiteReads.Discovered d = SuiteReads.Discovered.NONE.with(Set.of(a), Set.of(), Set.of());
        assertThat(d.covers(Set.of(a), Set.of(), Set.of())).isTrue();
        assertThat(d.covers(Set.of(a, b), Set.of(), Set.of())).isFalse();
        assertThat(d.covers(Set.of(), Set.of("git status"), Set.of())).isFalse();
        assertThat(d.covers(Set.of(), Set.of(), Set.of("repo.example.com"))).isFalse();
    }

    @Test
    void a_host_past_this_one_is_the_network(@TempDir Path tmp) {
        DiscoveryRules.Recording seen = new DiscoveryRules.Recording(tmp, tmp, f -> true);
        seen.event("jdk.SocketWrite", 1, new String[] {"repo.example", "192.0.2.7"});
        seen.event("jdk.SocketRead", 2, new String[] {"localhost", "127.0.0.1"});
        assertThat(seen.hosts()).containsExactly("repo.example");
    }

    /** A JDK whose socket events change what a failing call throws records none of them. */
    @Test
    void the_socket_events_are_recorded_where_they_change_nothing() {
        for (int feature : List.of(0, 17, 21, 22, 25)) {
            for (String event : List.of("jdk.SocketRead", "jdk.SocketWrite")) {
                assertThat(DiscoveryRules.settings(feature))
                        .as(event + " on " + feature)
                        .containsPattern("<event name=\"" + event + "\">\\s*<setting name=\"enabled\">"
                                + (feature >= 22) + "</setting>");
            }
        }
    }

    /** What the host's own name resolves to: a suite calling its own server by it reaches no other host. */
    @Test
    void a_recorded_jvm_that_called_an_address_of_its_own_host_did_not_reach_the_network(@TempDir Path tmp)
            throws Exception {
        String address = nonLoopbackAddress();
        Assumptions.assumeTrue(address != null, "this host has no address but loopback");
        Path probe = Files.writeString(tmp.resolve("Probe.java"), """
                import java.net.*;
                class Probe {
                    public static void main(String[] a) throws Exception {
                        try (ServerSocket server = new ServerSocket(0, 1, InetAddress.getByName(a[0]));
                                Socket client = new Socket(InetAddress.getByName(a[0]), server.getLocalPort());
                                Socket accepted = server.accept()) {
                            client.getOutputStream().write(1);
                            accepted.getInputStream().read();
                            accepted.getOutputStream().write(2);
                            client.getInputStream().read();
                        }
                    }
                }
                """);
        Path recordings = tmp.resolve("rec");
        String flag = SuiteReads.prepare(recordings, Runtime.version().feature());
        Path java = Path.of(System.getProperty("java.home"), "bin", "java");
        Processes.Captured run = Processes.capture(
                new ProcessBuilder(java.toString(), flag, probe.toString(), address)
                        .directory(tmp.toFile())
                        .redirectErrorStream(true),
                Duration.ofMinutes(2));
        assertThat(run.exit()).as(run.output()).isZero();

        Set<String> recorded = new HashSet<>();
        try (Stream<Path> files = Files.list(recordings)) {
            for (Path f : files.filter(p -> p.toString().endsWith(".jfr")).toList()) {
                for (RecordedEvent e : RecordingFile.readAllEvents(f)) {
                    if (e.getEventType().getName().startsWith("jdk.Socket")) recorded.add(e.getString("address"));
                }
            }
        }
        assertThat(recorded).as("the calls were recorded").contains(address);
        SuiteReads.Observed seen = SuiteReads.collect(recordings, tmp);
        assertThat(seen.network()).isFalse();
        assertThat(seen.hosts()).isEmpty();
    }

    /** An address of an interface that is up and not loopback, or null when there is none. */
    private static @Nullable String nonLoopbackAddress() throws Exception {
        for (NetworkInterface nic : Collections.list(NetworkInterface.getNetworkInterfaces())) {
            if (!nic.isUp() || nic.isLoopback()) continue;
            for (InetAddress a : Collections.list(nic.getInetAddresses())) {
                if (a instanceof Inet4Address && !a.isLoopbackAddress() && !a.isLinkLocalAddress())
                    return a.getHostAddress();
            }
        }
        return null;
    }

    /**
     * A directory made outside the workspace half a second before the run is not the run's own. The
     * JDK reports a macOS birth time cut to the second; the directory's modification time, which
     * keeps the file system's precision, says it was born before the run began.
     */
    @Test
    void a_directory_made_just_before_the_run_is_not_taken_for_the_runs_own() {
        long started = 1_794_165_723_818L;
        long made = started - 492;
        FileTime cut = FileTime.from(made / 1_000, TimeUnit.SECONDS);

        assertThat(DiscoveryRules.bornDuringRun(attrs(FileTime.fromMillis(made), FileTime.fromMillis(made)), started))
                .as("a birth time the file system stamped finely")
                .isFalse();
        assertThat(DiscoveryRules.bornDuringRun(attrs(cut, FileTime.fromMillis(made + 3)), started))
                .as("a birth time cut to the second, bounded by the modification")
                .isFalse();
        assertThat(DiscoveryRules.bornDuringRun(attrs(cut, cut), started))
                .as("a file system that stamps whole seconds leaves the birth anywhere in that second")
                .isTrue();
    }

    /** A directory the run made, whose birth time is cut to the second, is still the run's own. */
    @Test
    void a_directory_the_run_made_is_its_own_whatever_its_birth_time_was_cut_to() {
        long started = 1_794_165_723_818L;
        FileTime cut = FileTime.from(started / 1_000, TimeUnit.SECONDS);

        assertThat(DiscoveryRules.bornDuringRun(attrs(cut, FileTime.fromMillis(started + 40)), started))
                .isTrue();
        assertThat(DiscoveryRules.bornDuringRun(attrs(cut, FileTime.fromMillis(started - 60_000)), started))
                .as("a modification older than the birth, a copy keeping its source's time, bounds nothing")
                .isTrue();
    }

    private static BasicFileAttributes attrs(FileTime born, FileTime modified) {
        return new BasicFileAttributes() {
            @Override
            public FileTime lastModifiedTime() {
                return modified;
            }

            @Override
            public FileTime lastAccessTime() {
                return modified;
            }

            @Override
            public FileTime creationTime() {
                return born;
            }

            @Override
            public boolean isRegularFile() {
                return false;
            }

            @Override
            public boolean isDirectory() {
                return true;
            }

            @Override
            public boolean isSymbolicLink() {
                return false;
            }

            @Override
            public boolean isOther() {
                return false;
            }

            @Override
            public long size() {
                return 0;
            }

            @Override
            public Object fileKey() {
                return born;
            }
        };
    }

    /**
     * A recorder that dropped events, or a recording near its size bound, whose oldest chunks may be
     * gone, vouches for nothing: the run's result is not kept.
     */
    @Test
    void a_recording_that_may_have_lost_events_reads_as_incomplete() {
        DiscoveryRules.Recording seen = new DiscoveryRules.Recording(Path.of("/w"), Path.of("/w"), f -> true);
        seen.event("jdk.FileRead", 1, new String[] {"/w/a"});
        assertThat(seen.lost()).isFalse();
        seen.event(DiscoveryRules.DATA_LOSS, 2, new String[] {"4096"});
        assertThat(seen.lost()).isTrue();
        assertThat(DiscoveryRules.settings(Runtime.version().feature()))
                .containsPattern("<event name=\"jdk.DataLoss\">\\s*<setting name=\"enabled\">true</setting>");
        assertThat(SuiteReads.recordingFlag(Path.of("/r"))).contains(",maxsize=2048m");
        assertThat(SuiteReads.mayHaveDropped(SuiteReads.MAX_RECORDING_BYTES - SuiteReads.CHUNK_BYTES))
                .isTrue();
        assertThat(SuiteReads.mayHaveDropped(SuiteReads.MAX_RECORDING_BYTES / 2))
                .isFalse();
    }

    @Test
    void only_a_comma_quotes_a_recording_path() {
        // A quoted space would split the argument on Windows, where the launcher wraps it in quotes again.
        Path spaced = Path.of("/a b/reads.jfc");
        Path comma = Path.of("/a,b/reads.jfc");
        assertThat(SuiteReads.jfrPath(spaced)).isEqualTo(spaced.toString());
        assertThat(SuiteReads.jfrPath(comma)).isEqualTo("\"" + comma + "\"");
    }

    /**
     * The JUnit Platform records its own events (a test plan, every test's execution) whenever a
     * recording runs, custom events being on unless a setting says otherwise: the suites' recording
     * turns them off (guava: one per case, 1.7 million).
     */
    @Test
    void theRecordingLeavesOutTheJUnitPlatformsOwnEvents() {
        for (String event : List.of("org.junit.TestExecution", "org.junit.TestPlan", "org.junit.SkippedTest")) {
            assertThat(DiscoveryRules.settings(Runtime.version().feature()))
                    .as(event)
                    .containsPattern("<event name=\"" + Pattern.quote(event)
                            + "\">\\s*<setting name=\"enabled\">false</setting>");
        }
    }

    /**
     * What a suite was found to read is kept under the module's portable tag with checkout-relative
     * names: another checkout of the project finds it and reads it as its own files.
     */
    @Test
    void another_checkout_of_the_project_finds_the_reads_as_its_own_files(@TempDir Path tmp) throws Exception {
        Path one = checkout(tmp.resolve("one/app"));
        Path two = checkout(tmp.resolve("elsewhere/deeper/two"));
        Path kept = SuiteReads.discoveredFile(one, TestSelection.DEFAULT);
        assertThat(kept).isEqualTo(SuiteReads.discoveredFile(two, TestSelection.DEFAULT));

        SuiteReads.Discovered read = SuiteReads.Discovered.NONE.with(
                Set.of(one.resolve("data/in.txt")),
                Set.of(one.resolve("tools/gen").toString(), "git"),
                Set.of("repo.example"),
                new SuiteEnvReads.Record(Set.of("B", "A"), true, false));
        SuiteReads.save(kept, one, read);

        assertThat(Files.readString(kept))
                .as("no checkout path is kept")
                .contains("file ws:data/in.txt\n")
                .contains("command ws:tools/gen\n")
                .doesNotContain(tmp.toString());
        assertThat(SuiteReads.load(kept, one)).isEqualTo(read);
        SuiteReads.Discovered there = SuiteReads.load(kept, two);
        assertThat(there.files()).containsExactly(two.resolve("data/in.txt"));
        assertThat(there.commands())
                .containsExactlyInAnyOrder(two.resolve("tools/gen").toString(), "git");
        assertThat(there.hosts()).containsExactly("repo.example");
        assertThat(there.env()).isEqualTo(new SuiteEnvReads.Record(Set.of("A", "B"), true, false));
    }

    /** Two homes with their own store and Maven repository spell the same reads alike, each naming its own files. */
    @Test
    void two_homes_keep_reads_and_programs_under_their_roots_alike(@TempDir Path tmp) throws Exception {
        Path module = checkout(tmp.resolve("ws/app"));
        Path one = tmp.resolve("home-1");
        Path two = tmp.resolve("home-2");
        Path keptOne = tmp.resolve("one.txt");
        Path keptTwo = tmp.resolve("two.txt");
        inHome(one, () -> SuiteReads.save(keptOne, module, readsUnder(one)));
        inHome(two, () -> SuiteReads.save(keptTwo, module, readsUnder(two)));

        assertThat(Files.readString(keptOne))
                .contains("file m2:org/acme/a/1.0/a-1.0.pom\n")
                .contains("file state:tmp/unpacked/lib/nio-fs.jar\n")
                .contains("command store:tools/node/bin/node\n")
                .doesNotContain(tmp.toString());
        assertThat(keptTwo).as("the second home's list").hasSameTextualContentAs(keptOne);
        inHome(two, () -> assertThat(SuiteReads.load(keptOne, module)).isEqualTo(readsUnder(two)));
    }

    /** A program whose path holds a space is kept whole and read back as a run observes it. */
    @Test
    void a_program_whose_path_holds_a_space_is_kept_whole(@TempDir Path tmp) throws Exception {
        Path tool = Files.writeString(
                Files.createDirectories(tmp.resolve("Program Files/bin")).resolve("tool"), "#!/bin/sh\n");
        String slashed = tool.toString().replace('\\', '/');
        assertThat(DiscoveryRules.executable(tool + " --flag " + tmp.resolve("an arg")))
                .isEqualTo(tool.toString());
        assertThat(DiscoveryRules.executable(slashed + " --flag")).isEqualTo(tool.toString());
        assertThat(DiscoveryRules.executable("git status --short")).isEqualTo("git");

        Path module = Files.createDirectories(tmp.resolve("module"));
        Path kept = tmp.resolve("kept.txt");
        SuiteReads.save(kept, module, SuiteReads.Discovered.NONE.with(Set.of(), Set.of(tool.toString()), Set.of()));
        assertThat(Files.readString(kept))
                .as("kept with forward slashes on every host")
                .contains("command " + slashed + "\n");
        assertThat(SuiteReads.load(kept, module).commands()).containsExactly(tool.toString());
    }

    /** Unknown is not "none": a kept list that cannot be read keeps the suite from replaying. */
    @Test
    void a_kept_list_that_cannot_be_read_is_a_suite_that_reads_everything(@TempDir Path tmp) throws Exception {
        assertThat(SuiteReads.load(tmp.resolve("absent"), tmp)).isEqualTo(SuiteReads.Discovered.NONE);

        Path torn = Files.write(tmp.resolve("torn"), new byte[] {'f', 'i', 'l', 'e', ' ', (byte) 0xC3, (byte) 0x28});
        SuiteReads.Discovered unknown = SuiteReads.load(torn, tmp);
        assertThat(unknown.network()).isTrue();
        assertThat(unknown.env().listed()).isTrue();
        assertThat(unknown.env().whole()).isTrue();
    }

    /** What a suite read and started under {@code home}'s own roots. */
    private static SuiteReads.Discovered readsUnder(Path home) {
        return SuiteReads.Discovered.NONE.with(
                Set.of(home.resolve("m2/org/acme/a/1.0/a-1.0.pom"), home.resolve("state/tmp/unpacked/lib/nio-fs.jar")),
                Set.of(home.resolve("store/tools/node/bin/node").toString()),
                Set.of());
    }

    /** {@code body} with every jk root and the Maven repository under {@code home}. */
    private static void inHome(Path home, Runnable body) {
        List<String> keys = List.of(
                "jk.env.JK_HOME", "jk.env.JK_STORE_DIR", "jk.env.JK_CACHE_DIR", "jk.env.JK_STATE_DIR", "jk.m2.local");
        List<Path> roots =
                List.of(home, home.resolve("store"), home.resolve("cache"), home.resolve("state"), home.resolve("m2"));
        String[] was = new String[keys.size()];
        for (int i = 0; i < was.length; i++) {
            was[i] = System.getProperty(keys.get(i));
            System.setProperty(keys.get(i), roots.get(i).toString());
        }
        try {
            body.run();
        } finally {
            for (int i = 0; i < was.length; i++) {
                if (was[i] == null) System.clearProperty(keys.get(i));
                else System.setProperty(keys.get(i), Objects.requireNonNull(was[i]));
            }
        }
    }

    /** A checkout of one project: two clones of one commit carry one project id. */
    private static Path checkout(Path dir) throws Exception {
        Files.createDirectories(dir);
        Files.writeString(dir.resolve("jk.toml"), """
                id = "portable-reads-1"
                name = "portable-reads"
                version = "1.0.0"

                [java]
                group = "com.example"
                """);
        return dir.toRealPath();
    }
}
