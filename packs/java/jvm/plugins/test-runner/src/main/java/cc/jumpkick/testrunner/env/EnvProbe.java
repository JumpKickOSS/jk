// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner.env;

import java.io.ByteArrayOutputStream;
import java.lang.instrument.ClassFileTransformer;
import java.lang.instrument.Instrumentation;
import java.lang.instrument.UnmodifiableClassException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.security.ProtectionDomain;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The agent a test JVM starts with when jk records the environment variables its suite looks up
 * and, on a JDK whose flight recorder events cannot say, the machines its sockets reach ({@link
 * SocketPeers}).
 *
 * <p>Every class a class loader other than the JDK's defines has its {@code System.getenv}
 * references repointed at {@link EnvLookups}. The rewrite touches the constant pool alone: two
 * entries are appended (the recorder's name and a class entry for it) and each such method
 * reference names that class instead. No instruction, stack map or index moves, so it holds for any
 * class file version, needs no bytecode library on the suite's class path and leaves a class without
 * such a call untouched.
 *
 * <p>The agent argument is the directory the recorder writes to when the JVM exits, one file per JVM:
 * {@code <pid>.lookups}. {@link #SOCKETS} before it asks for the sockets' peers too, written to
 * {@code <pid>.peers}: the same rewrite of the JDK's own socket classes.
 */
public final class EnvProbe {

    /** What the agent argument starts with when the JVM's connections are to be noted. */
    public static final String SOCKETS = "sockets:";

    private static final String RECORDER = "cc/jumpkick/testrunner/env/EnvLookups";
    private static final String PEER_RECORDER = "cc/jumpkick/testrunner/env/SocketPeers";

    /** Each call repointed at the recorder, {@code owner.name descriptor}. */
    private static final Set<String> REPOINTED = Set.of(
            "java/lang/System.getenv(Ljava/lang/String;)Ljava/lang/String;",
            "java/lang/System.getenv()Ljava/util/Map;");

    private static final String OWN_PACKAGE = "cc/jumpkick/testrunner/";

    private EnvProbe() {}

    /** The agent entry point. */
    public static void premain(@Nullable String args, Instrumentation inst) {
        if (args == null || args.isBlank()) return;
        boolean sockets = args.startsWith(SOCKETS);
        Path dir = Path.of(sockets ? args.substring(SOCKETS.length()) : args);
        long pid = ProcessHandle.current().pid();
        inst.addTransformer(new Transformer(sockets ? watchSockets(inst) : Set.of()));
        Runtime.getRuntime()
                .addShutdownHook(new Thread(
                        () -> {
                            EnvLookups.writeTo(dir.resolve(pid + ".lookups"));
                            if (sockets) SocketPeers.writeTo(dir.resolve(pid + ".peers"), callers(inst));
                        },
                        "jk-env-probe"));
    }

    /**
     * Readies {@link SocketPeers}, and rewrites a socket class that an earlier agent had the JVM
     * load. Before any transformer is registered: one that first needed {@code SocketPeers} while
     * the JVM was loading a class could not have it. Returns the classes to rewrite as they load:
     * none when this JDK's are not as expected, which {@link SocketPeers#writeTo} then says.
     */
    private static Set<String> watchSockets(Instrumentation inst) {
        try {
            SocketPeers.ready(inst);
        } catch (ReflectiveOperationException | RuntimeException anotherJdk) {
            return Set.of();
        }
        Class<?>[] loaded = callers(inst);
        if (loaded.length > 0) {
            try {
                inst.addTransformer(new Transformer(SocketPeers.CALLERS), true);
                inst.retransformClasses(loaded);
            } catch (UnmodifiableClassException | RuntimeException refused) {
                SocketPeers.unwatched();
            }
        }
        return SocketPeers.CALLERS;
    }

    /** The JDK's socket classes ({@link SocketPeers#CALLERS}) this JVM has loaded. */
    private static Class<?>[] callers(Instrumentation inst) {
        List<Class<?>> loaded = new ArrayList<>();
        for (Class<?> c : inst.getAllLoadedClasses()) {
            if (SocketPeers.CALLERS.contains(c.getName().replace('.', '/'))) loaded.add(c);
        }
        return loaded.toArray(new Class<?>[0]);
    }

    private static final class Transformer implements ClassFileTransformer {
        /** The JDK's classes to rewrite, by internal name. */
        private final Set<String> socketClasses;

        Transformer(Set<String> socketClasses) {
            this.socketClasses = socketClasses;
        }

        @Override
        public byte @Nullable [] transform(
                @Nullable ClassLoader loader,
                @Nullable String className,
                @Nullable Class<?> redefined,
                @Nullable ProtectionDomain domain,
                byte[] bytes) {
            if (loader == null) {
                if (className == null || !socketClasses.contains(className)) return null;
                byte[] watched = repoint(bytes, SocketPeers.CALLS, PEER_RECORDER);
                if (watched != null) SocketPeers.watching(className);
                return watched;
            }
            if (loader == ClassLoader.getPlatformClassLoader()) return null;
            if (className != null && className.startsWith(OWN_PACKAGE)) return null;
            if (fromJdk(domain)) return null;
            try {
                return repoint(bytes);
            } catch (RuntimeException malformed) {
                return null; // the class loads as compiled
            }
        }
    }

    /** A JDK module the application loader defines ({@code jdk.compiler}, …): its code source is a {@code jrt:} URL. */
    private static boolean fromJdk(@Nullable ProtectionDomain domain) {
        if (domain == null || domain.getCodeSource() == null) return false;
        var location = domain.getCodeSource().getLocation();
        return location != null && "jrt".equals(location.getProtocol());
    }

    /** {@code bytes} with its environment lookups repointed at {@link EnvLookups}, or null when it makes none. */
    static byte @Nullable [] repoint(byte[] bytes) {
        return repoint(bytes, REPOINTED, RECORDER);
    }

    /**
     * {@code bytes} with each method reference {@code calls} names repointed at the class {@code
     * recorder}, or {@code null} when the class makes no such reference.
     */
    private static byte @Nullable [] repoint(byte[] bytes, Set<String> calls, String recorder) {
        int count = u2(bytes, 8);
        // Where each constant's body starts, past its tag; no constant is decoded until a method
        // reference by one of the names asked for is found, which few classes have.
        int[] body = new int[count];
        int[] methodRefs = new int[count];
        int refs = 0;
        int at = 10;
        for (int i = 1; i < count; i++) {
            int tag = bytes[at] & 0xff;
            body[i] = at + 1;
            switch (tag) {
                case 1 -> at += 3 + u2(bytes, at + 1);
                case 7, 8, 16, 19, 20 -> at += 3;
                case 15 -> at += 4;
                case 3, 4, 9, 11, 12, 17, 18 -> at += 5;
                case 10 -> {
                    methodRefs[refs++] = at + 1;
                    at += 5;
                }
                case 5, 6 -> {
                    at += 9;
                    i++;
                }
                default -> throw new IllegalArgumentException("constant pool tag " + tag);
            }
        }
        List<Integer> patch = new ArrayList<>(); // offset of each class index to name the recorder
        for (int r = 0; r < refs; r++) {
            int ref = methodRefs[r];
            int nameAndType = body[u2(bytes, ref + 2)];
            int name = body[u2(bytes, nameAndType)];
            if (!named(bytes, name, calls)) continue;
            if (calls.contains(utf8(bytes, body[u2(bytes, body[u2(bytes, ref)])]) + "." + utf8(bytes, name)
                    + utf8(bytes, body[u2(bytes, nameAndType + 2)]))) patch.add(ref);
        }
        if (patch.isEmpty() || count + 2 > 0xffff) return null;
        int recorderName = count;
        int recorderClass = count + 1;
        byte[] pool = Arrays.copyOfRange(bytes, 10, at);
        for (int offset : patch) {
            pool[offset - 10] = (byte) (recorderClass >>> 8);
            pool[offset - 9] = (byte) recorderClass;
        }
        byte[] name = recorder.getBytes(StandardCharsets.UTF_8);
        ByteArrayOutputStream out = new ByteArrayOutputStream(bytes.length + name.length + 6);
        out.write(bytes, 0, 8);
        writeU2(out, count + 2);
        out.write(pool, 0, pool.length);
        out.write(1);
        writeU2(out, name.length);
        out.write(name, 0, name.length);
        out.write(7);
        writeU2(out, recorderName);
        out.write(bytes, at, bytes.length - at);
        return out.toByteArray();
    }

    /** Whether the text at {@code at} is the method name of one of {@code calls}, {@code owner.name(...)...}. */
    private static boolean named(byte[] b, int at, Set<String> calls) {
        int len = u2(b, at);
        for (String call : calls) {
            int from = call.indexOf('.') + 1;
            if (from + len >= call.length() || call.charAt(from + len) != '(') continue;
            int i = 0;
            while (i < len && b[at + 2 + i] == call.charAt(from + i)) i++;
            if (i == len) return true;
        }
        return false;
    }

    /** The text whose length and bytes start at {@code at}. */
    private static String utf8(byte[] b, int at) {
        return new String(b, at + 2, u2(b, at), StandardCharsets.UTF_8);
    }

    private static int u2(byte[] b, int at) {
        return ((b[at] & 0xff) << 8) | (b[at + 1] & 0xff);
    }

    private static void writeU2(ByteArrayOutputStream out, int v) {
        out.write(v >>> 8);
        out.write(v);
    }
}
