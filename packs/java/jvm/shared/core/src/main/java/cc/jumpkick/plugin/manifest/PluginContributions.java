// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.function.BiFunction;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * Evaluates declarative plugin contributions (platforms, compiler args, Kotlin plugins) against
 * one project. No plugin code runs; contributes only when the owned table is present and
 * optional conditions hold.
 */
public final class PluginContributions {

    private PluginContributions() {}

    /** A parse-time platform (BOM) injection: the module plus its exact version pin. */
    public record PlatformDep(String module, String version) {}

    /** A platform BOM a plugin's table implies: the module, its version and the table that brought it. */
    public record ImpliedPlatform(String module, String version, String table) {}

    /** A compile-time Kotlin compiler plugin: BTA id, jar coordinate pieces, plugin options. */
    public record KotlinPluginUse(String id, String group, String artifact, String version, List<String> options) {}

    /**
     * The platform dependencies every present plugin contributes — evaluated at parse time
     * (before resolution; the manifest loader already rejected classpath-has conditions here).
     */
    public static List<ImpliedPlatform> platformDependencies(
            Project project, boolean nativeDeclared, Map<String, PluginConfig> pluginConfigs) {
        return platformDependencies(project, nativeDeclared, pluginConfigs, PluginTableRegistry.manifests());
    }

    /** As above against an explicit manifest set (the parser passes built-ins + resolved third-party). */
    public static List<ImpliedPlatform> platformDependencies(
            Project project,
            boolean nativeDeclared,
            Map<String, PluginConfig> pluginConfigs,
            List<PluginDescriptor> manifests) {
        List<ImpliedPlatform> out = new ArrayList<>();
        for (var c : holding(
                manifests,
                pluginConfigs,
                new Conditions(project, nativeDeclared, null),
                PluginDescriptor.Contributions::platformDependencies,
                PluginDescriptor.PlatformDependency::when)) {
            String coordinate = Interpolation.resolve(c.entry().coordinate(), c.config(), project, null);
            PlatformDep split = splitCoordinate(coordinate, c.manifest().id());
            out.add(new ImpliedPlatform(
                    split.module(), split.version(), c.manifest().table()));
        }
        return out;
    }

    /**
     * The {@code [contribute.test-system-properties]} of every plugin whose table the module
     * declares, in manifest order; the first plugin to name a key keeps it. The parse folds them
     * under the module's own {@code [test]} settings.
     */
    public static Map<String, String> testSystemProperties(
            Map<String, PluginConfig> pluginConfigs, List<PluginDescriptor> manifests) {
        Map<String, String> out = new LinkedHashMap<>();
        for (Active plugin : active(manifests, pluginConfigs)) {
            plugin.manifest().contributions().testSystemProperties().forEach(out::putIfAbsent);
        }
        return out;
    }

    /**
     * The table of the first plugin whose {@code [contribute.lib-dir]} holds for the module, or
     * null when none does: that plugin's table gives the module the lib-dir layout by default.
     */
    public static @Nullable String libDirImpliedBy(
            Project project,
            boolean nativeDeclared,
            Map<String, PluginConfig> pluginConfigs,
            List<PluginDescriptor> manifests) {
        List<Contributed<PluginDescriptor.LibDir>> implied = holding(
                manifests,
                pluginConfigs,
                new Conditions(project, nativeDeclared, null),
                contributions -> contributions.libDir() == null ? List.of() : List.of(contributions.libDir()),
                PluginDescriptor.LibDir::when);
        return implied.isEmpty() ? null : implied.getFirst().manifest().table();
    }

    /** One plugin's {@code [contribute.jvm-modules]}, resolved: the module-name prefix and the modules to add. */
    public record JvmModuleUse(String modulePrefix, List<String> addModules) {}

    /** The {@code [contribute.jvm-modules]} of every plugin whose table {@code build} carries, in manifest order. */
    public static List<JvmModuleUse> jvmModules(JkBuild build, @Nullable Path moduleDir) {
        List<JvmModuleUse> out = new ArrayList<>();
        for (Active plugin : active(build, moduleDir)) {
            PluginDescriptor.JvmModules mods = plugin.manifest().contributions().jvmModules();
            if (mods == null) continue;
            List<String> add = new ArrayList<>();
            for (String m : Interpolation.resolveAll(mods.addModules(), plugin.config(), build.project(), null, null)) {
                for (String one : m.split(",")) {
                    if (!one.isBlank()) add.add(one.trim());
                }
            }
            out.add(new JvmModuleUse(mods.modulePrefix(), List.copyOf(add)));
        }
        return out;
    }

    /** The javac args every present plugin contributes, conditions evaluated against {@code classpathModules}. */
    public static List<String> javacArgs(JkBuild build, @Nullable Path moduleDir, Set<String> classpathModules) {
        return compilerArgs(build, moduleDir, classpathModules, PluginDescriptor.CompilerArgs::javac);
    }

    /** The kotlinc args every present plugin contributes. */
    public static List<String> kotlinArgs(JkBuild build, @Nullable Path moduleDir, Set<String> classpathModules) {
        return compilerArgs(build, moduleDir, classpathModules, PluginDescriptor.CompilerArgs::kotlin);
    }

    /** The groovyc args every present plugin contributes (e.g. grails' {@code --parameters}). */
    public static List<String> groovyArgs(JkBuild build, @Nullable Path moduleDir, Set<String> classpathModules) {
        return compilerArgs(build, moduleDir, classpathModules, PluginDescriptor.CompilerArgs::groovy);
    }

