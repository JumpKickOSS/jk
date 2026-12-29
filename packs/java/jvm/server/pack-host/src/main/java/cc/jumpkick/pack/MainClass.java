// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.compile.PackagedTree;
import java.io.IOException;
import java.net.URL;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.zip.ZipException;
import java.util.zip.ZipFile;
import org.jspecify.annotations.Nullable;

/**
 * That the class {@code [java.application] main} names is there to start: a class of the member, of
 * its runtime class path or of the JDK. No compiler reads the key, so a build that passed over a name
 * no class has would leave a program that dies at its start. The step that packages the member looks:
 * the compiled classes hold what every language and every generator made. Only a class its sources do
 * not plainly hold needs the class path too, which is then an input of the step.
 */
final class MainClass {

    private MainClass() {}

    /** The class to look for, in the spec of a step that packages. */
    static final String SPEC = "startsWith";

    private static final List<String> SUFFIXES = List.of(".java", ".kt", ".groovy", ".scala");

    /**
     * Has the jar step of {@code spec} look for the main class {@code main} of {@code a}'s member,
     * {@code ins} its inputs.
     */
    static void look(MemberActions a, String main, Map<String, Object> spec, List<Object> ins) {
        if (main.isEmpty()) return;
        spec.put(SPEC, main);
        List<String> roots = new ArrayList<>(Langs.roots(a.m, Part.MAIN));
        roots.addAll(a.b.build().extraSrc());
        if (!sourced(a.m.dir(), roots, main)) ins.addAll(a.seams.graph().launchedDeps(a.m, a.r));
    }

    /** Whether a source of {@code roots} below {@code dir} lies where one that declares {@code main} does by convention. */
    static boolean sourced(Path dir, List<String> roots, String main) {
        String path = main.replace('.', '/');
        int nested = path.indexOf('$', path.lastIndexOf('/') + 1);
        if (nested > 0) path = path.substring(0, nested);
        List<String> files = new ArrayList<>();
        for (String suffix : SUFFIXES) files.add(path + suffix);
        if (path.endsWith("Kt")) {
            // Kotlin's class of what Main.kt, or main.kt, declares outside a class.
            String file = path.substring(0, path.length() - 2);
            int name = file.lastIndexOf('/') + 1;
            files.add(file + ".kt");
            if (name < file.length())
                files.add(file.substring(0, name)
                        + file.substring(name, name + 1).toLowerCase(Locale.ROOT) + file.substring(name + 1) + ".kt");
        }
        for (String root : roots) {
            for (String file : files) if (Files.isRegularFile(dir.resolve(root).resolve(file))) return true;
        }
        return false;
    }

    /**
     * What to say of the main class {@code spec} has the step look for, null when it is in {@code
     * classes} or {@code classPath} (jars, or directories of classes), or is the JDK's.
     */
    static @Nullable Map<String, Object> missing(Map<String, Object> spec, PackagedTree classes, List<Path> classPath)
            throws IOException {
        String main = J.str(spec, SPEC);
        if (main == null) return null;
        String file = main.replace('.', '/') + ".class";
        if (Files.isRegularFile(classes.root().resolve(file))) return null;
        for (PackagedTree.Entry e : classes.entries()) if (e.name().equals(file)) return null;
        for (Path p : classPath) if (holds(p, file)) return null;
        URL jdk = ClassLoader.getSystemResource(file);
        if (jdk != null && "jrt".equals(jdk.getProtocol())) return null;
        return J.obj(
                "severity",
                "error",
                "code",
                "java:main-class",
                "message",
                "[java.application] main names " + main + ", and no class has that name: not one of this project's"
                        + " sources, nor one of its runtime class path. The program could not start",
                "manifestKey",
                "java.application.main");
    }

    private static boolean holds(Path entry, String file) throws IOException {
        if (Files.isDirectory(entry)) return Files.isRegularFile(entry.resolve(file));
        try (ZipFile jar = new ZipFile(entry.toFile())) {
            return jar.getEntry(file) != null;
        } catch (ZipException e) {
            return false; // a file that is no archive (a native library) holds no class
        }
    }
}
