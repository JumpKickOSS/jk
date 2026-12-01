// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.SessionExpiry;
import cc.jumpkick.engine.journal.SessionJournal;
import cc.jumpkick.engine.sessions.EpisodeInference;
import cc.jumpkick.engine.sessions.SessionLog;
import cc.jumpkick.host.OwnerOnlyFiles;
import cc.jumpkick.testing.ShortTempDirs;
import cc.jumpkick.wire.EngineHandshake;
import cc.jumpkick.wire.EnginePaths;
import cc.jumpkick.wire.EngineTransport;
import cc.jumpkick.wire.protocol.EngineProtocol;
import cc.jumpkick.wire.protocol.ProtoLifecycle;
import java.io.BufferedReader;
import java.io.BufferedWriter;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStreamWriter;
import java.io.UncheckedIOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.StandardProtocolFamily;
import java.net.UnixDomainSocketAddress;
import java.nio.channels.Channels;
import java.nio.channels.FileChannel;
import java.nio.channels.FileLock;
import java.nio.channels.ServerSocketChannel;
import java.nio.channels.SocketChannel;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.nio.file.attribute.PosixFilePermissions;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.Consumer;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.extension.RegisterExtension;

/**
 * The election rules, without an engine: startup mutex, the same-version/same-build incumbent
 * probe, the generation claim, the endpoint pointer and its retirement.
 *
 * <p>These bind a Unix-domain socket in a temp directory and immediately release it — file and
 * lock bookkeeping, no accept loop, no threads of the engine's — so they belong in the fast tier
 * rather than behind {@code @Tag("integration")}.
 */
class EngineElectionTest {

    private static final String VERSION = "9.9.9-test";

    @RegisterExtension
    final ShortTempDirs tempDirs = new ShortTempDirs("jke-");

    private final List<AutoCloseable> openables = new ArrayList<>();

    private <T extends AutoCloseable> T closeLater(T c) {
        openables.add(c);
        return c;
    }

    @AfterEach
    void cleanup() {
        for (AutoCloseable c : openables) {
            try {
                c.close();
            } catch (Exception ignored) {
                // best-effort
            }
        }
    }

    private EngineElection election(EnginePaths.Paths p, String buildId, long pid) {
        return new EngineElection(p, VERSION, buildId, pid, s -> {});
    }

    private EngineElection election(EnginePaths.Paths p, String buildId, long pid, Consumer<String> log) {
        return new EngineElection(p, VERSION, buildId, pid, log);
    }

    /**
     * A live engine that answers one {@code hello} and nothing else: it holds a generation's lock
     * and socket the way a serving engine does, so the election under test sees a real incumbent
     * without an {@link EngineServer} behind it.
     */
    private final class FakeIncumbent implements AutoCloseable {
        private final ServerSocketChannel listener;
        private final FileChannel lockChannel;
        private final FileLock lock;
        private final Thread thread;
        private final @Nullable String token;

        FakeIncumbent(EnginePaths.Paths paths, int generation, String version, String buildId) throws IOException {
            this(paths, generation, version, buildId, false);
        }

