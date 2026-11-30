// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Classpaths;
import java.lang.module.FindException;
import java.lang.module.ModuleDescriptor;
import java.lang.module.ModuleFinder;
import java.lang.module.ModuleReference;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * A test module: tests whose sources declare a {@code module-info.java} run as that module, as
 * Surefire's fork runs them. The test classes and every module they require, transitively, go on
 * the module path ({@code --module-path}, {@code --add-modules <it>}); whatever the descriptors do
 * not reach stays on the class path, which an automatic module reads. No {@code --add-opens}: a
 * test that asserts reflection is refused where its descriptor does not open (gson's {@code
 * ReflectionInaccessibleTest}) sees it refused. The JUnit Platform and jk's runner stay in the
 * unnamed module, which reads every module; the descriptor opens its packages to the framework
 * that reflects on them ({@code opens ... to junit}).
 */
final class TestModules {

    private TestModules() {}

    /** The descriptor's file name, in sources and compiled. */
    private static final String DESCRIPTOR = "module-info";

    /** How a test JVM with a test module starts: what goes on the module path, the module, the rest. */
    record Launch(String module, List<String> modulePath, List<String> classPath, List<String> exports) {}

    /**
     * The modules of the JUnit Platform and its engines. A test module that requires one (Jupiter's
     * API brings the Platform's commons) puts it on the module path, while the engines and the
     * launcher stay in the unnamed module; they read the commons' internal packages, which its
     * descriptor does not export, so those are exported to the unnamed module, as Surefire's
     * modular fork does ({@code --add-exports org.junit.platform.commons/...=ALL-UNNAMED}).
     */
    private static final String FRAMEWORK = "org.junit.";

    /** Whether the test sources under {@code testRoot} declare a module. */
    static boolean declared(Path testRoot) {
        return Files.isRegularFile(testRoot.resolve(DESCRIPTOR + ".java"));
    }

    /**
     * The launch of the tests in {@code testClasses} over {@code classpath} (in order, the test
     * classes among it), or null when the compiled tests hold no module descriptor and run on the
     * class path as before.
     */
    static @Nullable Launch of(Path testClasses, List<String> classpath) {
        if (!Files.isRegularFile(testClasses.resolve(DESCRIPTOR + ".class"))) return null;
        // Every entry that is a module on its own: a jar (explicit, or automatic by its manifest's
        // or file's name), or a directory holding a descriptor. A plain classes directory is no
        // module (only a jar can be an automatic one); the first entry of a name wins, as the
        // module path's order decides.
        Map<String, String> entries = new LinkedHashMap<>();
        Map<String, ModuleDescriptor> descriptors = new LinkedHashMap<>();
        String testModule = null;
        for (String entry : classpath) {
            ModuleDescriptor d = descriptor(Path.of(entry));
            if (d == null || entries.containsKey(d.name())) continue;
            entries.put(d.name(), entry);
            descriptors.put(d.name(), d);
            if (Path.of(entry).equals(testClasses)) testModule = d.name();
        }
        if (testModule == null) return null;
        Set<String> onPath = new LinkedHashSet<>();
        Deque<String> todo = new ArrayDeque<>(List.of(testModule));
        while (!todo.isEmpty()) {
            String name = todo.pop();
            if (!onPath.add(name)) continue;
            ModuleDescriptor d = descriptors.get(name);
            for (ModuleDescriptor.Requires r : d.requires()) {
                // A static requirement is the module's to satisfy at compile time only; a module of
                // the platform (java.sql) is the JDK's, never an entry.
                if (r.modifiers().contains(ModuleDescriptor.Requires.Modifier.STATIC)) continue;
                if (descriptors.containsKey(r.name())) todo.add(r.name());
            }
        }
        List<String> modulePath = new ArrayList<>();
        List<String> rest = new ArrayList<>();
        Set<String> moduleEntries = new LinkedHashSet<>();
        for (String name : onPath) moduleEntries.add(entries.get(name));
        for (String entry : classpath) (moduleEntries.contains(entry) ? modulePath : rest).add(entry);
        List<String> exports = new ArrayList<>();
        for (String name : onPath) {
            ModuleDescriptor d = descriptors.get(name);
            if (!name.startsWith(FRAMEWORK) || d.isAutomatic()) continue;
            Set<String> exported = new LinkedHashSet<>();
            for (ModuleDescriptor.Exports e : d.exports()) if (!e.isQualified()) exported.add(e.source());
            for (String pkg : new TreeSet<>(d.packages())) {
                if (!exported.contains(pkg)) exports.add(name + "/" + pkg + "=ALL-UNNAMED");
            }
        }
        return new Launch(testModule, modulePath, rest, exports);
    }

    /**
     * The test JVM's path options over {@code classpath} (the test classes first): {@code -cp} and
     * the class path, after {@code --module-path} and {@code --add-modules} for a test module.
     */
    static List<String> launchArgs(List<String> classpath) {
        Launch modules = classpath.isEmpty() ? null : of(Path.of(classpath.get(0)), classpath);
        List<String> args = new ArrayList<>();
        if (modules != null) {
            args.addAll(List.of(
                    "--module-path",
                    String.join(Classpaths.SEPARATOR, modules.modulePath()),
                    "--add-modules",
                    modules.module()));
            for (String e : modules.exports()) args.addAll(List.of("--add-exports", e));
        }
        args.add("-cp");
        args.add(String.join(Classpaths.SEPARATOR, modules != null ? modules.classPath() : classpath));
        return args;
    }

    /** The module {@code entry} is on its own, or null (a plain directory, a jar of no valid name). */
    private static @Nullable ModuleDescriptor descriptor(Path entry) {
        boolean jar =
                Files.isRegularFile(entry) && entry.getFileName().toString().endsWith(".jar");
        if (!jar && !Files.isRegularFile(entry.resolve(DESCRIPTOR + ".class"))) return null;
        try {
            Optional<ModuleReference> ref =
                    ModuleFinder.of(entry).findAll().stream().findFirst();
            return ref.map(ModuleReference::descriptor).orElse(null);
        } catch (FindException | SecurityException e) {
            return null; // left on the class path, where it was
        }
    }
}
