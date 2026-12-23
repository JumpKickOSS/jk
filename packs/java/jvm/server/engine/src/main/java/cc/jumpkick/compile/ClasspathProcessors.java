// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.task.JarClassReader;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;

/**
 * The compile-classpath entries that register a javac annotation processor through
 * {@code META-INF/services/javax.annotation.processing.Processor}: exactly the set javac's own
 * classpath discovery runs when no processor path is named, found up front so the engine knows
 * whether the classpath is a processor path at all and can name what runs.
 *
 * <p>A jar's answer is memoized on {@code (size, mtime)}: a classpath of a hundred jars is probed
 * once per jar, not once per compile request, and a rewritten jar re-probes. A directory entry (a
 * workspace sibling's classes tree) is a single file-existence check and is not memoized.
 */
public final class ClasspathProcessors {

    /** The service registration javac discovers processors by. */
    public static final String SERVICE = "META-INF/services/javax.annotation.processing.Processor";

    private ClasspathProcessors() {}

    /** Clear-on-overflow: a resident engine otherwise keeps one row per jar it ever probed. */
    private static final StampedMemo<Path, FileStamp, Boolean> MEMO = StampedMemo.bounded(4_096);

    /**
     * The processor path javac's own discovery runs when no {@code -processorpath} is named: the
     * whole {@code classpath}, in its order, when any entry registers a processor, else none. A
     * processor loads its helpers from the same classpath the module compiles against (JMH's
     * generator from jmh-core, a Log4j plugin processor, Dagger's compiler), so the registering
     * jars alone are not a path it runs on.
     */
    public static List<Path> discoveredPath(List<Path> classpath) {
        for (Path entry : classpath) {
            if (registersProcessor(entry)) return List.copyOf(classpath);
        }
        return List.of();
    }

    /** True when {@code entry} (a jar or a classes directory) carries the service registration. */
    public static boolean registersProcessor(Path entry) {
        if (Files.isDirectory(entry)) return Files.isRegularFile(entry.resolve(SERVICE));
        FileStamp stamp = FileStamp.of(entry);
        if (stamp == null) return false;
        return MEMO.get(entry.toAbsolutePath().normalize(), stamp, () -> jarRegistersProcessor(entry));
    }

    /**
     * Read through {@link JarClassReader}, which streams the central directory: {@code ZipFile}
     * holds all of it in heap, fifty megabytes for an SDK bundle jar.
     */
    private static boolean jarRegistersProcessor(Path jar) {
        try (JarClassReader reader = JarClassReader.open(jar)) {
            return reader.entry(SERVICE) != null;
        } catch (IOException unreadable) {
            return false; // javac reports an unreadable classpath entry itself
        }
    }
}