        FakeIncumbent(EnginePaths.Paths paths, int generation, String version, String buildId, boolean draining)
                throws IOException {
            EnginePaths.Paths gen = EnginePaths.generation(paths, generation);
            Files.createDirectories(gen.dir());
            // A long temp root (a private home) puts the socket behind the short link an engine
            // makes before it binds (EngineElection.win); the stand-in makes it too.
            EnginePaths.reachableSocketDir(paths.dir());
            this.lockChannel = FileChannel.open(gen.lock(), StandardOpenOption.CREATE, StandardOpenOption.WRITE);
            this.lock = lockChannel.tryLock();
            // Mirror EngineElection.win's transport choice so helloProbe can reach us on Windows
            // (loopback TCP + token) as well as on the Unix-domain path.
            if (EngineTransport.useLoopbackTcp()) {
                this.listener = ServerSocketChannel.open();
                this.listener.bind(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0));
                int port = ((InetSocketAddress) this.listener.getLocalAddress()).getPort();
                this.token = EngineTransport.newToken();
                OwnerOnlyFiles.write(requireNonNull(gen.token().getParent()), gen.token(), token);
                Files.writeString(gen.socket(), Integer.toString(port));
            } else {
                this.token = null;
                this.listener = ServerSocketChannel.open(StandardProtocolFamily.UNIX);
                this.listener.bind(UnixDomainSocketAddress.of(gen.socket()));
            }
            Files.writeString(gen.pid(), "424242\n1\n", StandardCharsets.UTF_8);
            EnginePaths.writeEndpoint(paths, gen.socket());
            this.thread = new Thread(
                    () -> {
                        while (listener.isOpen()) {
                            try (SocketChannel ch = listener.accept()) {
                                BufferedReader r = new BufferedReader(
                                        new InputStreamReader(Channels.newInputStream(ch), StandardCharsets.UTF_8));
                                BufferedWriter w = new BufferedWriter(
                                        new OutputStreamWriter(Channels.newOutputStream(ch), StandardCharsets.UTF_8));
                                // TCP clients run the handshake before hello; UDS clients do not.
                                if (token != null) {
                                    EngineHandshake.Challenge challenge =
                                            EngineHandshake.challenge(token, r.readLine());
                                    if (challenge == null) continue;
                                    w.write(challenge.ack());
                                    w.write('\n');
                                    w.flush();
                                    if (!challenge.accepts(r.readLine())) continue;
                                }
                                if (r.readLine() == null) continue;
                                w.write(ProtoLifecycle.helloAck(version, 424242L, 1L, draining, buildId));
                                w.write('\n');
                                w.flush();
                            } catch (IOException e) {
                                return; // listener closed
                            }
                        }
                    },
                    "fake-incumbent");
            this.thread.setDaemon(true);
            this.thread.start();
        }

        /** Drop the generation lock but keep serving, as an engine whose lock file was unlinked does. */
        void releaseLock() throws IOException {
            if (lock != null && lock.isValid()) lock.release();
        }

