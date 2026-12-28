// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.discovery.ToolHealth;
import cc.jumpkick.host.Errors;
import cc.jumpkick.jdk.IntellijJdkDir;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jdk.JdkEnsure;
import cc.jumpkick.jdk.JdkHit;
import cc.jumpkick.jdk.JdkMatch;
import cc.jumpkick.jdk.JdkRegistry;
import cc.jumpkick.jdk.JdkVendor;
import cc.jumpkick.jdk.StableJdkPointer;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.TestJvm;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.wire.protocol.IdeWireModel;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Engine-hosted {@code jk ide} model math (thin-client contract): resolving the workspace, its
 * modules, external libraries (lockfile + Maven-layout jars), cross-module edges, and per-module JDK/SDK
 * handles all need the parsed models, so it runs engine-side and ships as an {@link IdeWireModel}.
 * The IDE-specific file generators are {@code cc.jumpkick.ide}, which the CLI and the engine both
 * run over this model.
 *
 * <p>The dependency <em>sync</em> is not here: {@code jk ide} syncs before it requests the model.
 *
 * <p>{@link StableJdkPointer#ensure} writes under the jk home — the engine and client share it, so
 * pointer maintenance is equally correct here at model-build time.
 */
public final class IdeOps {

    private IdeOps() {}

    /**
     * Where the model's facts come from: the host that reads the modules hands them in through
     * {@link #ideModel(Path, JkBuild, boolean, Map, Sources, Path, ProvidedJars)}.
     */
    public interface Sources {
        /** The module's own lock rows, or null when it has none. */
        @Nullable
        Lockfile lock(Path moduleDir, JkBuild module) throws IOException;

        /** The package's jar on this machine, or null when it is not there. */
        @Nullable
        Path jar(Lockfile.Artifact pkg);

        /** The package's sources jar on this machine, or null. */
        @Nullable
        Path sources(Lockfile.Artifact pkg);

        /** The home of the JDK the module compiles with. */
        Path javaHome(Path moduleDir, JkBuild module) throws IOException;

        /** The directory the build writes the module's outputs in, its {@code classes} among them. */
        Path outputs(Path moduleDir);

        /** The siblings the module depends on directly, as {@code {name, scope}} rows (main first). */
        List<String[]> siblings(Path moduleDir, JkBuild module, Map<Path, JkBuild> modules) throws IOException;
    }

    /**
     * The model of modules a host read itself ({@code modules}: directory to effective model, in
     * order; one entry for a project of its own), with their locks, jars and JDKs from {@code
     * sources}. {@code jdksDir} holds the stable JDK pointers the IDE's SDKs name (null: jk's).
     */
    public static IdeWireModel ideModel(
            Path wsRoot,
            JkBuild rootBuild,
            boolean workspace,
            Map<Path, JkBuild> modules,
            Sources sources,
            @Nullable Path jdksDir,
            ProvidedJars provided) {
        try {
            return assemble(
                    wsRoot,
                    rootBuild,
                    workspace,
                    workspace ? modules : Map.of(),
                    modules,
                    sources,
                    jdksDir,
                    provided,
                    JkStores.storeCas());
        } catch (IOException | RuntimeException e) {
            return IdeWireModel.error(Errors.text(e));
        }
    }

    private static IdeWireModel assemble(
            Path wsRoot,
            JkBuild rootBuild,
            boolean workspace,
            Map<Path, JkBuild> modules,
            Map<Path, JkBuild> allModules,
            Sources sources,
            @Nullable Path jdksDir,
            ProvidedJars provided,
            Cas cas)
            throws IOException {
        // Library definitions across every module: name → (fileName, jar, sources).
        Map<String, String[]> allLibs = new LinkedHashMap<>(); // libName → {fileName, jar, sources|null}
        Map<Path, Lockfile> locks = new LinkedHashMap<>();
        for (Map.Entry<Path, JkBuild> me : allModules.entrySet()) {
            Lockfile lock = sources.lock(me.getKey(), me.getValue());
            if (lock != null) locks.put(me.getKey(), lock);
        }
        Siblings siblings = new Siblings(modules.values());
        for (Map.Entry<Path, JkBuild> me : allModules.entrySet()) {
            collectLibDefs(locks.get(me.getKey()), me.getValue(), siblings, sources, allLibs);
        }
        // A battery's provided jars are libraries too, provided scope (test scope when only the
        // test classpaths carry them), one per jar as the lock's rows are.
        Map<Path, List<String[]>> providedEntries = new LinkedHashMap<>();
        for (Map.Entry<Path, JkBuild> me : allModules.entrySet()) {
            List<String[]> entries = new ArrayList<>();
            for (ProvidedJars.Jar jar : provided.of(me.getKey(), me.getValue())) {
                allLibs.putIfAbsent(
                        jar.name(),
                        new String[] {libFileName(jar.name()), jar.path().toString(), null});
                entries.add(new String[] {jar.name(), jar.testOnly() ? Scope.TEST.name() : Scope.PROVIDED.name()});
            }
            providedEntries.put(me.getKey(), entries);
        }

        // Per-module JDK/SDK handles.
        JdkRegistry jdkRegistry = JdkEnsure.sharedRegistry(jdksDir, null);
        StableJdkPointer pointer = jdksDir != null ? new StableJdkPointer(jdksDir) : StableJdkPointer.atDefaultRoot();
        List<String> sdkEntries = new ArrayList<>(); // "name|home|version"
        Set<String> seenSdk = new LinkedHashSet<>();
        Map<Path, String[]> sdkRefs = new LinkedHashMap<>(); // dir → {stable, sdkName, level, home, version}
        for (Map.Entry<Path, JkBuild> me : allModules.entrySet()) {
            sdkRefs.put(
                    me.getKey(),
                    sdkRefFor(me.getKey(), me.getValue(), sources, jdkRegistry, pointer, sdkEntries, seenSdk));
        }
        String[] defaultSdk =
                defaultSdkRef(wsRoot, rootBuild, sdkRefs, sources, jdkRegistry, pointer, sdkEntries, seenSdk);

        List<Path> dirs = new ArrayList<>(allModules.keySet());
        Edges edges = edges(dirs, allModules, modules, siblings, allLibs, providedEntries, locks, sources);
        ModuleColumns m = moduleColumns(dirs, allModules, sdkRefs, locks, sources);
        LibColumns libs = libColumns(allLibs);
        List<String> scalaJars = scalaJars(dirs, m.scalaVersions(), cas);

        return new IdeWireModel(
                null,
                wsRoot.toString(),
                rootBuild.project().name(),
                workspace,
                m.moduleDirs(),
                m.names(),
                m.javaReleases(),
                m.mainClasses(),
                m.classesDirs(),
                m.testClassesDirs(),
                m.jdtClassesDirs(),
                m.jdtTestClassesDirs(),
                m.genSrcDirs(),
                m.genTestSrcDirs(),
                libs.names(),
                libs.files(),
                libs.jars(),
                libs.sources(),
                edges.siblingRefs(),
                edges.libEntries(),
                edges.processorJars(),
                m.sdkStableNames(),
                m.sdkNames(),
                m.sdkLevels(),
                m.sdkHomes(),
                m.sdkVersions(),
                defaultSdk[0],
                defaultSdk[1],
                Integer.parseInt(defaultSdk[2]),
                defaultSdk[3],
                defaultSdk[4],
                sdkEntries,
                m.languages(),
                m.scalaVersions(),
                scalaJars,
                runJvmArgs(dirs, allModules),
                testJvmArgs(dirs, allModules),
                testEnv(dirs, allModules));
    }

    /**
     * {@code i|flag} rows of the flags {@code jk run} puts on each module's app JVM run from its
     * classes: its {@code [java.application] jvm-args} in the order it lists them, then a {@code -D} per
     * system property its packaging plugin runs the app with.
     */
    public static List<String> runJvmArgs(List<Path> dirs, Map<Path, JkBuild> allModules) {
        List<String> rows = new ArrayList<>();
        for (int i = 0; i < dirs.size(); i++) {
            JkBuild module = Objects.requireNonNull(allModules.get(dirs.get(i)), "module");
            for (String flag : module.applicationJvmArgs()) rows.add(i + "|" + flag);
            int row = i;
            PluginTableRegistry.packaging(module, dirs.get(i))
                    .ifPresent(shape ->
                            shape.runSystemProperties().forEach((k, v) -> rows.add(row + "|-D" + k + "=" + v)));
        }
        return rows;
    }

    /**
     * {@code i|suite|flag} rows of the flags each module's manifest gives its test JVMs: {@code
     * [test]}'s ({@link TestJvm#flags}) under the empty suite, then each declared suite's own.
     */
    public static List<String> testJvmArgs(List<Path> dirs, Map<Path, JkBuild> allModules) {
        List<String> rows = new ArrayList<>();
        for (int i = 0; i < dirs.size(); i++) {
            JkBuild module = Objects.requireNonNull(allModules.get(dirs.get(i)), "module");
            for (String flag : module.build().testJvm().flags()) if (standsAlone(flag)) rows.add(i + "||" + flag);
            for (Map.Entry<String, DeclaredSuite> suite :
                    module.build().runSuites().entrySet()) {
                for (String flag : suite.getValue().settings().forkArgs()) {
                    if (standsAlone(flag)) rows.add(i + "|" + suite.getKey() + "|" + flag);
                }
            }
        }
        return rows;
    }

    /** Whether a flag says the same without jk's test action: one that names a jar ({@code ${jar:g:a}}) does not. */
    private static boolean standsAlone(String flag) {
        return !flag.contains("${jar:");
    }

    /**
     * {@code i|suite|NAME=value} rows of the variables each module's manifest sets for its test
     * JVMs: {@code [test] env}'s ({@link TestEnv#declaredValues}) under the empty suite, then each
     * declared suite's {@code env}.
     */
    public static List<String> testEnv(List<Path> dirs, Map<Path, JkBuild> allModules) {
        List<String> rows = new ArrayList<>();
        for (int i = 0; i < dirs.size(); i++) {
            int row = i;
            Path dir = dirs.get(i);
            JkBuild module = Objects.requireNonNull(allModules.get(dir), "module");
            Path target = BuildLayout.of(dir, module).moduleTargetDir();
            TestEnv.declaredValues(module, dir, target)
                    .forEach((name, value) -> rows.add(row + "||" + name + "=" + value));
            for (Map.Entry<String, DeclaredSuite> suite :
                    module.build().runSuites().entrySet()) {
                suite.getValue()
                        .settings()
                        .env()
                        .forEach((name, value) -> rows.add(row + "|" + suite.getKey() + "|" + name + "=" + value));
            }
        }
        return rows;
    }

    /**
     * {@code i|path} rows of each Scala module's compiler closure as the store holds it — what a
     * BSP client lists as the target's Scala jars. A closure no build has fetched yet is no rows:
     * the model reads the store and never downloads a compiler.
     */
    private static List<String> scalaJars(List<Path> dirs, List<String> scalaVersions, Cas cas) {
        List<String> rows = new ArrayList<>();
        for (int i = 0; i < dirs.size(); i++) {
            String version = scalaVersions.get(i);
            if (version.isEmpty()) continue;
            for (Path jar : ScalaToolResolver.cachedClasspath(cas, version)) rows.add(i + "|" + jar);
        }
        return rows;
    }

    /** The module's language set as the wire spells it: {@code java,scala}. */
    private static String languagesOf(Path dir, JkBuild module) {
        Languages langs = Languages.resolve(module.project(), dir);
        List<String> out = new ArrayList<>(4);
        if (langs.java()) out.add("java");
        if (langs.kotlin()) out.add("kotlin");
        if (langs.groovy()) out.add("groovy");
        if (langs.scala()) out.add("scala");
        return String.join(",", out);
    }

    /**
     * The Scala compiler version a module compiles with — the lock's pin, else its exact
     * selector, else jk's default — or {@code ""} for a module that compiles no Scala.
     */
    private static String scalaVersionOf(Path dir, JkBuild module, @Nullable Lockfile lock) {
        if (!Languages.resolve(module.project(), dir).scala()) return "";
        String version = CompileToolchain.scalaVersionFor(lock, module);
        return version == null || version.isBlank() ? LanguageCompiler.SCALA.standard() : version;
    }

    /** Per-module dependency edges, external-library refs, processor jars — each row prefixed by the module index. */
    private record Edges(List<String> siblingRefs, List<String> libEntries, List<String> processorJars) {}

    private static Edges edges(
            List<Path> dirs,
            Map<Path, JkBuild> allModules,
            Map<Path, JkBuild> modules,
            Siblings siblings,
            Map<String, String[]> allLibs,
            Map<Path, List<String[]>> providedEntries,
            Map<Path, Lockfile> locks,
            Sources sources)
            throws IOException {
        List<String> siblingRefs = new ArrayList<>(); // "i|name|scope"
        List<String> libEntries = new ArrayList<>(); // "i|libName|SCOPE1,SCOPE2"
        List<String> processorJars = new ArrayList<>(); // "i|path"
        for (int i = 0; i < dirs.size(); i++) {
            Path dir = dirs.get(i);
            JkBuild module = Objects.requireNonNull(allModules.get(dir), "module");
            for (String[] mr : sources.siblings(dir, module, modules)) {
                siblingRefs.add(i + "|" + mr[0] + "|" + mr[1]);
            }
            for (String[] le : moduleLibEntries(locks.get(dir), module, siblings, allLibs)) {
                libEntries.add(i + "|" + le[0] + "|" + le[1]);
            }
            for (String[] le : providedEntries.getOrDefault(dir, List.of())) {
                libEntries.add(i + "|" + le[0] + "|" + le[1]);
            }
            for (String jar : processorLibFiles(locks.get(dir), module, siblings, allLibs)) {
                processorJars.add(i + "|" + jar);
            }
        }
        return new Edges(siblingRefs, libEntries, processorJars);
    }

    /** Per-module facts + layout paths + SDK refs, one entry per module in {@code dirs} order. */
    private record ModuleColumns(
            List<String> moduleDirs,
            List<String> names,
            List<String> javaReleases,
            List<String> mainClasses,
            List<String> classesDirs,
            List<String> testClassesDirs,
            List<String> jdtClassesDirs,
            List<String> jdtTestClassesDirs,
            List<String> genSrcDirs,
            List<String> genTestSrcDirs,
            List<String> sdkStableNames,
            List<String> sdkNames,
            List<String> sdkLevels,
            List<String> sdkHomes,
            List<String> sdkVersions,
            List<String> languages,
            List<String> scalaVersions) {
        static ModuleColumns empty() {
            return new ModuleColumns(
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>(),
                    new ArrayList<>());
        }
    }

    private static ModuleColumns moduleColumns(
            List<Path> dirs,
            Map<Path, JkBuild> allModules,
            Map<Path, String[]> sdkRefs,
            Map<Path, Lockfile> locks,
            Sources sources) {
        ModuleColumns m = ModuleColumns.empty();
        for (Path dir : dirs) {
            JkBuild module = Objects.requireNonNull(allModules.get(dir), "module");
            BuildLayout layout = BuildLayout.of(dir, module);
            m.moduleDirs().add(dir.toString());
            m.names().add(module.project().name());
            m.javaReleases().add(String.valueOf(module.project().javaRelease()));
            m.mainClasses().add(module.mainClass() == null ? "" : module.mainClass());
            Path outputs = sources.outputs(dir);
            m.classesDirs().add(outputs.resolve("classes").toString());
            m.testClassesDirs().add(outputs.resolve("test-classes").toString());
            m.jdtClassesDirs().add(layout.jdtClassesDir().toString());
            m.jdtTestClassesDirs().add(layout.jdtTestClassesDir().toString());
            m.genSrcDirs().add(layout.generatedSourcesDir("annotations").toString());
            m.genTestSrcDirs()
                    .add(layout.generatedSourcesDir("annotations", "test").toString());
            String[] sdk = Objects.requireNonNull(sdkRefs.get(dir), "sdk ref");
            m.sdkStableNames().add(sdk[0]);
            m.sdkNames().add(sdk[1]);
            m.sdkLevels().add(sdk[2]);
            m.sdkHomes().add(sdk[3]);
            m.sdkVersions().add(sdk[4]);
            m.languages().add(languagesOf(dir, module));
            m.scalaVersions().add(scalaVersionOf(dir, module, locks.get(dir)));
        }
        return m;
    }

    /** The library table as columns: name, file name, jar, sources ("" when none). */
    private record LibColumns(List<String> names, List<String> files, List<String> jars, List<String> sources) {}

    private static LibColumns libColumns(Map<String, String[]> allLibs) {
        LibColumns libs = new LibColumns(new ArrayList<>(), new ArrayList<>(), new ArrayList<>(), new ArrayList<>());
        for (Map.Entry<String, String[]> e : allLibs.entrySet()) {
            libs.names().add(e.getKey());
            libs.files().add(e.getValue()[0]);
            libs.jars().add(e.getValue()[1]);
            libs.sources().add(e.getValue()[2] == null ? "" : e.getValue()[2]);
        }
        return libs;
    }

    // =========================================================================
    // JDK / SDK resolution
    // =========================================================================

    /**
     * Resolve a module's stable SDK handle as {@code {stableName, sdkName, languageLevel, javaHome,
     * version}}. The SDK is the JDK the build compiles the module with ({@link
     * JavaHomes#resolveJavaHome}), so {@code [java] version = 17} under a host JDK 25 is the JDK 25 SDK at
     * language level 17. Ensures the {@link StableJdkPointer} and queues a {@code name|home|version}
     * SDK entry once per SDK.
     */
    private static String[] sdkRefFor(
            Path moduleDir,
            JkBuild module,
            Sources sources,
            JdkRegistry registry,
            StableJdkPointer pointer,
            List<String> sdkEntries,
            Set<String> seen)
            throws IOException {
        Path home = sources.javaHome(moduleDir, module);
        Optional<JdkHit> hit = JdkMatch.hitFor(home, registry.listHits());
        JdkVendor v = hit.map(JdkHit::vendor).orElseGet(() -> JdkVendor.fromRelease(home));
        String vendor = v.jbPrefix().orElse(v.vendor().toLowerCase(Locale.ROOT));
        int major = JavaHomes.featureVersion(home);
        String version =
                hit.map(JdkHit::version).or(() -> ToolHealth.javaVersion(home)).orElse(String.valueOf(major));

        String stableName = vendor + "-" + major;
        String sdkName = "jk-" + stableName;
        if (seen.add(sdkName)) {
            pointer.ensureMovingAside(stableName, IntellijJdkDir.installDirOf(home));
            sdkEntries.add(sdkName + "|" + pointer.javaHome(stableName) + "|" + version);
        }
        int langLevel = module.project().javaRelease() > 0 ? module.project().javaRelease() : major;
        return new String[] {
            stableName,
            sdkName,
            String.valueOf(langLevel),
            pointer.javaHome(stableName).toString(),
            version
        };
    }

    /** The project-default SDK: the root module's, else the JDK the build resolves at the workspace root. */
    private static String[] defaultSdkRef(
            Path wsRoot,
            JkBuild root,
            Map<Path, String[]> sdkRefs,
            Sources sources,
            JdkRegistry registry,
            StableJdkPointer pointer,
            List<String> sdkEntries,
            Set<String> seen)
            throws IOException {
        String[] rootRef = sdkRefs.get(wsRoot);
        if (rootRef != null) return rootRef;
        return sdkRefFor(wsRoot, root, sources, registry, pointer, sdkEntries, seen);
    }

    // =========================================================================
    // Library collection
    // =========================================================================

    /**
     * Collect all external (non-workspace) dep library definitions for one module as {@code
     * libName → {fileName, jarPath, sourcesPath|null}}. {@code sync} fetches missing JARs
     * in-line, for callers with no hosted workspace sync in front of them.
     */
    private static void collectLibDefs(
            @Nullable Lockfile lock,
            JkBuild module,
            Siblings siblings,
            Sources sources,
            Map<String, String[]> allLibs) {
        if (lock == null) return;
        Set<String> siblingCoords = siblings.of(module);

        for (Lockfile.Artifact pkg : lock.artifacts()) {
            if (pkg.checksum() == null) continue; // path/git dep
            if (isSibling(siblingCoords, pkg)) continue; // workspace sibling → module dep
            if (allLibs.containsKey(pkg.name() + ":" + pkg.version())) continue;

            if (pkg.name().indexOf(':') < 0) continue;

            Path jar = sources.jar(pkg);
            if (jar == null) continue; // not yet synced / non-Maven dep

            // Whatever `jk sync -s` (or ~/.m2) holds for this row, pinned or not.
            Path sourcesPath = sources.sources(pkg);

            String libName = pkg.name() + ":" + pkg.version();
            allLibs.put(libName, new String[] {
                libFileName(libName), jar.toString(), sourcesPath == null ? null : sourcesPath.toString()
            });
        }
    }

    // =========================================================================
    // Per-module dependency lists
    // =========================================================================

    /** External library references for one module as {@code {libName, "MAIN,TEST"}} — processor-only deps excluded. */
    private static List<String[]> moduleLibEntries(
            @Nullable Lockfile lock, @Nullable JkBuild module, Siblings siblings, Map<String, String[]> allLibs) {
        if (lock == null) return List.of();
        Set<String> siblingCoords = siblings.of(module);

        List<String[]> result = new ArrayList<>();
        for (Lockfile.Artifact pkg : lock.artifacts()) {
            if (pkg.checksum() == null) continue;
            if (isSibling(siblingCoords, pkg)) continue;
            // Processor-only deps belong on the annotation-processor path, not the compile classpath.
            if (processorOnly(pkg.scopes())) continue;
            String libName = pkg.name() + ":" + pkg.version();
            if (!allLibs.containsKey(libName)) continue;
            StringBuilder scopes = new StringBuilder();
            for (Scope s : pkg.scopes()) {
                if (scopes.length() > 0) scopes.append(',');
                scopes.append(s.name());
            }
            result.add(new String[] {libName, scopes.toString()});
        }
        return result;
    }

    /** The processor-scoped dependency JARs of a module — fed into the IDE's annotation-processing config. */
    private static List<String> processorLibFiles(
            @Nullable Lockfile lock, @Nullable JkBuild module, Siblings siblings, Map<String, String[]> allLibs) {
        if (lock == null) return List.of();
        Set<String> siblingCoords = siblings.of(module);
        List<String> out = new ArrayList<>();
        for (Lockfile.Artifact pkg : lock.artifacts()) {
            if (pkg.checksum() == null) continue;
            if (isSibling(siblingCoords, pkg)) continue;
            if (!pkg.inAnyScope(EnumSet.of(Scope.PROCESSOR, Scope.TEST_PROCESSOR))) continue;
            String[] def = allLibs.get(pkg.name() + ":" + pkg.version());
            if (def != null && def[1] != null) out.add(def[1]);
        }
        return out;
    }

    /** True when a processor scope is the only classpath-relevant one on a package. */
    private static boolean processorOnly(List<Scope> scopes) {
        if (!scopes.contains(Scope.PROCESSOR) && !scopes.contains(Scope.TEST_PROCESSOR)) return false;
        for (Scope s : scopes) {
            if (s == Scope.MAIN || s == Scope.EXPORT || s == Scope.PROVIDED || s == Scope.RUNTIME || s == Scope.TEST) {
                return false;
            }
        }
        return true;
    }

    /**
     * Lock rows are keyed by full package id ({@code g:a:type:classifier}) while sibling coords
     * are plain {@code group:artifact} — a raw contains(name()) never matches.
     */
    public static boolean isSibling(Set<String> siblingCoords, Lockfile.Artifact pkg) {
        return siblingCoords.contains(pkg.name())
                || siblingCoords.contains(pkg.moduleGroup() + ":" + pkg.moduleArtifact());
    }

    /** Each module's siblings by coordinate, worked out once for the export and not once per module and use. */
    private static final class Siblings {
        private final Map<String, Integer> modules = new HashMap<>();

        Siblings(Collection<JkBuild> all) {
            for (JkBuild m : all) modules.merge(coordinate(m), 1, Integer::sum);
        }

        /** The coordinates of every module but {@code module}; its own too when another has it. */
        Set<String> of(@Nullable JkBuild module) {
            String own = module == null ? null : coordinate(module);
            if (own == null || modules.getOrDefault(own, 0) != 1) return modules.keySet();
            Set<String> out = new HashSet<>(modules.keySet());
            out.remove(own);
            return out;
        }

        private static String coordinate(JkBuild m) {
            return m.project().group() + ":" + m.project().name();
        }
    }

    /** Library filename (no extension). Replaces non-safe chars with underscores. */
    private static String libFileName(String libName) {
        return libName.replace(':', '_').replace('.', '_').replaceAll("[^A-Za-z0-9._-]", "_");
    }
}
