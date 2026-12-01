// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.ModuleDescriptors;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import java.io.IOException;
import java.lang.module.ModuleDescriptor;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The JVM modules a carried plugin's manifest asks of the member's test JVMs and of {@code jk run}
 * ({@code [contribute.jvm-modules]}: JavaFX's OpenJFX modules), as jk's {@code JvmModulePath}
 * gives them: every runtime jar whose {@code module-info} names a module under the contributed
 * prefix joins the module path, and the named modules are added ({@code --add-modules}). The jars
 * stay on the classpath too, where the application loader defers their packages to the named
 * modules; automatic modules never join. Which jars those are is known only once they are fetched,
 * so the plan carries the contribution ({@link #spec}) and the worker reads the jars: the test run
 * from the classpath it launches ({@link #testArgs}), {@code jk run}'s launch layout by laying the
 * jars into a {@code modules/} directory beside {@code lib/} ({@link #layOut}), which the program's
 * arguments name ({@link #runArgs}), so a cached layout runs from wherever it is restored.
 */
final class JvmModules {

    private JvmModules() {}

    /** The output of {@code jk run}'s launch layout that holds the module-path jars. */
    static final String OUTPUT = "modules";

    /** The spec key the contribution rides under, in a test action's spec and the launch's. */
    static final String SPEC = "jvmModules";

    /** One contribution: the module-name prefix that selects jars, and the modules to add. */
    record Use(String prefix, List<String> add) {}

    /** The contributions of {@code b}'s carried plugins at {@code dir}, in manifest order; empty when none. */
    static List<Use> of(JkBuild b, Path dir) {
        if (!Plugins.anyActive(b, dir)) return List.of();
        List<Use> out = new ArrayList<>();
        for (PluginContributions.JvmModuleUse u : PluginContributions.jvmModules(b, dir)) {
            out.add(new Use(u.modulePrefix(), u.addModules()));
        }
        return out;
    }

    /**
     * Whether {@code m}'s carried plugin shapes how it runs with JVM modules, which an artifact
     * that starts it some other way ({@code what}: the OCI image's {@code java -cp}, a native image)
     * would not give it: then the artifact is refused with an error naming the table, never built
     * to fail at start.
     */
    static boolean refused(Members.Member m, String what, List<Object> diags) {
        String table = table(m.build(), m.dir());
        if (table == null) return false;
        diags.add(J.obj(
                "severity", "error",
                "code", "java:unsupported",
                "message",
                        m.name() + ": not built: the " + what + " of a [" + table + "] application would start it"
                                + " without the modules [" + table + "] puts on the module path, which the Java pack"
                                + " does not give it yet"));
        return true;
    }

    /** The table of the first carried plugin active on {@code b} that contributes JVM modules, or null. */
    static @Nullable String table(JkBuild b, Path dir) {
        if (!Plugins.anyActive(b, dir)) return null;
        for (ActivePlugin a : ActivePlugins.of(b, dir)) {
            if (Plugins.carries(a.manifest().id())
                    && a.manifest().contributions().jvmModules() != null) {
                return a.manifest().table();
            }
        }
        return null;
    }

    /** The contributions as a spec value, or null when there are none. */
    static @Nullable List<Object> spec(List<Use> uses) {
        if (uses.isEmpty()) return null;
        List<Object> out = new ArrayList<>();
        for (Use u : uses) out.add(J.obj("prefix", u.prefix(), "add", new ArrayList<Object>(u.add())));
        return out;
    }

    /** The contributions of {@code b} at {@code dir} as a key part, or null when there are none. */
    static @Nullable String token(JkBuild b, Path dir) {
        List<Object> spec = spec(of(b, dir));
        return spec == null ? null : MiniJson.write(spec);
    }

    /** The contributions a spec carries ({@link #spec}). */
    static List<Use> read(Map<String, Object> spec) {
        List<Use> out = new ArrayList<>();
        for (Map<String, Object> m : J.maps(spec, SPEC)) out.add(new Use(J.str(m, "prefix", ""), J.strs(m, "add")));
        return out;
    }

    /** The jars of {@code jars} that join the module path under {@code uses}, in classpath order. */
    static List<Path> modulePath(List<Use> uses, Collection<Path> jars) {
        Set<Path> out = new LinkedHashSet<>();
        for (Path jar : jars) {
            String name = explicitModule(jar);
            if (name == null) continue;
            for (Use u : uses) {
                if (!u.prefix().isEmpty() && name.startsWith(u.prefix())) out.add(jar);
            }
        }
        return new ArrayList<>(out);
    }

    /** The modules {@code uses} add, each once, in order. */
    static List<String> added(List<Use> uses) {
        Set<String> out = new LinkedHashSet<>();
        for (Use u : uses) out.addAll(u.add());
        return new ArrayList<>(out);
    }

    /**
     * A test JVM's {@code --module-path} and {@code --add-modules} for its classpath {@code cp}
     * under the spec's contributions; none when no jar joins (as jk's launcher gives none).
     */
    static List<String> testArgs(Map<String, Object> spec, Collection<String> cp) {
        List<Use> uses = read(spec);
        if (uses.isEmpty()) return List.of();
        List<Path> jars = new ArrayList<>();
        for (String e : cp) jars.add(Path.of(e));
        List<Path> mp = modulePath(uses, jars);
        if (mp.isEmpty()) return List.of();
        List<String> out = new ArrayList<>(List.of("--module-path", Classpaths.join(mp)));
        List<String> add = added(uses);
        if (!add.isEmpty()) out.addAll(List.of("--add-modules", String.join(",", add)));
        return out;
    }

    /**
     * {@code jk run}'s arguments ahead of {@code -jar}: the launch layout's {@code modules/}
     * directory as the module path and the added modules. A directory on the module path holds
     * only the jars {@link #layOut} put there, every one an explicit module.
     */
    static List<Object> runArgs(List<Use> uses) {
        if (uses.isEmpty()) return List.of();
        List<Object> out = new ArrayList<>(List.of("--module-path", "${output:" + OUTPUT + "}"));
        List<String> add = added(uses);
        if (!add.isEmpty()) out.addAll(List.of("--add-modules", String.join(",", add)));
        return out;
    }

    /**
     * The launch layout's module-path jars: each jar of {@code lib} (named {@code names}) that joins
     * the module path, copied into the action's {@code modules/} output. A contribution no jar
     * answers fails the layout, naming the prefix: {@code jk run} would only fail later, saying the
     * modules are missing.
     */
    static @Nullable String layOut(PackWorkerMain.Exec x, Map<String, Object> spec, Path lib, List<String> names)
            throws IOException {
        Path modules = x.optionalOutput(OUTPUT);
        List<Use> uses = read(spec);
        if (modules == null || uses.isEmpty()) return null;
        Files.createDirectories(modules);
        List<Path> jars = new ArrayList<>();
        for (String n : names) jars.add(lib.resolve(n));
        List<Path> mp = modulePath(uses, jars);
        if (mp.isEmpty()) {
            List<String> prefixes = new ArrayList<>();
            for (Use u : uses) prefixes.add(u.prefix() + "*");
            return "no runtime jar declares a module named " + String.join(" or ", prefixes)
                    + " for the module path; add the dependencies that hold them";
        }
        for (Path jar : mp) {
            Files.copy(jar, modules.resolve(jar.getFileName().toString()), StandardCopyOption.REPLACE_EXISTING);
        }
        return null;
    }

    /** The module a jar declares in its {@code module-info}, or null for a plain or automatic one. */
    static @Nullable String explicitModule(Path jar) {
        if (!Files.isRegularFile(jar) || !jar.getFileName().toString().endsWith(".jar")) return null;
        ModuleDescriptor d = ModuleDescriptors.ofJar(jar);
        return d == null || d.isAutomatic() ? null : d.name();
    }
}