        @Override
        public void close() throws IOException {
            listener.close();
            if (lock != null && lock.isValid()) lock.release();
            lockChannel.close();
        }
    }

    @Test
    void winning_claims_the_first_generation_and_points_the_endpoint_at_it() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection e = election(p, "aaaa", 4242);

        EngineElection.Won won = requireNonNull(e.win());
        closeLater(won.listener());
        EnginePaths.Paths gen1 = EnginePaths.generation(p, 1);
        assertThat(won.active().socket()).isEqualTo(gen1.socket());
        assertThat(won.displaced()).as("nothing was live before us").isNull();
        assertThat(gen1.socket()).exists();
        String pidFile = Files.readString(gen1.pid());
        assertThat(pidFile).as("the pid file holds the pid and nothing else").isEqualTo("4242\n");
        assertThat(Long.parseLong(pidFile.strip())).isEqualTo(4242L);
        assertThat(Files.readString(EnginePaths.endpoint(p)).trim())
                .isEqualTo(gen1.socket().getFileName().toString());
        assertThat(e.endpointNamesThisEngine()).isTrue();
        assertThat(e.state()).isEqualTo(EngineState.PRIMARY);
    }

    @Test
    void the_startup_mutex_refuses_a_spawn_that_arrives_mid_election() throws Exception {
        Path state = tempDirs.create();
        EnginePaths.Paths p = EnginePaths.resolve(state);
        Files.createDirectories(p.dir());
        // Stand in for another spawn that is between probe and endpoint write.
        FileChannel held = closeLater(FileChannel.open(p.lock(), StandardOpenOption.CREATE, StandardOpenOption.WRITE));
        assertThat(held.tryLock()).isNotNull();

        List<String> log = new ArrayList<>();
        assertThat(election(p, "aaaa", 4242, log::add).win()).isNull();
        assertThat(EnginePaths.endpoint(p))
                .as("a loser touches nothing but the lock file")
                .doesNotExist();
        // Losing is success-by-proxy, but a silent exit-0 reads as a crash in the engine log — and
        // an unreachable winner then blocks every spawn with nothing anywhere saying why.
        assertThat(log).anyMatch(l -> l.contains("mid-startup"));
    }

    @Test
    void an_incumbent_of_the_same_version_and_build_wins_and_the_newcomer_loses_quietly() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        closeLater(new FakeIncumbent(p, 1, VERSION, "aaaa"));

        List<String> log = new ArrayList<>();
        assertThat(election(p, "aaaa", 4242, log::add).win())
                .as("a redundant spawn-race participant")
                .isNull();
        assertThat(Files.readString(EnginePaths.endpoint(p)).trim())
                .as("the incumbent still owns the endpoint")
                .isEqualTo(EnginePaths.generation(p, 1).socket().getFileName().toString());
        assertThat(log)
                .as("the loser names the winner it yielded to")
                .anyMatch(l -> l.contains("already serves") && l.contains("pid"));
    }

    /**
     * A rebuilt -SNAPSHOT engine is the same version string with different content. Treating that
     * as "already serving" is how a stale dev engine kept serving old code, so a differing buildId
     * must take over — into the next free generation, since the incumbent still holds gen 1.
     */
    @Test
    void a_different_build_id_takes_over_into_the_next_generation() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        closeLater(new FakeIncumbent(p, 1, VERSION, "aaaa"));

        EngineElection.Won won = requireNonNull(election(p, "bbbb", 4242).win());

        assertThat(won).isNotNull();
        closeLater(won.listener());
        assertThat(won.active().socket()).isEqualTo(EnginePaths.generation(p, 2).socket());
        assertThat(won.displaced())
                .as("the predecessor to ask to yield")
                .isEqualTo(EnginePaths.generation(p, 1).socket());
        assertThat(Files.readString(EnginePaths.endpoint(p)).trim())
                .as("takeover repoints the endpoint")
                .isEqualTo(EnginePaths.generation(p, 2).socket().getFileName().toString());
    }

    /**
     * A draining engine keeps answering its socket but serves no new job, so an identical version
     * and build does not make the newcomer redundant: it takes over, or every job client that met
     * the draining engine would spawn a loser and wait on an engine that refuses it.
     */
    @Test
    void a_draining_incumbent_of_the_same_build_is_succeeded() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        closeLater(new FakeIncumbent(p, 1, VERSION, "aaaa", true));

        EngineElection.Won won = requireNonNull(election(p, "aaaa", 4242).win());

        closeLater(won.listener());
        assertThat(won.active().socket()).isEqualTo(EnginePaths.generation(p, 2).socket());
        assertThat(won.displaced()).isEqualTo(EnginePaths.generation(p, 1).socket());
        assertThat(Files.readString(EnginePaths.endpoint(p)).trim())
                .isEqualTo(EnginePaths.generation(p, 2).socket().getFileName().toString());
    }

    @Test
    void a_crashed_generations_leftover_socket_file_is_reclaimed_not_a_bind_failure() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EnginePaths.Paths gen1 = EnginePaths.generation(p, 1);
        Files.createDirectories(gen1.dir());
        EnginePaths.reachableSocketDir(p.dir());
        // A killed engine leaves its socket and token behind; its lock, though, is free.
        Files.writeString(gen1.socket(), "stale");
        Files.writeString(gen1.token(), "stale");

        EngineElection.Won won = requireNonNull(election(p, "aaaa", 4242).win());

        assertThat(won).isNotNull();
        closeLater(won.listener());
        assertThat(won.active().socket()).isEqualTo(gen1.socket());
        assertThat(won.listener().isOpen()).isTrue();
    }

    @Test
    void an_endpoint_naming_another_generation_reads_as_displaced() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection e = election(p, "aaaa", 4242);
        closeLater(requireNonNull(e.win()).listener());

        Files.writeString(EnginePaths.endpoint(p), p.key() + ".gen999.sock");

        assertThat(e.state()).isEqualTo(EngineState.DISPLACED);
        assertThat(e.endpointNamesThisEngine()).isFalse();
    }

    /** The filename alone is not identity: a recreated state dir reuses the generation name. */
    @Test
    void a_pid_file_naming_another_process_reads_as_displaced() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection e = election(p, "aaaa", 4242);
        EngineElection.Won won = requireNonNull(e.win());
        closeLater(won.listener());

        Files.writeString(won.active().pid(), "1\n");

        assertThat(e.state()).isEqualTo(EngineState.DISPLACED);
    }

    @Test
    void a_missing_endpoint_is_orphaned_not_displaced() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection e = election(p, "aaaa", 4242);
        closeLater(requireNonNull(e.win()).listener());

        Files.delete(EnginePaths.endpoint(p));

        assertThat(e.state())
                .as("nobody else claimed the name — this engine is orphaned, not displaced")
                .isEqualTo(EngineState.ORPHANED);
    }

    @Test
    void retiring_drops_this_generations_files_and_the_endpoint_it_owns() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection e = election(p, "aaaa", 4242);
        EngineElection.Won won = requireNonNull(e.win());
        won.listener().close();

        e.retire();

        assertThat(won.active().socket()).doesNotExist();
        assertThat(won.active().pid()).doesNotExist();
        assertThat(EnginePaths.endpoint(p)).doesNotExist();
        assertThat(won.active().lock())
                .as("lock files stay: deleting one after release lets two engines own a generation")
                .exists();
    }

    /**
     * A predecessor retiring while its successor claims the generation it just released: the
     * successor's lock is on the very file, so that file must survive the predecessor's exit, or
     * a third engine locks a fresh file at the same path and both own the generation.
     */
    @Test
    void a_generation_claimed_as_its_predecessor_retires_stays_owned() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection predecessor = election(p, "zzzz", 1);
        EngineElection.Won old = requireNonNull(predecessor.win());
        old.listener().close();

        EngineElection successor = election(p, "aaaa", 2);
        AtomicReference<EngineElection.Won> claimed = new AtomicReference<>();
        EngineElection.afterGenerationReleased = () -> {
            try {
                claimed.set(requireNonNull(successor.win(), "the successor wins the released generation"));
            } catch (IOException e) {
                throw new UncheckedIOException(e);
            }
        };
        try {
            predecessor.retire();
        } finally {
            EngineElection.afterGenerationReleased = null;
        }
        EngineElection.Won mine = requireNonNull(claimed.get());
        closeLater(mine.listener());
        assertThat(mine.active().socket())
                .isEqualTo(EnginePaths.generation(p, 1).socket());

        // Nothing accepts on the successor's listener, so the third engine's hello probe of
        // generation 1 can only time out; how long it waits is not what is under test.
        long byeMs = EngineElection.handoverByeMs;
        EngineElection.handoverByeMs = 50;
        EngineElection.Won third;
        try {
            third = requireNonNull(election(p, "bbbb", 3).win());
        } finally {
            EngineElection.handoverByeMs = byeMs;
        }
        closeLater(third.listener());
        assertThat(third.active().socket())
                .as("generation 1 is still held by the successor")
                .isEqualTo(EnginePaths.generation(p, 2).socket());
        assertThat(mine.active().socket())
                .as("the successor's socket is not reclaimed as stale")
                .exists();
    }

    /** A lame duck leaves a socket a successor rebound under its name. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void retiring_leaves_a_socket_a_successor_rebound_alone() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection e = election(p, "aaaa", 4242);
        EngineElection.Won won = requireNonNull(e.win());
        won.listener().close();
        Path socket = won.active().socket();
        Files.delete(socket);
        ServerSocketChannel successor = closeLater(ServerSocketChannel.open(StandardProtocolFamily.UNIX));
        successor.bind(UnixDomainSocketAddress.of(socket));
        Files.writeString(won.active().pid(), "4343\n");

        e.retire();

        assertThat(socket).as("the successor's socket").exists();
        assertThat(Files.readString(won.active().pid()).trim()).isEqualTo("4343");
        assertThat(EnginePaths.endpoint(p))
                .as("the endpoint names the successor's socket by the same name; only the pid file can tell")
                .exists();
    }

    /**
     * An engine still serves on generation 1 though its lock is free: an older jk unlinked the lock
     * file under it. The next election must not reclaim that live socket as stale.
     */
    @Test
    void a_generation_whose_socket_answers_is_skipped_even_when_its_lock_is_free() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        FakeIncumbent live = closeLater(new FakeIncumbent(p, 1, VERSION, "zzzz"));
        live.releaseLock();
        Path gen1 = EnginePaths.generation(p, 1).socket();

        List<String> log = new ArrayList<>();
        EngineElection.Won won =
                requireNonNull(election(p, "aaaa", 4242, log::add).win());
        closeLater(won.listener());

        assertThat(won.active().socket()).isEqualTo(EnginePaths.generation(p, 2).socket());
        assertThat(EngineElection.helloProbe(gen1, VERSION))
                .as("the live engine on generation 1 still answers")
                .isNotNull();
        assertThat(log).anyMatch(l -> l.contains("skipped generation 1"));
    }

    /** A lame duck must not un-point an endpoint its successor now owns. */
    @Test
    void retiring_leaves_a_successors_endpoint_alone() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection e = election(p, "aaaa", 4242);
        EngineElection.Won won = requireNonNull(e.win());
        won.listener().close();
        Files.writeString(EnginePaths.endpoint(p), p.key() + ".gen7.sock");

        e.retire();

        assertThat(won.active().socket()).doesNotExist();
        assertThat(Files.readString(EnginePaths.endpoint(p)).trim()).isEqualTo(p.key() + ".gen7.sock");
    }

    /**
     * A drained predecessor exits after its successor bound HTTP and wrote the URL file every
     * generation shares: the file is the successor's, and only the successor's exit removes it.
     */
    @Test
    void a_predecessor_retiring_after_its_successor_served_leaves_the_successors_url_file() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EngineElection predecessor = election(p, "zzzz", 1);
        requireNonNull(predecessor.win()).listener().close();
        Files.writeString(p.http(), "http://127.0.0.1:8910/");

        EngineElection successor = election(p, "aaaa", 2);
        EngineElection.Won next = requireNonNull(successor.win());
        next.listener().close();
        Files.writeString(p.http(), "http://127.0.0.1:8911/");

        predecessor.retire();

        assertThat(Files.readString(p.http())).isEqualTo("http://127.0.0.1:8911/");
        assertThat(successor.endpointNamesThisEngine()).isTrue();

        successor.retire();

        assertThat(p.http())
                .as("the engine the endpoint names takes its URL file with it")
                .doesNotExist();
        assertThat(EnginePaths.endpoint(p)).doesNotExist();
    }

    /**
     * An engine retiring while another holds the startup mutex leaves the endpoint and the URL
     * file alone: the other engine is between its probe and its endpoint write, and un-pointing
     * now could delete the pointer it is about to write.
     */
    @Test
    void retiring_while_another_engine_starts_leaves_the_endpoint_to_it() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        List<String> log = new ArrayList<>();
        EngineElection e = election(p, "aaaa", 4242, log::add);
        EngineElection.Won won = requireNonNull(e.win());
        won.listener().close();
        Files.writeString(p.http(), "http://127.0.0.1:8910/");
        FileChannel held = closeLater(FileChannel.open(p.lock(), StandardOpenOption.WRITE));
        assertThat(held.tryLock()).isNotNull();

        e.retire();

        assertThat(won.active().socket()).doesNotExist();
        assertThat(Files.readString(EnginePaths.endpoint(p)).trim())
                .isEqualTo(won.active().socket().getFileName().toString());
        assertThat(p.http()).exists();
        assertThat(log).anyMatch(l -> l.contains("another engine is starting"));
    }

    /**
     * The Unix socket carries no token: whoever can reach the file can drive the engine. A
     * user-private-group host ({@code umask 002}) would otherwise leave the engine directory
     * group-writable, so the election sets the modes itself rather than trusting the umask.
     */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void winning_leaves_the_engine_dir_and_socket_owner_only_whatever_the_umask() throws Exception {
        Path state = tempDirs.create();
        Files.setPosixFilePermissions(state, PosixFilePermissions.fromString("rwxrwxr-x"));
        EnginePaths.Paths p = EnginePaths.resolve(state);

        EngineElection.Won won = requireNonNull(election(p, "aaaa", 4242).win());

        assertThat(won).isNotNull();
        closeLater(won.listener());
        assertThat(Files.getPosixFilePermissions(p.dir())).isEqualTo(PosixFilePermissions.fromString("rwx------"));
        assertThat(Files.getPosixFilePermissions(won.active().socket()))
                .isEqualTo(PosixFilePermissions.fromString("rw-------"));
    }

    /** A directory a previous engine left loose is tightened, not merely reused. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void winning_tightens_a_pre_existing_loose_engine_dir() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        Files.createDirectories(p.dir());
        Files.setPosixFilePermissions(p.dir(), PosixFilePermissions.fromString("rwxr-xr-x"));

        EngineElection.Won won = requireNonNull(election(p, "aaaa", 4242).win());

        assertThat(won).isNotNull();
        closeLater(won.listener());
        assertThat(Files.getPosixFilePermissions(p.dir())).isEqualTo(PosixFilePermissions.fromString("rwx------"));
    }
    /** A predecessor socket that accepts and runs {@code answer} on each connection's first line. */
    private Path fakePredecessor(Path dir, Function<String, @Nullable String> answer) throws IOException {
        Path socket = dir.resolve("pred.sock");
        ServerSocketChannel listener = closeLater(ServerSocketChannel.open(StandardProtocolFamily.UNIX));
        listener.bind(UnixDomainSocketAddress.of(socket));
        List<SocketChannel> accepted = Collections.synchronizedList(new ArrayList<>());
        closeLater(() -> {
            synchronized (accepted) {
                for (SocketChannel ch : accepted) ch.close();
            }
        });
        Thread t = new Thread(
                () -> {
                    while (listener.isOpen()) {
                        try {
                            SocketChannel ch = listener.accept();
                            accepted.add(ch);
                            BufferedReader r = new BufferedReader(
                                    new InputStreamReader(Channels.newInputStream(ch), StandardCharsets.UTF_8));
                            String reply = answer.apply(r.readLine());
                            if (reply == null) continue; // silent: the connection stays open, unanswered
                            BufferedWriter w = new BufferedWriter(
                                    new OutputStreamWriter(Channels.newOutputStream(ch), StandardCharsets.UTF_8));
                            w.write(reply);
                            w.write('\n');
                            w.flush();
                        } catch (IOException e) {
                            return; // listener closed
                        }
                    }
                },
                "fake-predecessor");
        t.setDaemon(true);
        t.start();
        return socket;
    }

    /** A successor adopts once the predecessor has said it stopped writing sessions. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void a_predecessor_that_stops_writing_sessions_says_so() throws Exception {
        Path dir = tempDirs.create();
        EnginePaths.Paths p = EnginePaths.resolve(dir);
        EngineElection e = election(p, "aaaa", 4242);
        closeLater(requireNonNull(e.win()).listener());
        List<String> asked = new ArrayList<>();
        Path predecessor = fakePredecessor(dir, line -> {
            asked.add(EngineProtocol.typeOf(line));
            return ProtoLifecycle.sessionsStopped(77);
        });

        assertThat(e.stopPredecessorSessions(predecessor)).isTrue();
        assertThat(asked).containsExactly(EngineProtocol.STOP_SESSIONS);
    }

    /**
     * A predecessor that never answers, dead or wedged, is treated as stopped once the deadline
     * passes: the successor's adoption goes ahead rather than waiting on it.
     */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void a_predecessor_that_never_answers_does_not_hold_adoption_past_the_deadline() throws Exception {
        Path dir = tempDirs.create();
        EnginePaths.Paths p = EnginePaths.resolve(dir);
        List<String> log = new ArrayList<>();
        EngineElection e = election(p, "aaaa", 4242, log::add);
        closeLater(requireNonNull(e.win()).listener());
        Path predecessor = fakePredecessor(dir, line -> null);
        SessionJournal journal = new SessionJournal(dir.resolve("sessions"));
        new SessionLog(
                        journal,
                        () -> 1_000L,
                        EpisodeInference.DEFAULT_IDLE_GAP_MILLIS,
                        SessionExpiry.DEFAULT.toMillis())
                .open("mcp", "client", "client 3f9a", "/ws/app");
        SessionLog successor = new SessionLog(
                journal, () -> 2_000L, EpisodeInference.DEFAULT_IDLE_GAP_MILLIS, SessionExpiry.DEFAULT.toMillis());
        successor.adoptAfter(() -> e.stopPredecessorSessions(predecessor));
        long stoppedMs = EngineElection.sessionsStoppedMs;
        EngineElection.sessionsStoppedMs = 200;
        try {
            long start = System.nanoTime();
            assertThat(successor.adopt()).isEqualTo(1);
            assertThat(Duration.ofNanos(System.nanoTime() - start)).isLessThan(Duration.ofSeconds(5));
        } finally {
            EngineElection.sessionsStoppedMs = stoppedMs;
        }
        assertThat(log).anyMatch(l -> l.contains("did not confirm it stopped writing sessions"));
    }

    /** An election that fails after claiming a generation leaves no lock held and no file behind. */
    @Test
    void a_win_that_fails_part_way_releases_what_it_claimed() throws Exception {
        EnginePaths.Paths p = EnginePaths.resolve(tempDirs.create());
        EnginePaths.Paths gen1 = EnginePaths.generation(p, 1);
        // A non-empty directory where generation 1's socket goes: the stale-file delete fails.
        Files.createDirectories(gen1.socket());
        Files.writeString(gen1.socket().resolve("held"), "x");

        EngineElection failed = election(p, "aaaa", 4242);
        try {
            failed.win();
            throw new AssertionError("the win should have failed");
        } catch (IOException expected) {
            // The stale socket could not be deleted.
        }
        assertThat(gen1.pid()).doesNotExist();
        assertThat(EnginePaths.endpoint(p)).doesNotExist();

        Files.delete(gen1.socket().resolve("held"));
        Files.delete(gen1.socket());
        EngineElection.Won won =
                requireNonNull(election(p, "aaaa", 4343).win(), "the startup mutex and generation 1 are free again");
        closeLater(won.listener());
        assertThat(won.active().socket()).isEqualTo(gen1.socket());
    }
}