    /**
     * One resolved plugin-contributed module input root: relative dir, resource/source kind, and
     * whether the plugin generates its files (never formatted).
     */
    public record SourceRoot(String dir, boolean resource, boolean generated) {}

    /**
     * The active plugins' {@code [[contribute.source-roots]]} entries with conditions evaluated —
     * module-relative dirs that join the module's roots (compile inputs, resource copy, IDE/BSP,
     * fingerprints) exactly like the conventional layout dirs. Evaluated before resolution
     * (classpath-has was rejected at manifest load).
     */
    public static List<SourceRoot> sourceRoots(JkBuild build, @Nullable Path moduleDir) {
        List<SourceRoot> out = new ArrayList<>();
        for (var c : holding(
                build,
                moduleDir,
                null,
                PluginDescriptor.Contributions::sourceRoots,
                PluginDescriptor.SourceRoot::when)) {
            out.add(new SourceRoot(
                    c.entry().dir(), c.entry().resource(), c.entry().generated()));
        }
        return out;
    }

    /**
     * The KSP processor options ({@code key=value}) every present plugin contributes — handed to
     * the KSP round as {@code -processor-options} (Hilt's superclass-validation toggle et al.).
     */
    public static List<String> kspOptions(JkBuild build, @Nullable Path moduleDir, Set<String> classpathModules) {
        return compilerArgs(build, moduleDir, classpathModules, PluginDescriptor.CompilerArgs::ksp);
    }

    /**
     * The Kotlin compiler plugins every present plugin contributes. {@code kotlinVersion} feeds
     * {@code ${kotlin.version}} so plugin jars stay lockstep with the compiler actually used.
     */
    public static List<KotlinPluginUse> kotlinPlugins(
            JkBuild build, @Nullable Path moduleDir, String kotlinVersion, Set<String> classpathModules) {
        List<KotlinPluginUse> out = new ArrayList<>();
        for (var contributed : holding(
                build,
                moduleDir,
                classpathModules,
                PluginDescriptor.Contributions::kotlinPlugins,
                PluginDescriptor.KotlinPlugin::when)) {
            PluginDescriptor.KotlinPlugin plugin = contributed.entry();
            PluginConfig config = contributed.config();
            String coordinate = Interpolation.resolve(plugin.coordinate(), config, build.project(), kotlinVersion);
            PlatformDep c = splitCoordinate(coordinate, contributed.manifest().id());
            int colon = c.module().indexOf(':');
            List<String> options = new ArrayList<>(plugin.options().size());
            for (String opt : plugin.options()) {
                options.add(Interpolation.resolve(opt, config, build.project(), kotlinVersion));
            }
            out.add(new KotlinPluginUse(
                    plugin.id(),
                    c.module().substring(0, colon),
                    c.module().substring(colon + 1),
                    c.version(),
                    options));
        }
        return out;
    }

    private static List<String> compilerArgs(
            JkBuild build,
            @Nullable Path moduleDir,
            Set<String> classpathModules,
            Function<PluginDescriptor.CompilerArgs, List<String>> lane) {
        List<String> out = new ArrayList<>();
        for (var c : holding(
                build,
                moduleDir,
                classpathModules,
                PluginDescriptor.Contributions::compilerArgs,
                PluginDescriptor.CompilerArgs::when)) {
            for (String arg : lane.apply(c.entry())) {
                out.add(Interpolation.resolve(arg, c.config(), build.project(), null));
            }
        }
        return out;
    }

    /**
     * The {@code native-image} arguments the active plugins contribute, in declaration order.
     *
     * <p>Mostly class-initialization policy: which types may be initialized while the image is
     * built. Reachability metadata does not express it and static analysis cannot infer it, so
     * without this a framework application fails one class at a time and the user reassembles a
     * list their framework's own build plugin already knows.
     *
     * <p>The caller places these before {@code [java.native] args} so a user can override.
     */
    public static List<String> nativeArgs(JkBuild build, Path moduleDir) {
        List<String> out = new ArrayList<>();
        for (var c : holding(
                build,
                moduleDir,
                null,
                PluginDescriptor.Contributions::nativeArgs,
                PluginDescriptor.NativeArgs::when)) {
            for (String arg : c.entry().args()) {
                out.add(Interpolation.resolve(arg, c.config(), build.project(), null));
            }
        }
        return out;
    }

    /** Whether an active plugin has the image embed the application's own resources ({@code application-resources}). */
    public static boolean nativeApplicationResources(JkBuild build, Path moduleDir) {
        return holding(
                        build,
                        moduleDir,
                        null,
                        PluginDescriptor.Contributions::nativeArgs,
                        PluginDescriptor.NativeArgs::when)
                .stream()
                .anyMatch(c -> c.entry().applicationResources());
    }

    /**
     * One annotation processor an active plugin appends to the processor path: the closure {@code
     * jk lock} pins for its coordinate, and whether compile-main and compile-test run it.
     */
    public record ProcessorDep(StepDep closure, boolean main, boolean test) {}

