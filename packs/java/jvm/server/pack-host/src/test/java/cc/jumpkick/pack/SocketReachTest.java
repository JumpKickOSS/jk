// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.jdk.SupportedJdk;
import cc.jumpkick.orchestrator.DiscoveryRules;
import cc.jumpkick.test.SuiteReads;
import cc.jumpkick.testrunner.TestRunner;
import cc.jumpkick.testrunner.env.SocketPeers;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.channels.ServerSocketChannel;
import java.nio.channels.SocketChannel;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import java.util.concurrent.TimeUnit;
import java.util.jar.Attributes;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import java.util.stream.Stream;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.io.TempDir;

/**
 * What jk starts a test JVM with to learn which machines its tests reach changes nothing the tests
 * see: a program that uses sockets in every state prints the same with those flags as without, on
 * each JDK release installed beside this one. And the machines it reached are known.
 */
class SocketReachTest {

    /** Prints what each call on a socket gave: its result, or the exception's class and message. */
    private static final String PROGRAM = """
            import java.net.*;
            import java.nio.ByteBuffer;
            import java.nio.channels.*;

            class Calls {
                interface Call { Object run() throws Exception; }

                static void say(String name, Call call) {
                    Object got;
                    try {
                        got = call.run();
                    } catch (Throwable e) {
                        got = e.getClass().getName() + ": " + e.getMessage();
                    }
                    System.out.println(name + " = " + got);
                }

                static void later(AutoCloseable c) {
                    new Thread(() -> {
                        try {
                            Thread.sleep(300);
                            c.close();
                        } catch (Exception e) {
                            throw new IllegalStateException(e);
                        }
                    }).start();
                }

                static ByteBuffer some() {
                    return ByteBuffer.allocate(8);
                }

                public static void main(String[] args) throws Exception {
                    say("read, not connected", () -> SocketChannel.open().read(some()));
                    say("write, not connected", () -> SocketChannel.open().write(some()));
                    say("gathering write, not connected",
                            () -> SocketChannel.open().write(new ByteBuffer[] {some()}));
                    InetAddress here = InetAddress.getLoopbackAddress();
                    try (ServerSocketChannel server = ServerSocketChannel.open()) {
                        server.bind(new InetSocketAddress(here, 0));
                        int port = server.socket().getLocalPort();
                        say("echo", () -> {
                            SocketChannel c = SocketChannel.open(server.getLocalAddress());
                            SocketChannel s = server.accept();
                            return c.write(some()) + s.read(some());
                        });
                        say("read, closed meanwhile", () -> {
                            SocketChannel c = SocketChannel.open(server.getLocalAddress());
                            later(c);
                            return c.read(some());
                        });
                        say("read, interrupted", () -> {
                            SocketChannel c = SocketChannel.open(server.getLocalAddress());
                            Thread.currentThread().interrupt();
                            try {
                                return c.read(some());
                            } finally {
                                Thread.interrupted();
                            }
                        });
                        say("stream, closed", () -> {
                            Socket c = new Socket(here, port);
                            var in = c.getInputStream();
                            c.close();
                            return in.read();
                        });
                        say("stream, closed meanwhile", () -> {
                            Socket c = new Socket(here, port);
                            later(c);
                            return c.getInputStream().read();
                        });
                    }
                    try (ServerSocket server = new ServerSocket(0, 5, here)) {
                        int port = server.getLocalPort();
                        say("stream echo", () -> {
                            Socket c = new Socket(here, port);
                            Socket s = server.accept();
                            c.getOutputStream().write(7);
                            return s.getInputStream().read();
                        });
                        server.setSoTimeout(50);
                        say("accept, nobody", () -> {
                            server.accept();
                            return server.accept();
                        });
                        server.close();
                        say("refused", () -> new Socket(here, port));
                        say("channel refused", () -> SocketChannel.open(new InetSocketAddress(here, port)));
                    }
                    try (ServerSocket proxy = new ServerSocket(0, 5, here)) {
                        later(proxy);
                        say("proxied", () -> {
                            var there = new InetSocketAddress(here, proxy.getLocalPort());
                            Socket c = new Socket(new Proxy(Proxy.Type.SOCKS, there));
                            try {
                                c.connect(InetSocketAddress.createUnresolved("repo.example", 80), 5000);
                                return "connected";
                            } catch (java.io.IOException proxyGone) {
                                return "an IOException"; // its words are the network's
                            }
                        });
                    }
                    // Addresses of no machine (RFC 5737); whether they time out or are refused at
                    // once is the network's to say, so neither is printed.
                    try (SocketChannel c = SocketChannel.open()) {
                        c.configureBlocking(false);
                        c.connect(new InetSocketAddress(
                                InetAddress.getByAddress("repo.example", new byte[] {(byte) 192, 0, 2, 7}), 80));
                    } catch (java.io.IOException unreachable) {
                    }
                    try (Socket c = new Socket()) {
                        c.connect(new InetSocketAddress("192.0.2.8", 80), 50);
                    } catch (java.io.IOException unreachable) {
                    }
                }
            }
            """;

