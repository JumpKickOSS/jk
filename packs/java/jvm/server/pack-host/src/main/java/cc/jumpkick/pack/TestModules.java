// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.ModulePath;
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
 *
 * <p>Tests that declare the module of the main sources again are that module with more in it
 * (junit-pioneer, as Gradle's guide to modular tests has it): the main classes patch it ({@code
 * --patch-module}), where they compile and where they run.
 */
final class TestModules {

    private TestModules() {}

    /** The descriptor's file name, in sources and compiled. */
    private static final String DESCRIPTOR = "module-info";

    /** How a test JVM with a test module starts: what goes on the module path, the module, the rest. */
    record Launch(
            String module,
            List<String> modulePath,
            List<String> classPath,
            List<String> patches,
            List<String> exports) {}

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
        List<String> patches = new ArrayList<>();
        for (String entry : classpath) {
            ModuleDescriptor d = descriptor(Path.of(entry));
            if (d != null && d.name().equals(testModule)) patches.add(entry);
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
                // the platform (java.sql) is the JDK's, never an entry. Main's module declared again
                // runs as under Gradle, which resolves every module it finds: junit-pioneer opens a
                // package to Jackson, which it requires static.
                if (patches.isEmpty() && r.modifiers().contains(ModuleDescriptor.Requires.Modifier.STATIC)) continue;
                if (descriptors.containsKey(r.name())) todo.add(r.name());
            }
        }
        List<String> modulePath = new ArrayList<>();
        List<String> rest = new ArrayList<>();
        Set<String> moduleEntries = new LinkedHashSet<>();
        for (String name : onPath) moduleEntries.add(entries.get(name));
        for (String entry : classpath) {
            (moduleEntries.contains(entry) ? modulePath : rest).add(entry);
            // Their classes are the module's. A resource in a package it does not open is found on the
            // class path alone, where Gradle has the resources.
            if (!patches.isEmpty() && Path.of(entry).equals(testClasses)) rest.add(entry);
        }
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
        return new Launch(testModule, modulePath, rest, patches, exports);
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
                    // What is required static is on the path and resolved by no one's requires.
                    modules.patches().isEmpty() ? modules.module() : "ALL-MODULE-PATH"));
            if (!modules.patches().isEmpty()) args.addAll(patch(modules.module(), modules.patches()));
            for (String e : modules.exports()) args.addAll(List.of("--add-exports", e));
        }
        args.add("-cp");
        args.add(String.join(Classpaths.SEPARATOR, modules != null ? modules.classPath() : classpath));
        return args;
    }

    /**
     * {@code args} of a compile of {@code sources}, patched with the entries of {@code classpath} that
     * hold the module its descriptor declares: the main classes under tests that declare it again.
     * They stay on the class path, where Zinc looks for what changed.
     */
    static List<String> patched(List<String> args, List<Path> sources, List<Path> classpath) {
        Path moduleInfo = Versions.moduleInfo(sources);
        ModulePath.Declared module = moduleInfo == null ? null : ModulePath.declared(moduleInfo);
        if (module == null) return args;
        List<String> same = new ArrayList<>();
        for (Path entry : classpath) {
            ModuleDescriptor d = descriptor(entry);
            if (d != null && d.name().equals(module.name()))
                same.add(entry.toAbsolutePath().toString());
        }
        if (same.isEmpty()) return args;
        List<String> out = new ArrayList<>(args);
        out.addAll(patch(module.name(), same));
        return out;
    }

    private static List<String> patch(String module, List<String> entries) {
        return List.of("--patch-module", module + "=" + String.join(Classpaths.SEPARATOR, entries));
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