    /**
     * The active plugins' {@code [[contribute.processor-dependency]]} entries with conditions
     * evaluated against {@code classpathModules} (the lock's {@code group:artifact} names) and
     * coordinates interpolated, each a transitive tool closure. A {@code ${config.<key>}} the
     * plugin's platform reads is the version the lock pinned ({@link #toolConfig}). An entry whose
     * {@code group:artifact} the module declares itself is left to the module's declaration: in
     * {@code [java.processor-dependencies]} for both compiles, in {@code [java.test-processor-dependencies]}
     * for compile-test.
     */
    public static List<ProcessorDep> processorDependencies(
            JkBuild build, @Nullable Path moduleDir, Map<String, String> platformPins, Set<String> classpathModules) {
        List<ProcessorDep> out = new ArrayList<>();
        Set<String> declaredMain = declaredModules(build, Scope.PROCESSOR);
        Set<String> declaredTest = declaredModules(build, Scope.TEST_PROCESSOR);
        for (var c : holding(
                PluginTableRegistry.manifestsFor(moduleDir, build.plugins()),
                build.pluginConfigs(),
                Conditions.of(build, classpathModules),
                PluginDescriptor.Contributions::processorDependencies,
                PluginDescriptor.ProcessorDependency::when,
                (manifest, declared) -> toolConfig(manifest, declared, build, platformPins))) {
            PluginDescriptor.ProcessorDependency pd = c.entry();
            String coordinate = Interpolation.resolve(pd.coordinate(), c.config(), build.project(), null);
            PlatformDep split = splitCoordinate(coordinate, c.manifest().id());
            boolean main = pd.main() && !declaredMain.contains(split.module());
            boolean test =
                    pd.test() && !declaredMain.contains(split.module()) && !declaredTest.contains(split.module());
            if (!main && !test) continue;
            out.add(new ProcessorDep(new StepDep(split.module(), coordinate, true, null, null), main, test));
        }
        return out;
    }

    /** The closures of {@link #processorDependencies}: what {@code jk lock} pins for them. */
    public static List<StepDep> processorClosures(
            JkBuild build, @Nullable Path moduleDir, Map<String, String> platformPins, Set<String> classpathModules) {
        List<StepDep> out = new ArrayList<>();
        for (ProcessorDep dep : processorDependencies(build, moduleDir, platformPins, classpathModules)) {
            out.add(dep.closure());
        }
        return out;
    }

    private static Set<String> declaredModules(JkBuild build, Scope scope) {
        Set<String> out = new LinkedHashSet<>();
        for (Dependency dep : build.dependencies().of(scope)) out.add(dep.module());
        return out;
    }

    /** One resolved packager-dependency: fetch {@code module:version}, hand it over as {@code artifact}. */
    public record PackagerDep(String artifact, String module, String version) {}

    /**
     * One tool an active plugin fetches, as this host or a locked platform resolves it — a Maven
     * coordinate or a URL: what a {@code [[tool]]} row pins. {@code host} marks this machine's.
     */
    public record LockedTool(String id, boolean host) {}

    /**
     * Every coordinate the active plugins fetch as one Maven artifact — the step, command and
     * packager lanes — on this host and on each {@link Interpolation.Host#LOCKED} platform.
     */
    public static List<LockedTool> lockedArtifacts(JkBuild build, Path moduleDir, Map<String, String> platformPins) {
        List<LockedTool> out = new ArrayList<>();
        for (StepDep tool : toolLanes(build, moduleDir, platformPins)) {
            if (!tool.isPinnedArtifact()) continue;
            for (String spec : tool.lockedCoordinates()) {
                out.add(new LockedTool(spec, spec.equals(tool.coordinateSpec())));
            }
        }
        for (PackagerDep dep : packagerDependencies(build, moduleDir, platformPins)) {
            out.add(new LockedTool(dep.module() + ":" + dep.version(), true));
        }
        return out;
    }

    /** Every URL the active plugins fetch a file from, on this host and on each locked platform. */
    public static List<LockedTool> lockedUrls(JkBuild build, Path moduleDir, Map<String, String> platformPins) {
        List<LockedTool> out = new ArrayList<>();
        for (StepDep tool : toolLanes(build, moduleDir, platformPins)) {
            for (String url : tool.lockedUrls()) out.add(new LockedTool(url, url.equals(tool.url())));
        }
        return out;
    }

    /** Every tool the active plugins fetch as a runtime closure ({@code transitive}): what closure rows pin. */
    public static List<StepDep> closureTools(JkBuild build, Path moduleDir, Map<String, String> platformPins) {
        List<StepDep> out = new ArrayList<>();
        for (StepDep tool : toolLanes(build, moduleDir, platformPins)) {
            if (tool.isClosure()) out.add(tool);
        }
        return out;
    }

    /**
     * One closure an active plugin resolves for the lock ({@code [[contribute.lock-closure]]}): the
     * plugin's manifest and the closure's name.
     */
    public record LockClosureDep(PluginDescriptor manifest, PluginDescriptor.LockClosure closure) {

        /** The closure's name, unique within its plugin. */
        public String name() {
            return closure.name();
        }

        /** {@code <plugin>/<name>}: what the lock row is {@code resolved-by}. */
        public String resolvedBy() {
            return manifest.id() + "/" + closure.name();
        }
    }

    /**
     * The closures the module's active plugins resolve for the lock, in plugin order. Manifest data
     * alone: a module whose plugins declare none answers empty without forking anything.
     */
    public static List<LockClosureDep> lockClosures(JkBuild build, @Nullable Path moduleDir) {
        List<LockClosureDep> out = new ArrayList<>();
        for (Active plugin : active(build, moduleDir)) {
            for (PluginDescriptor.LockClosure closure :
                    plugin.manifest().contributions().lockClosures()) {
                out.add(new LockClosureDep(plugin.manifest(), closure));
            }
        }
        return out;
    }