    @Test
    @Timeout(600)
    void the_flags_change_no_socket_call_on_any_installed_jdk(@TempDir Path tmp) throws Exception {
        Path runner = runnerJar(tmp);
        Path program = Files.writeString(tmp.resolve("Calls.java"), PROGRAM);
        for (Map.Entry<Integer, Path> jdk : installed().entrySet()) {
            int feature = jdk.getKey();
            Path dir = Files.createDirectories(tmp.resolve("jdk-" + feature));
            assertUnchanged(jdk.getValue(), feature, dir, runner, program);
        }
    }

    /** A JDK whose release cannot be read is given the probe, whatever it is. */
    @Test
    @Timeout(120)
    void the_probe_changes_no_socket_call_on_this_jdk_either(@TempDir Path tmp) throws Exception {
        Path program = Files.writeString(tmp.resolve("Calls.java"), PROGRAM);
        assertUnchanged(Path.of(System.getProperty("java.home")), 0, tmp, runnerJar(tmp), program);
    }

    /** An agent of the suite's own, started ahead of jk's, that opens every kind of socket. */
    public static final class Early {
        public static void premain(String args) throws IOException {
            SocketChannel.open().close();
            try (ServerSocketChannel channel = ServerSocketChannel.open();
                    ServerSocket server = new ServerSocket(0, 1, InetAddress.getLoopbackAddress());
                    Socket client = new Socket(server.getInetAddress(), server.getLocalPort())) {
                if (!client.isConnected() || !channel.isOpen()) throw new IOException("no socket");
            }
        }
    }

    @Test
    @Timeout(120)
    void sockets_an_earlier_agent_opened_do_not_hide_the_later_ones(@TempDir Path tmp) throws Exception {
        Path early = tmp.resolve("early.jar");
        Manifest manifest = new Manifest();
        manifest.getMainAttributes().put(Attributes.Name.MANIFEST_VERSION, "1.0");
        manifest.getMainAttributes().putValue("Premain-Class", Early.class.getName());
        String entry = Early.class.getName().replace('.', '/') + ".class";
        try (JarOutputStream out = new JarOutputStream(Files.newOutputStream(early), manifest);
                InputStream in = Early.class.getClassLoader().getResourceAsStream(entry)) {
            out.putNextEntry(new ZipEntry(entry));
            Objects.requireNonNull(in).transferTo(out);
            out.closeEntry();
        }
        Path program = Files.writeString(tmp.resolve("Calls.java"), PROGRAM);
        TestReads reads = TestReads.start(tmp.resolve("reads"), runnerJar(tmp), tmp.resolve("classes"), 0);
        List<String> flags = new ArrayList<>(reads.flags());
        flags.add(0, "-javaagent:" + early);
        run(Path.of(System.getProperty("java.home")), flags, program, tmp.resolve("out.txt"));
        assertThat(TestReads.peers(tmp.resolve("reads/env")))
                .containsExactly("192.0.2.8", SocketPeers.PROXIED, "repo.example");
    }

