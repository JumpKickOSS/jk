// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner.env;

import java.io.FileDescriptor;
import java.io.IOException;
import java.lang.instrument.Instrumentation;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ProtocolFamily;
import java.net.Proxy;
import java.net.SocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/**
 * The machines a test JVM's sockets connected to or were connected from, on a JDK whose own flight
 * recorder events for them cannot be used: before JDK 22, recording {@code jdk.SocketRead} and
 * {@code jdk.SocketWrite} rewrites the socket classes so that a call that fails asks the socket for
 * its remote address on the way out. An unconnected channel then throws {@code NullPointerException}
 * for {@code NotYetConnectedException}, and one closed under a blocked call {@code
 * ClosedChannelException} for {@code AsynchronousCloseException}.
 *
 * <p>Every TCP connection of {@code java.net} and {@code java.nio.channels}' socket channels is made
 * or taken by a static method of the JDK's {@code sun.nio.ch.Net}. {@link EnvProbe} repoints those
 * calls ({@link #CALLS}) at the methods here of the same names and descriptors, which note the
 * peer's address and make the call. What it returns or throws is passed on as it is. A connection is
 * noted when it is tried: one that another machine refused depended on that machine too. Through a
 * SOCKS proxy only the proxy is connected to, so a socket that uses one counts as reaching out,
 * wherever the proxy is.
 */
public final class SocketPeers {

    /** What the peers' file holds when this JVM's connections could not be watched: a line without an address. */
    public static final String UNWATCHED = "an unknown host";

    /** What it holds for a connection made through a SOCKS proxy, without an address too. */
    public static final String PROXIED = "a host behind a SOCKS proxy";

    /** The JDK classes that make and take connections. */
    static final Set<String> CALLERS = Set.of(
            "sun/nio/ch/NioSocketImpl",
            "sun/nio/ch/SocketChannelImpl",
            "sun/nio/ch/ServerSocketChannelImpl",
            "java/net/SocksSocketImpl");

    /** The calls repointed at this class, {@code owner.name descriptor}. */
    static final Set<String> CALLS = Set.of(
            "sun/nio/ch/Net.connect(Ljava/io/FileDescriptor;Ljava/net/InetAddress;I)I",
            "sun/nio/ch/Net.connect(Ljava/net/ProtocolFamily;Ljava/io/FileDescriptor;Ljava/net/SocketAddress;)I",
            "sun/nio/ch/Net.accept(Ljava/io/FileDescriptor;Ljava/io/FileDescriptor;[Ljava/net/InetSocketAddress;)I",
            "java/net/SocksSocketImpl.useV4(Ljava/net/Proxy;)Z");

    private static final Set<String> SEEN = ConcurrentHashMap.newKeySet();

    /** The {@link #CALLERS} whose calls come here. */
    private static final Set<String> WATCHED = ConcurrentHashMap.newKeySet();

    private static @Nullable Method connect;
    private static @Nullable Method connectFamily;
    private static @Nullable Method accept;
    private static @Nullable Method useV4;

    private SocketPeers() {}

    /**
     * Finds the JDK's methods, before any test runs (a security manager a test installs could refuse
     * it) and without initializing their class.
     */
    static void ready(Instrumentation inst) throws ReflectiveOperationException {
        Set<Module> own = Set.of(SocketPeers.class.getModule());
        inst.redefineModule(
                Object.class.getModule(),
                Set.of(),
                Map.of(),
                Map.of("sun.nio.ch", own, "java.net", own),
                Set.of(),
                Map.of());
        Class<?> net = Class.forName("sun.nio.ch.Net", false, null);
        connect = open(net, "connect", FileDescriptor.class, InetAddress.class, int.class);
        connectFamily = open(net, "connect", ProtocolFamily.class, FileDescriptor.class, SocketAddress.class);
        accept = open(net, "accept", FileDescriptor.class, FileDescriptor.class, InetSocketAddress[].class);
        useV4 = open(Class.forName("java.net.SocksSocketImpl", false, null), "useV4", Proxy.class);
    }

    private static Method open(Class<?> net, String name, Class<?>... parameters) throws NoSuchMethodException {
        Method m = net.getDeclaredMethod(name, parameters);
        m.setAccessible(true);
        return m;
    }

    /** {@code Net.connect(fd, remote, port)}, noted: a {@code java.net.Socket}'s. */
    public static int connect(FileDescriptor fd, InetAddress remote, int port) {
        note(new InetSocketAddress(remote, port));
        return (int) call(connect, fd, remote, port);
    }

    /** {@code Net.connect(family, fd, remote)}, noted: a {@code SocketChannel}'s. */
    public static int connect(ProtocolFamily family, FileDescriptor fd, SocketAddress remote) {
        if (remote instanceof InetSocketAddress) note((InetSocketAddress) remote);
        return (int) call(connectFamily, family, fd, remote);
    }

    /** {@code Net.accept(fd, newfd, remote)}, noted: a connection a server socket or channel took. */
    public static int accept(FileDescriptor fd, FileDescriptor newfd, InetSocketAddress[] remote) {
        int n = (int) call(accept, fd, newfd, remote);
        if (n > 0 && remote[0] != null) note(remote[0]);
        return n;
    }

    /** {@code SocksSocketImpl.useV4(proxy)}, noted: which version a socket speaks to the proxy it goes through. */
    public static boolean useV4(Proxy proxy) {
        SEEN.add(PROXIED);
        return (boolean) call(useV4, proxy);
    }

    /** The calls of {@code caller}, one of {@link #CALLERS}, come here from now on. */
    static void watching(String caller) {
        WATCHED.add(caller);
    }

    /** Some connections of this JVM go past this class. */
    static void unwatched() {
        SEEN.add(UNWATCHED);
    }

    private static void note(InetSocketAddress peer) {
        if (peer.getAddress() == null) return;
        SEEN.add(peer.getHostString() + '\t' + peer.getAddress().getHostAddress());
    }

    private static Object call(@Nullable Method method, Object... args) {
        if (method == null) throw new IllegalStateException("the socket probe is not ready");
        try {
            return method.invoke(null, args);
        } catch (InvocationTargetException thrown) {
            throw SocketPeers.<RuntimeException>asItIs(thrown.getCause());
        } catch (IllegalAccessException closed) {
            throw new IllegalStateException(closed);
        }
    }

    /** Throws {@code e}, checked or not, to a caller compiled against a method that declares it. */
    @SuppressWarnings("unchecked")
    private static <T extends Throwable> T asItIs(@Nullable Throwable e) throws T {
        throw (T) e;
    }

    /**
     * Writes each peer to {@code file}, {@code host<TAB>address} a line, and {@link #UNWATCHED} when
     * one of the {@link #CALLERS} this JVM {@code loaded} made its calls past this class.
     */
    static void writeTo(Path file, Class<?>[] loaded) {
        for (Class<?> c : loaded) {
            if (!WATCHED.contains(c.getName().replace('.', '/'))) unwatched();
        }
        try {
            Files.createDirectories(file.getParent());
            Files.write(file, SEEN, StandardCharsets.UTF_8);
        } catch (IOException | RuntimeException ignored) {
            // the lookups beside it are lost the same way; the suite's own outcome stands
        }
    }
}