    /** The step lane, then the command lane. */
    private static List<StepDep> toolLanes(JkBuild build, Path moduleDir, Map<String, String> platformPins) {
        List<StepDep> tools = new ArrayList<>(stepDependencies(build, moduleDir, platformPins));
        tools.addAll(commandDependencies(build, moduleDir, platformPins));
        return tools;
    }

    /**
     * One resolved step-dependency, handed to the step as {@code artifact}: a Maven coordinate
     * spec ({@code group:artifact:version[:classifier]}, {@code transitive} = the runtime closure),
     * a provisioned SDK component ({@code sdkComponent}/{@code sdkPath}), or a file at an http(s)
     * {@code url} the engine fetches once into the store. {@code unpack} hands a fetched zip over as
     * its unpacked directory.
     *
     * <p>{@code managedBy} / {@code with} mirror the manifest: BOM-aligned multi-root tool graphs.
     * {@code forSteps} names the steps or packagers that read the tool; empty means all of them.
     * {@code hostVariants} is the coordinate (or URL) as each {@link Interpolation.Host#LOCKED}
     * platform resolves it when the manifest's names {@code ${host.os}} or {@code ${host.os-arch}},
     * deduped; empty when it is the same on every host.
     */
    public record StepDep(
            String artifact,
            @Nullable String coordinateSpec,
            boolean transitive,
            @Nullable String sdkComponent,
            @Nullable String sdkPath,
            @Nullable String managedBy,
            List<String> with,
            List<String> forSteps,
            @Nullable String url,
            boolean unpack,
            List<String> unpackInclude,
            List<String> hostVariants) {

        public StepDep {
            with = with == null ? List.of() : List.copyOf(with);
            forSteps = forSteps == null ? List.of() : List.copyOf(forSteps);
            unpackInclude = unpackInclude == null ? List.of() : List.copyOf(unpackInclude);
            hostVariants = hostVariants == null ? List.of() : List.copyOf(hostVariants);
        }

        public StepDep(String artifact, @Nullable String coordinateSpec) {
            this(
                    artifact,
                    coordinateSpec,
                    false,
                    null,
                    null,
                    null,
                    List.of(),
                    List.of(),
                    null,
                    false,
                    List.of(),
                    List.of());
        }

        public StepDep(
                String artifact,
                @Nullable String coordinateSpec,
                boolean transitive,
                @Nullable String sdkComponent,
                @Nullable String sdkPath) {
            this(
                    artifact,
                    coordinateSpec,
                    transitive,
                    sdkComponent,
                    sdkPath,
                    null,
                    List.of(),
                    List.of(),
                    null,
                    false,
                    List.of(),
                    List.of());
        }

        /** This dependency extracting only the entries {@code globs} name. */
        public StepDep withUnpackInclude(List<String> globs) {
            return new StepDep(
                    artifact,
                    coordinateSpec,
                    transitive,
                    sdkComponent,
                    sdkPath,
                    managedBy,
                    with,
                    forSteps,
                    url,
                    unpack,
                    globs,
                    hostVariants);
        }

        /**
         * A file at {@code url}, handed to the steps {@code forSteps} name as {@code artifact};
         * {@code hostVariants} as for a coordinate.
         */
        public static StepDep atUrl(
                String artifact, String url, List<String> forSteps, boolean unpack, List<String> hostVariants) {
            return new StepDep(
                    artifact, null, false, null, null, null, List.of(), forSteps, url, unpack, List.of(), hostVariants);
        }

        /**
         * True for a tool fetched as one Maven artifact by coordinate. A closure, an SDK component
         * and a URL file are pinned otherwise.
         */
        public boolean isPinnedArtifact() {
            return coordinateSpec != null && !transitive && sdkComponent == null && url == null;
        }

        /** True for a tool fetched as the runtime closure of its coordinate (and {@code with}). */
        public boolean isClosure() {
            return coordinateSpec != null && transitive && sdkComponent == null && url == null;
        }

        /** {@code managedBy}, or null when it names no BOM. */
        public @Nullable String managedBySpec() {
            return managedBy == null || managedBy.isBlank() ? null : managedBy;
        }

        /** Every coordinate this tool takes on a locked platform or this host: what the lock pins. */
        public List<String> lockedCoordinates() {
            return coordinateSpec == null ? List.of() : withHostVariants(coordinateSpec);
        }

        /** Every URL this file takes on a locked platform or this host: what the lock pins. */
        public List<String> lockedUrls() {
            return url == null ? List.of() : withHostVariants(url);
        }

        private List<String> withHostVariants(String hosts) {
            if (hostVariants.isEmpty()) return List.of(hosts);
            List<String> out = new ArrayList<>(hostVariants);
            if (!out.contains(hosts)) out.add(hosts);
            return out;
        }

        /** True when {@code consumer} — a step or packager name — receives this tool. */
        public boolean reaches(String consumer) {
            return forSteps.isEmpty() || forSteps.contains(consumer);
        }
    }

    /**
     * The active plugins' {@code [[contribute.step-dependency]]} entries with conditions evaluated
     * and coordinates interpolated — the engine fetches these into the cache (never into the
     * project's dependency graph) and hands them to the step worker by name. This lane, and only
     * this lane, is rendered into step and packager action keys. {@code platformPins} is the
     * lock's {@link cc.jumpkick.lock.Lockfile#platformPins()} — see {@link #toolConfig}.
     */
    public static List<StepDep> stepDependencies(
            JkBuild build, @Nullable Path moduleDir, Map<String, String> platformPins) {
        return toolDependencies(
                build, moduleDir, platformPins, "step-dependency", PluginDescriptor.Contributions::stepDependencies);
    }