    private static void assertUnchanged(Path jdk, int feature, Path dir, Path runner, Path program) throws Exception {
        TestReads reads = TestReads.start(dir.resolve("reads"), runner, dir.resolve("classes"), feature);
        List<String> plain = run(jdk, List.of(), program, dir.resolve("plain.txt"));
        List<String> watched = run(jdk, reads.flags(), program, dir.resolve("watched.txt"));

        assertThat(watched).as("JDK " + feature + " at " + jdk).isEqualTo(plain);
        assertThat(plain)
                .contains("read, not connected = java.nio.channels.NotYetConnectedException: null", "stream echo = 7");
        SuiteReads.Observed recorded = SuiteReads.collect(dir.resolve("reads/jfr"), dir);
        assertThat(recorded.complete()).isTrue();
        assertThat(recorded.hosts()).as("no byte came from another machine").isEmpty();
        if (!DiscoveryRules.socketEvents(feature)) {
            assertThat(TestReads.peers(dir.resolve("reads/env")))
                    .as("JDK " + feature)
                    .containsExactly("192.0.2.8", SocketPeers.PROXIED, "repo.example");
        }
    }

    private static List<String> run(Path jdk, List<String> flags, Path program, Path out) throws Exception {
        List<String> cmd = new ArrayList<>();
        cmd.add(JdkFingerprint.java(jdk).toString());
        cmd.addAll(flags);
        cmd.add(program.toString());
        Process p = new ProcessBuilder(cmd)
                .redirectErrorStream(true)
                .redirectOutput(out.toFile())
                .start();
        assertThat(p.waitFor(60, TimeUnit.SECONDS)).as(String.join(" ", cmd)).isTrue();
        List<String> lines = Files.readAllLines(out);
        assertThat(p.exitValue()).as("%s: %s", cmd, lines).isZero();
        lines.removeIf(l -> !l.contains(" = ")); // the JVM's own notes
        return lines;
    }

    /** The test runner as the jar the probe is cut from: its class directory zipped, when it is one. */
    private static Path runnerJar(Path tmp) throws Exception {
        Path source = Path.of(CaseRun.codeSource(TestRunner.class));
        if (Files.isRegularFile(source)) return source;
        Path jar = tmp.resolve("runner.jar");
        try (OutputStream file = Files.newOutputStream(jar);
                ZipOutputStream out = new ZipOutputStream(file);
                Stream<Path> classes = Files.walk(source)) {
            for (Path c : classes.filter(Files::isRegularFile).toList()) {
                out.putNextEntry(new ZipEntry(source.relativize(c).toString().replace('\\', '/')));
                Files.copy(c, out);
                out.closeEntry();
            }
        }
        return jar;
    }

    /** One JDK of each release jk supports, from jk's JDK root and the directory this JVM's own sits in. */
    private static Map<Integer, Path> installed() throws IOException {
        Map<Integer, Path> out = new TreeMap<>();
        Path own = Path.of(System.getProperty("java.home")).toAbsolutePath();
        out.put(Runtime.version().feature(), own);
        for (Path root : List.of(JkDirs.jdks(), own.getParent())) {
            if (!Files.isDirectory(root)) continue;
            try (Stream<Path> homes = Files.list(root)) {
                for (Path home : homes.sorted().toList()) {
                    int feature = Planner.feature(home);
                    if (feature >= SupportedJdk.MIN_MAJOR && Files.isRegularFile(JdkFingerprint.java(home)))
                        out.putIfAbsent(feature, home);
                }
            }
        }
        return out;
    }
}
