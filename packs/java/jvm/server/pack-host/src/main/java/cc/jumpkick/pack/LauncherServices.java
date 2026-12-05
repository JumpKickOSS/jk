// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PathUtil;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.Collection;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import java.util.jar.JarFile;

/**
 * Whether a class path plugs into the JUnit Platform launcher: an entry registers an implementation
 * of a launcher interface ({@code META-INF/services/org.junit.platform.launcher.*}: a {@code
 * TestExecutionListener} a project's tests register, IntelliJ's test framework's session
 * listener). That implementation is loaded by the loader of the entry that holds it, so the
 * launcher's interfaces must be on the same class path; below it, beside jk's runner, the test
 * JVM fails with {@code NoClassDefFoundError: org/junit/platform/launcher/...}. Jars are read once
 * per path, size and modification time; directories (a test-classes or fixtures tree) every time.
 */
final class LauncherServices {

    private LauncherServices() {}

    private static final String SERVICES = "META-INF/services/";
    private static final String PREFIX = "org.junit.platform.launcher.";

    private static final Map<String, Boolean> JARS = new ConcurrentHashMap<>();

    /** Whether any of {@code entries} registers a launcher service. */
    static boolean registeredOn(Collection<?> entries) {
        for (Object e : entries) {
            if (registers(Path.of(String.valueOf(e)))) return true;
        }
        return false;
    }

    /** Whether the class path entry {@code entry} (a jar or a classes directory) registers one. */
    static boolean registers(Path entry) {
        Optional<BasicFileAttributes> attrs = PathUtil.stat(entry);
        if (attrs.isEmpty()) return false;
        if (attrs.get().isDirectory()) return inDirectory(entry.resolve(SERVICES));
        if (!entry.getFileName().toString().endsWith(".jar")) return false;
        String key = entry + "|" + attrs.get().size() + "|"
                + attrs.get().lastModifiedTime().toMillis();
        return JARS.computeIfAbsent(key, k -> inJar(entry));
    }

    private static boolean inDirectory(Path services) {
        if (!Files.isDirectory(services)) return false;
        try {
            for (Path f : PathUtil.childFiles(services)) {
                if (f.getFileName().toString().startsWith(PREFIX)) return true;
            }
        } catch (IOException e) {
            return false; // not a tree the test JVM can read either
        }
        return false;
    }

    private static boolean inJar(Path jar) {
        try (JarFile j = new JarFile(jar.toFile())) {
            var entries = j.entries();
            while (entries.hasMoreElements()) {
                if (entries.nextElement().getName().startsWith(SERVICES + PREFIX)) return true;
            }
        } catch (IOException e) {
            return false; // not a jar the test JVM can read either
        }
        return false;
    }
}