    /**
     * The active plugins' {@code [[contribute.command-dependency]]} entries with conditions
     * evaluated and coordinates interpolated — tools only plugin commands read. The engine fetches
     * these when a command runs; they join no step's or packager's action key and are never
     * provisioned by a build.
     */
    public static List<StepDep> commandDependencies(
            JkBuild build, @Nullable Path moduleDir, Map<String, String> platformPins) {
        return toolDependencies(
                build,
                moduleDir,
                platformPins,
                "command-dependency",
                PluginDescriptor.Contributions::commandDependencies);
    }

    private static List<StepDep> toolDependencies(
            JkBuild build,
            @Nullable Path moduleDir,
            Map<String, String> platformPins,
            String kind,
            Function<PluginDescriptor.Contributions, List<PluginDescriptor.StepDependency>> lane) {
        List<StepDep> out = new ArrayList<>();
        for (var c : holding(
                PluginTableRegistry.manifestsFor(moduleDir, build.plugins()),
                build.pluginConfigs(),
                Conditions.of(build, null),
                lane,
                PluginDescriptor.StepDependency::when,
                (manifest, declared) -> toolConfig(manifest, declared, build, platformPins))) {
            PluginDescriptor.StepDependency sd = c.entry();
            PluginConfig config = c.config();
            PluginDescriptor manifest = c.manifest();
            if (!sd.perEntry()) {
                StepDep dep = toolDependency(sd, config, build.project(), manifest.id(), kind, null);
                if (dep != null) out.add(dep);
                continue;
            }
            // per-entry: the one declaration, once per [<table>.<name>] entry in its scope; an
            // entry that leaves a key the coordinate names unset declares no such tool, unless
            // the key inherits and the table sets it.
            for (var entry : config.entries().entrySet()) {
                Interpolation.Entry scope =
                        new Interpolation.Entry(entry.getKey(), entryValues(manifest, config, entry.getValue()));
                if (!Interpolation.entryProvides(sd.coordinate(), scope)) continue;
                if (!Interpolation.entryProvides(sd.url(), scope)) continue;
                StepDep dep = toolDependency(sd, config, build.project(), manifest.id(), kind, scope);
                if (dep != null) out.add(dep);
            }
        }
        return out;
    }

    /**
     * An entry's values, with the table's value under every entry-schema key marked {@code
     * inherit} that the entry leaves unset: the run's own release over the table's shared one.
     */
    static Map<String, Object> entryValues(PluginDescriptor manifest, PluginConfig config, Map<String, Object> own) {
        Map<String, PluginDescriptor.SchemaKey> keys =
                manifest.entrySchema() == null ? null : manifest.subSchemas().get(manifest.entrySchema());
        if (keys == null) return own;
        Map<String, Object> out = new LinkedHashMap<>();
        for (PluginDescriptor.SchemaKey key : keys.values()) {
            Object shared = config.values().get(key.name());
            if (key.inherit() && !own.containsKey(key.name()) && shared != null) out.put(key.name(), shared);
        }
        out.putAll(own);
        return out;
    }

    /**
     * One declaration resolved against the table (and, for a per-entry tool, one entry); null for
     * a {@code url} entry whose value is not an http(s) URL — a module file, or a key left unset —
     * and for a {@code coordinate} over a key left unset or an empty list. A coordinate that is one
     * {@code ${config.<key>}} or {@code ${entry.<key>}} over a string-list key is every coordinate
     * of the list: the first the root, the rest {@code with} it in the same closure.
     */
    private static @Nullable StepDep toolDependency(
            PluginDescriptor.StepDependency sd,
            PluginConfig config,
            Project project,
            String pluginId,
            String kind,
            Interpolation.@Nullable Entry entry) {
        String artifact = Interpolation.resolve(sd.artifact(), config, project, null, entry);
        List<String> forSteps = new ArrayList<>(sd.forSteps().size());
        for (String step : sd.forSteps()) forSteps.add(Interpolation.resolve(step, config, project, null, entry));
        if (sd.url() != null) {
            if (!Interpolation.configProvides(sd.url(), config)) return null;
            String url = Interpolation.resolve(sd.url(), config, project, null, entry);
            return isHttpUrl(url)
                    ? StepDep.atUrl(
                                    artifact,
                                    url,
                                    forSteps,
                                    sd.unpack(),
                                    hostVariants(sd.url(), config, project, entry))
                            .withUnpackInclude(unpackInclude(sd, config, project))
                    : null;
        }
        if (sd.sdkComponent() != null) {
            String component = Interpolation.resolve(sd.sdkComponent(), config, project, null, entry);
            return new StepDep(
                    artifact,
                    null,
                    false,
                    component,
                    sd.sdkPath(),
                    null,
                    List.of(),
                    forSteps,
                    null,
                    false,
                    List.of(),
                    List.of());
        }
        String template = Objects.requireNonNull(sd.coordinate(), "coordinate");
        if (!Interpolation.configProvides(template, config)) return null;
        List<String> roots = Interpolation.resolveAll(template, config, project, null, entry);
        if (roots.isEmpty()) return null;
        for (String root : roots) {
            String[] parts = root.split(":");
            if (parts.length < 3 || parts.length > 4) {
                throw new JkBuildParseException("[java." + pluginId + "] " + kind + " coordinate must be"
                        + " \"group:artifact:version[:classifier]\" — got: " + root);
            }
        }
        String coordinate = roots.getFirst();
        String managedBy =
                sd.managedBy() == null ? null : Interpolation.resolve(sd.managedBy(), config, project, null, entry);
        List<String> with = new ArrayList<>(roots.subList(1, roots.size()));
        for (String w : sd.with()) {
            String resolved = Interpolation.resolve(w, config, project, null, entry);
            String[] wp = resolved.split(":");
            if (wp.length < 3 || wp.length > 4) {
                throw new JkBuildParseException("[java." + pluginId + "] " + kind + " with entry must be"
                        + " \"group:artifact:version[:classifier]\" — got: " + resolved);
            }
            with.add(resolved);
        }
        return new StepDep(
                artifact,
                coordinate,
                sd.transitive(),
                null,
                null,
                managedBy,
                with,
                forSteps,
                null,
                sd.unpack(),
                unpackInclude(sd, config, project),
                hostVariants(template, config, project, entry));
    }

