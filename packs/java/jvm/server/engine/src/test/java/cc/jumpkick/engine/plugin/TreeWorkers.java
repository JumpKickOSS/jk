// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.testing.ShortTempDirs;
import java.io.BufferedOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.jar.Attributes;
import java.util.jar.JarFile;
import java.util.jar.Manifest;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import java.util.zip.ZipOutputStream;
import org.junit.platform.launcher.TestExecutionListener;
import org.junit.platform.launcher.TestPlan;

/**
 * Hands this suite the two workers its tests fork and key on, as this tree has them: the test runner
 * and the Java compiler, through the property each {@link PluginJar} is located by.
 *
 * <p>Both modules are on the suite's class path. A module's own jar is thin, so a worker is cut from
 * the class path once per test JVM: the module's classes and those of the SDK and the host module, in
 * one jar, laid under a store blob's name, which {@link WorkerLaunchClasspath} launches as the whole
 * class path it is. The compiler's libraries (Zinc) follow it through the manifest's {@code
 * Class-Path}; the runner has none, since the suite under test brings the JUnit it runs on.
 *
 * <p>Registered in {@code META-INF/services}, so it runs before the first test.
 */
public final class TreeWorkers implements TestExecutionListener {

    /** The modules whose classes every worker carries beside its own. */
    private static final List<String> SHARED = List.of("shared/plugin-sdk", "shared/host");

    @Override
    public void testPlanExecutionStarted(TestPlan testPlan) {
        try {
            Path dir = Files.createTempDirectory(ShortTempDirs.root(), "workers-");
            hand(PluginJar.TEST_RUNNER, dir, "plugins/test-runner", List.of());
            hand(PluginJar.JAVA_COMPILER, dir, "plugins/java-compiler", libraries());
        } catch (IOException e) {
            throw new UncheckedIOException("cannot cut the workers this suite forks", e);
        }
    }

    private static void hand(PluginJar worker, Path dir, String member, List<Path> libraries) throws IOException {
        if (System.getProperty(worker.jarProperty()) != null) return;
        Map<String, byte[]> entries = new TreeMap<>();
        List<String> members = new ArrayList<>();
        members.add(member);
        members.addAll(SHARED);
        for (String from : members) read(entry(from), entries);
        String name = Hashing.sha256Hex(worker.artifactId());
        Path jar = dir.resolve("sha256")
                .resolve(name.substring(0, 2))
                .resolve(name.substring(2, 4))
                .resolve(name.substring(4));
        Files.createDirectories(jar.getParent());
        write(jar, libraries, entries);
        System.setProperty(worker.jarProperty(), jar.toString());
    }

    /** The class path entry holding {@code member}'s main classes: its {@code target/<member>} tree or a jar in it. */
    private static Path entry(String member) {
        Path output = Path.of("target").resolve(member);
        for (Path at : Classpaths.ofThisJvm()) {
            Path parent = at.getParent();
            if (parent != null && parent.endsWith(output) && isMain(at)) return at;
        }
        throw new IllegalStateException(member + " is not on the test class path");
    }

    private static boolean isMain(Path at) {
        String name = String.valueOf(at.getFileName());
        return name.equals("classes") || name.endsWith(".jar") && !name.contains("fixtures") && !name.contains("tests");
    }

    /** The class path's third-party jars: those no module of this tree built. */
    private static List<Path> libraries() {
        return Classpaths.ofThisJvm().stream()
                .filter(p -> p.toString().endsWith(".jar"))
                .filter(p -> !String.valueOf(p.getFileName()).startsWith("jk-"))
                .toList();
    }

    private static void read(Path entry, Map<String, byte[]> into) throws IOException {
        if (Files.isDirectory(entry)) {
            PathUtil.forEachRegularFile(
                    entry,
                    (file, attrs) -> into.putIfAbsent(
                            entry.relativize(file).toString().replace('\\', '/'), Files.readAllBytes(file)));
            return;
        }
        try (ZipFile zip = new ZipFile(entry.toFile())) {
            for (ZipEntry e : zip.stream().filter(e -> !e.isDirectory()).toList()) {
                into.putIfAbsent(e.getName(), zip.getInputStream(e).readAllBytes());
            }
        }
    }

    private static void write(Path jar, List<Path> libraries, Map<String, byte[]> entries) throws IOException {
        Manifest manifest = new Manifest();
        Attributes main = manifest.getMainAttributes();
        main.put(Attributes.Name.MANIFEST_VERSION, "1.0");
        if (!libraries.isEmpty()) {
            List<String> urls =
                    libraries.stream().map(p -> p.toUri().toString()).toList();
            main.put(Attributes.Name.CLASS_PATH, String.join(" ", urls));
        }
        try (OutputStream out = new BufferedOutputStream(Files.newOutputStream(jar));
                ZipOutputStream zip = new ZipOutputStream(out)) {
            zip.putNextEntry(new ZipEntry(JarFile.MANIFEST_NAME));
            manifest.write(zip);
            zip.closeEntry();
            for (Map.Entry<String, byte[]> e : entries.entrySet()) {
                if (e.getKey().equals(JarFile.MANIFEST_NAME)) continue;
                zip.putNextEntry(new ZipEntry(e.getKey()));
                zip.write(e.getValue());
                zip.closeEntry();
            }
        }
    }
}