    /** {@code sd}'s extraction globs, each template expanded (a list-valued key gives one per element). */
    private static List<String> unpackInclude(
            PluginDescriptor.StepDependency sd, PluginConfig config, Project project) {
        List<String> globs = new ArrayList<>();
        for (String template : sd.unpackInclude()) {
            globs.addAll(Interpolation.resolveEach(template, config, project));
        }
        return globs;
    }

    /**
     * {@code template} as each {@link Interpolation.Host#LOCKED} platform resolves it, deduped, when
     * it names {@code ${host.os}} or {@code ${host.os-arch}}; empty when it is the same on every host.
     */
    private static List<String> hostVariants(
            String template, PluginConfig config, Project project, Interpolation.@Nullable Entry entry) {
        List<String> out = new ArrayList<>();
        if (!Interpolation.followsHost(template)) return out;
        for (Interpolation.Host host : Interpolation.Host.LOCKED) {
            String resolved = Interpolation.resolveAll(template, config, project, null, entry, host)
                    .getFirst();
            if (!out.contains(resolved)) out.add(resolved);
        }
        return out;
    }

    /** True for an {@code http://} or {@code https://} value. */
    public static boolean isHttpUrl(String value) {
        return value.startsWith("https://") || value.startsWith("http://");
    }

    /**
     * One provided-classpath contribution: the step tool {@code dependency} names, the {@code jars}
     * globs under its directory with every {@code ${config.<key>}} resolved (empty: the tool's own
     * path), whether it joins the test classpaths alone, and whether it stays off the test runtime
     * classpath ({@code compileOnly}), or on the test runtime classpath alone ({@code runtimeOnly}).
     */
    public record Provided(
            String dependency, List<String> jars, boolean testOnly, boolean compileOnly, boolean runtimeOnly) {

        public Provided(String dependency, List<String> jars, boolean testOnly) {
            this(dependency, jars, testOnly, false, false);
        }

        public Provided {
            jars = List.copyOf(jars);
        }
    }

    /**
     * The active plugins' {@code [[contribute.provided-classpath]]} entries with conditions
     * evaluated: declared step-dependency artifacts whose resolved paths join the module's compile
     * and test classpaths (PROVIDED posture — never runtime or packaging). A {@code jars} glob over
     * a string-list key is one glob per element.
     */
    public static List<Provided> providedClasspath(JkBuild build, @Nullable Path moduleDir) {
        List<Provided> out = new ArrayList<>();
        for (var c : holding(
                build,
                moduleDir,
                null,
                PluginDescriptor.Contributions::providedClasspath,
                PluginDescriptor.ProvidedClasspath::when)) {
            PluginDescriptor.ProvidedClasspath pc = c.entry();
            List<String> jars = new ArrayList<>();
            for (String glob : pc.jars()) jars.addAll(Interpolation.resolveEach(glob, c.config(), build.project()));
            out.add(new Provided(pc.dependency(), jars, pc.testOnly(), pc.compileOnly(), pc.runtimeOnly()));
        }
        return out;
    }

    /**
     * The {@code [contribute.resolution] jvm-environment} for resolve/lock ({@code "android"} or
     * {@code "standard-jvm"}) — the GMM environment KMP runtime variants select.
     *
     * <p>For a single module: the active plugin that declares one wins; two conflicting
     * declarations are a config error. Default {@code standard-jvm}.
     *
     * <p>For a <strong>workspace root</strong> (often no {@code [java.android]} on the aggregator
     * itself): if <em>any</em> member module selects {@code android}, the unified workspace graph
     * uses {@code android}. Otherwise AndroidX multiplatform roots resolve to {@code -jvmstubs}
     * and PubGrub cannot align suites that expect the android line (Now in Android).
     */
    public static String jvmEnvironment(JkBuild build, Path moduleDir) {
        String selected = jvmEnvironmentLocal(build, moduleDir);
        if ("android".equals(selected)) return selected;
        if (build.isWorkspaceRoot()) {
            try {
                for (var entry : WorkspaceLoader.loadModules(moduleDir, build).entrySet()) {
                    if ("android".equals(jvmEnvironmentLocal(entry.getValue(), entry.getKey()))) {
                        return "android";
                    }
                }
            } catch (IOException ignored) {
                // Fall through to the root's selection / default.
            }
        }
        return selected;
    }

    /**
     * The {@code [contribute.resolution.conditional-dependencies]} of every plugin active in the
     * module, or for a workspace root in it or any member, each once: the lock follows them across
     * the whole graph, as one solve serves every member.
     */
    public static List<PluginDescriptor.ConditionalDependencies> conditionalDependencies(
            JkBuild build, Path moduleDir) {
        Set<PluginDescriptor.ConditionalDependencies> out = new LinkedHashSet<>();
        conditionalDependencies(build, moduleDir, out);
        if (build.isWorkspaceRoot()) {
            try {
                for (var entry : WorkspaceLoader.loadModules(moduleDir, build).entrySet()) {
                    conditionalDependencies(entry.getValue(), entry.getKey(), out);
                }
            } catch (IOException unreadable) {
                // The members' plugins are unknown; the root's own still apply.
            }
        }
        return List.copyOf(out);
    }

    private static void conditionalDependencies(
            JkBuild build, Path moduleDir, Set<PluginDescriptor.ConditionalDependencies> out) {
        for (Active plugin : active(build, moduleDir)) {
            PluginDescriptor.ConditionalDependencies rule =
                    plugin.manifest().contributions().conditionalDependencies();
            if (rule != null) out.add(rule);
        }
    }

    /** Plugin-local environment for one module only (no workspace walk). */
    private static String jvmEnvironmentLocal(JkBuild build, Path moduleDir) {
        String selected = null;
        String selectedBy = null;
        for (Active plugin : active(build, moduleDir)) {
            String env = plugin.manifest().contributions().jvmEnvironment();
            if (env == null) continue;
            if (selected != null && !selected.equals(env)) {
                throw new IllegalStateException("[java." + selectedBy + "] and [java."
                        + plugin.manifest().id() + "] declare conflicting resolution jvm-environments (" + selected
                        + " vs " + env + ")");
            }
            selected = env;
            selectedBy = plugin.manifest().id();
        }
        return selected == null ? "standard-jvm" : selected;
    }

    /**
     * The active plugins' {@code [[contribute.packager-dependency]]} entries with conditions
     * evaluated and coordinates interpolated — the engine fetches these (never into the project's
     * dependency graph) and hands them to the packager worker by name. {@code platformPins} is
     * the lock's {@link cc.jumpkick.lock.Lockfile#platformPins()} — see {@link #toolConfig}.
     */
    public static List<PackagerDep> packagerDependencies(
            JkBuild build, Path moduleDir, Map<String, String> platformPins) {
        List<PackagerDep> out = new ArrayList<>();
        for (var c : holding(
                PluginTableRegistry.manifestsFor(moduleDir, build.plugins()),
                build.pluginConfigs(),
                Conditions.of(build, null),
                PluginDescriptor.Contributions::packagerDependencies,
                PluginDescriptor.PackagerDependency::when,
                (manifest, declared) -> toolConfig(manifest, declared, build, platformPins))) {
            String coordinate = Interpolation.resolve(c.entry().coordinate(), c.config(), build.project(), null);
            PlatformDep split = splitCoordinate(coordinate, c.manifest().id());
            out.add(new PackagerDep(c.entry().artifact(), split.module(), split.version()));
        }
        return out;
    }

    /**
     * The plugin's table as a tool coordinate reads it. A key that selects the plugin's platform
     * line — the {@code ${config.<key>}} version segment of a {@code
     * [[contribute.platform-dependency]]} — holds a selector ({@code =4.1.1}, {@code ^4},
     * {@code latest}); no such string is a fetchable version, and the version that matters is
     * the one the lock resolved the platform to. That locked version replaces the selector here,
     * so the loader a packager fetches is the Boot the lock pinned. Without a pin for the platform
     * (no lock yet, a BOM that manages nothing locked, or a platform the table turns off) the
     * selector's anchor version stands in.
     */
    private static PluginConfig toolConfig(
            PluginDescriptor manifest, PluginConfig config, JkBuild build, Map<String, String> platformPins) {
        Map<String, Object> values = null;
        for (PluginDescriptor.PlatformDependency dep : manifest.contributions().platformDependencies()) {
            String[] parts = dep.coordinate().split(":");
            if (parts.length != 3) continue;
            String key = configKey(parts[2]);
            if (key == null || !(config.values().get(key) instanceof String selector)) continue;
            // A platform the table turns off pins nothing; its selector's anchor still names the tool.
            boolean imported = Conditions.of(build, null).hold(dep.when(), config, manifest.id());
            String pinned = imported ? platformPins.get(parts[0] + ":" + parts[1]) : null;
            String version = pinned != null ? pinned : anchor(selector);
            if (version.equals(selector)) continue;
            if (values == null) values = new LinkedHashMap<>(config.values());
            values.put(key, version);
        }
        return values == null ? config : new PluginConfig(config.id(), values, config.secrets());
    }

    /** The {@code key} of a segment that is exactly {@code ${config.<key>}}, else null. */
    private static @Nullable String configKey(String segment) {
        String open = "${config.";
        if (!segment.startsWith(open) || !segment.endsWith("}")) return null;
        return segment.substring(open.length(), segment.length() - 1);
    }

    /**
     * The version a selector is anchored on ({@code =4.1.1} → {@code 4.1.1}, {@code ^4} →
     * {@code 4}); {@code latest} and the other anchorless forms are returned as written.
     */
    private static String anchor(String selector) {
        return switch (VersionSelector.parse(selector)) {
            case VersionSelector.Exact e -> e.version();
            case VersionSelector.Caret c -> c.version();
            case VersionSelector.Tilde t -> t.version();
            default -> selector;
        };
    }

    /** A plugin whose table the module declares, with that table. */
    private record Active(PluginDescriptor manifest, PluginConfig config) {}

    /** One entry an active plugin contributes, with the table it is read against. */
    private record Contributed<T>(PluginDescriptor manifest, PluginConfig config, T entry) {}

    /** The plugins of {@code manifests} whose table {@code configs} holds, in manifest order. */
    private static List<Active> active(List<PluginDescriptor> manifests, Map<String, PluginConfig> configs) {
        List<Active> out = new ArrayList<>();
        for (PluginDescriptor manifest : manifests) {
            PluginConfig config = configs.get(manifest.id());
            if (config != null) out.add(new Active(manifest, config));
        }
        return out;
    }

    private static List<Active> active(JkBuild build, @Nullable Path moduleDir) {
        return active(PluginTableRegistry.manifestsFor(moduleDir, build.plugins()), build.pluginConfigs());
    }

    /** As the six-argument form, with the module's own conditions and each table as declared. */
    private static <T> List<Contributed<T>> holding(
            JkBuild build,
            @Nullable Path moduleDir,
            @Nullable Set<String> classpathModules,
            Function<PluginDescriptor.Contributions, List<T>> lane,
            Function<T, PluginDescriptor.@Nullable Condition> when) {
        return holding(
                PluginTableRegistry.manifestsFor(moduleDir, build.plugins()),
                build.pluginConfigs(),
                Conditions.of(build, classpathModules),
                lane,
                when);
    }

    private static <T> List<Contributed<T>> holding(
            List<PluginDescriptor> manifests,
            Map<String, PluginConfig> configs,
            Conditions conditions,
            Function<PluginDescriptor.Contributions, List<T>> lane,
            Function<T, PluginDescriptor.@Nullable Condition> when) {
        return holding(manifests, configs, conditions, lane, when, (manifest, declared) -> declared);
    }

    /**
     * Every entry {@code lane} takes from the active plugins, in manifest order, whose condition
     * holds. {@code view} is the plugin's table as its entries read it.
     */
    private static <T> List<Contributed<T>> holding(
            List<PluginDescriptor> manifests,
            Map<String, PluginConfig> configs,
            Conditions conditions,
            Function<PluginDescriptor.Contributions, List<T>> lane,
            Function<T, PluginDescriptor.@Nullable Condition> when,
            BiFunction<PluginDescriptor, PluginConfig, PluginConfig> view) {
        List<Contributed<T>> out = new ArrayList<>();
        for (Active plugin : active(manifests, configs)) {
            List<T> entries = lane.apply(plugin.manifest().contributions());
            if (entries.isEmpty()) continue;
            PluginConfig config = view.apply(plugin.manifest(), plugin.config());
            for (T entry : entries) {
                if (conditions.hold(when.apply(entry), config, plugin.manifest().id())) {
                    out.add(new Contributed<>(plugin.manifest(), config, entry));
                }
            }
        }
        return out;
    }

    /**
     * What a contribution's {@code when} reads for one module: its project, whether it builds a
     * native image ({@link JkBuild#nativeImage()}), and the {@code group:artifact} names on its
     * classpath, null before resolution.
     */
    record Conditions(
            Project project,
            boolean nativeDeclared,
            @Nullable Set<String> classpathModules) {

        static Conditions of(JkBuild build, @Nullable Set<String> classpathModules) {
            return new Conditions(build.project(), build.nativeImage(), classpathModules);
        }

        /** One predicate, or unconditional when {@code when} is null. */
        boolean hold(PluginDescriptor.@Nullable Condition when, PluginConfig config, String pluginId) {
            if (when == null) return true;
            return switch (when) {
                case PluginDescriptor.Condition.ClasspathHas c -> {
                    if (classpathModules == null) {
                        throw new JkBuildParseException("[java." + pluginId + "] contribution uses classpath-has on a"
                                + " path evaluated before resolution");
                    }
                    yield classpathModules.contains(c.module());
                }
                case PluginDescriptor.Condition.ConfigEquals c ->
                    c.equals().equals(String.valueOf(config.values().get(c.key())));
                case PluginDescriptor.Condition.ConfigVersion c -> {
                    Object value = config.values().get(c.key());
                    if (!(value instanceof String version) || version.isBlank()) yield false;
                    int cmp = Versions.compare(anchor(version), c.bound());
                    yield c.atLeast() ? cmp >= 0 : cmp < 0;
                }
                case PluginDescriptor.Condition.ConfigSet c -> config.values().containsKey(c.key()) == c.set();
                case PluginDescriptor.Condition.NativeDeclared ignored -> nativeDeclared;
                case PluginDescriptor.Condition.KotlinProject ignored -> project.isKotlin();
            };
        }
    }

    private static PlatformDep splitCoordinate(String coordinate, String pluginId) {
        String[] parts = coordinate.split(":");
        if (parts.length != 3 || parts[0].isBlank() || parts[1].isBlank() || parts[2].isBlank()) {
            throw new JkBuildParseException("[java." + pluginId + "] contribution coordinate must be"
                    + " \"group:artifact:version\" — got: " + coordinate);
        }
        return new PlatformDep(parts[0] + ":" + parts[1], parts[2]);
    }
}
