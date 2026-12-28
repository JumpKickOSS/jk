// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import cc.jumpkick.config.JavaTable;
import cc.jumpkick.model.PluginConfig;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * Declarative plugin manifest ({@code jk-plugin.toml}): owned table, schema, contributions.
 * Evaluated as data — no plugin classes loaded for this layer. Giter8 trees for
 * {@code jk new -t} live at {@code templates/<lang>/<framework>/<name>.g8/} in the jar, not in this file.
 */
public record PluginDescriptor(
        String id,
        String table,
        @Nullable String version,
        @Nullable String jkCompat,
        /**
         * The {@code jk-plugin-sdk} release the code layer compiled against ({@code [plugin] sdk}),
         * or null: a consumer's lock pins the plugin's SDK floor at this version.
         */
        @Nullable String sdk,
        Map<String, SchemaKey> schema,
        Contributions contributions,
        @Nullable Code code,
        @Nullable Packaging packaging,
        List<GradleImport> gradleImports,
        Map<String, Map<String, SchemaKey>> subSchemas,
        Map<String, SubTable> subTables,
        /**
         * The {@code [sub-schema]} every {@code [<table>.<name>]} entry validates against
         * ({@code [entries] schema}), or null when the owned table is a table of keys only.
         */
        @Nullable String entrySchema,
        /**
         * The lowest {@code java} level a module declaring the owned table may build for ({@code
         * [plugin] min-java}), or 0 for none: a framework compiled for a newer class file version
         * than the module targets cannot be compiled against.
         */
        int minJava) {

    /** The owned table as a path from the manifest's root, {@code java.protobuf}: how a message names it. */
    public String path() {
        return JavaTable.key(table);
    }

    public PluginDescriptor {
        Objects.requireNonNull(id, "id");
        Objects.requireNonNull(table, "table");
        schema = schema == null || schema.isEmpty()
                ? Map.of()
                : Collections.unmodifiableMap(new LinkedHashMap<>(schema));
        contributions = contributions == null ? Contributions.NONE : contributions;
        gradleImports = gradleImports == null ? List.of() : List.copyOf(gradleImports);
        subSchemas = subSchemas == null || subSchemas.isEmpty()
                ? Map.of()
                : Collections.unmodifiableMap(new LinkedHashMap<>(subSchemas));
        subTables = subTables == null || subTables.isEmpty()
                ? Map.of()
                : Collections.unmodifiableMap(new LinkedHashMap<>(subTables));
    }

    /** Named nested-table group on the owned table, validated against a {@code [sub-schema]}. */
    public record SubTable(String table, String schema) {
        public SubTable {
            Objects.requireNonNull(table, "table");
            Objects.requireNonNull(schema, "schema");
        }
    }

    /**
     * One {@code [[import.gradle-plugin]]} rule: a Gradle plugin id {@code jk import} maps into a jk
     * table — {@code table}, else this plugin's own. {@code versionTo} names the key the plugin's
     * declared version becomes, and {@code missingVersionWarning} is said when it declares none.
     * {@code properties} maps a property of the {@code extension} or {@code task} the rule names to
     * a table key; {@code files} maps a module-relative file the plugin reads, with an optional
     * {@code #dotted.key} into a YAML, JSON or properties file, to a table key. {@code credentials}
     * maps {@code username} and {@code password} to the properties holding them: the import names
     * the environment variable each value comes from, never the value. A rule with none of these
     * only recognizes the id.
     */
    public record GradleImport(
            String id,
            @Nullable String versionTo,
            @Nullable String missingVersionWarning,
            @Nullable String table,
            @Nullable String extension,
            @Nullable String task,
            Map<String, String> properties,
            Map<String, String> files,
            Map<String, String> credentials) {
        public GradleImport {
            Objects.requireNonNull(id, "id");
            properties = properties == null ? Map.of() : Map.copyOf(new LinkedHashMap<>(properties));
            files = files == null ? Map.of() : Map.copyOf(new LinkedHashMap<>(files));
            credentials = credentials == null ? Map.of() : Map.copyOf(new LinkedHashMap<>(credentials));
        }
    }

    /** {@code [code]}: worker jar artifactId and protocol prefix. */
    public record Code(@Nullable String worker, String protocolPrefix) {}

    /**
     * {@code [packaging]} static descriptor for run/install/image (no plugin code).
     *
     * @param packager packager name replacing the main artifact, or null
     * @param execMode {@code jar}, {@code classpath}, or {@code binary}
     * @param selfContained install links one artifact only
     * @param classesRun run/dev from classes dir (packaged layout not classpath-able)
     * @param mainScan discover main by classfile scan when undeclared
     * @param ownEntryPoint the artifact starts at an entry point the packager generates (Quarkus), so
     *     a scan that finds no main class is no error
     * @param layeredImage layered container dependency layout
     */
    public record Packaging(
            @Nullable String packager,
            String execMode,
            boolean selfContained,
            boolean classesRun,
            boolean mainScan,
            boolean ownEntryPoint,
            boolean layeredImage,
            String artifactExtension,
            String deployCommand,
            /**
             * False when this packager produces an <em>additional</em> artifact rather than the
             * module's main one — the minified packager writes {@code -min.jar} beside the thin and
             * fat jars. Boot, Quarkus and Grails own the main artifact and leave this true.
             */
            boolean mainArtifact,
            /**
             * A step-output directory holding a {@code native-image.args} the framework computed,
             * or empty when the module's native image is jk's generic one. Quarkus enters through a
             * generated {@code --features} class and builds from its own runner jar, so
             * {@code [java.application] main} and jk's classpath do not describe its image at all.
             */
            String nativeImageSources,
            /**
             * The step whose output a native image of the framework cannot start without, or empty:
             * Spring's {@code spring-aot} writes the bean definitions and the reachability metadata
             * that stand for what it otherwise finds by reflection. Where that step does not run,
             * the image links and dies as it starts.
             */
            String nativeImageStep,
            /**
             * A directory beside the main artifact that is the whole runnable application —
             * Quarkus's {@code quarkus-app/}. When set, an image ships this tree and launches
             * {@link #appJar} from it, instead of assembling a classpath from the lock: the
             * framework's own layout is the one that works, and the one an AOT cache can be
             * trained against.
             */
            String appDir,
            /** The jar inside {@link #appDir} to run with {@code java -jar}. */
            String appJar,
            /**
             * System properties {@code jk run} and {@code jk dev} pass the module's JVM as {@code -D},
             * from the classes dir or the packaged jar: what the framework's own build plugin passes
             * it — Grails reads its build directory from {@code grails.project.target.dir}.
             */
            Map<String, String> runSystemProperties,
            /**
             * The {@code group:artifact} modules only a development run takes (Spring Boot's
             * devtools): on the runtime class path they stay out of whatever ships or is built
             * for shipping, the packager's artifact, an image and a native executable alike.
             */
            List<String> developmentOnly,
            /**
             * The {@code group:artifact} modules the packager's artifact keeps, since {@code jk
             * run} starts it (Spring Boot's Docker Compose support), and nothing else built for
             * shipping does: no image, native executable or step ahead of one.
             */
            List<String> runOnly,
            /**
             * The jars that do not ship, by what their own manifest says: a main attribute to the
             * values that keep a jar out (Boot's {@code Spring-Boot-Jar-Type} of a starter or an
             * annotation processor).
             */
            Map<String, List<String>> unshippedJars,
            /**
             * Whether the framework itself runs the program, with no container that brings what the
             * module declares {@code provided}: {@code jk run} and {@code jk dev} start it with
             * that, whatever starts by itself (the packager's artifact, an image, a native
             * executable) holds it, and the packager writes {@code [java.war]}'s war, which starts by
             * itself and has it apart, where a container does not look.
             */
            boolean runsProvided,
            /** Which releases' artifacts hold the module's {@code optional} entries; null: every one's do. */
            @Nullable ShipsOptional shipsOptional,
            /** The table's key that lists the {@code group:artifact}s the user leaves out of what ships; empty: none. */
            String excludeKey,
            List<Variant> variants) {

        /** The artifact holds {@code optional} entries while the locked {@code module} is older than {@code below}. */
        public record ShipsOptional(String module, String below) {}

        /** Config-conditional packaging override; first matching {@code when} wins. */
        public record Variant(Condition when, Packaging packaging) {}

        /** The effective descriptor for {@code config}: the first matching variant, else this. */
        public Packaging resolve(PluginConfig config) {
            for (Variant v : variants) {
                if (v.when() instanceof Condition.ConfigEquals c
                        && c.equals().equals(String.valueOf(config.values().get(c.key())))) {
                    return v.packaging();
                }
            }
            return this;
        }
    }

    /**
     * Declarative build contributions (platforms, compiler args, Kotlin plugins, …). Each entry
     * may carry one {@link Condition}.
     */
    public record Contributions(
            List<PlatformDependency> platformDependencies,
            List<CompilerArgs> compilerArgs,
            List<NativeArgs> nativeArgs,
            List<KotlinPlugin> kotlinPlugins,
            /** {@code [[contribute.processor-dependency]]}: annotation processors appended to the compiles' processor paths. */
            List<ProcessorDependency> processorDependencies,
            List<PackagerDependency> packagerDependencies,
            List<StepDependency> stepDependencies,
            /**
             * The command lane: tools only {@code ctx.command} bodies read (an {@code adb}, an SDK
             * root). Provisioned when the command runs; in no step's or packager's action key.
             */
            List<StepDependency> commandDependencies,
            List<ProvidedClasspath> providedClasspath,
            List<SourceRoot> sourceRoots,
            /** GMM {@code org.gradle.jvm.environment} (e.g. {@code "android"}), or null. */
            @Nullable String jvmEnvironment,
            /** {@code [contribute.jvm-modules]}: the module path the test JVM and {@code jk run} need, or null. */
            @Nullable JvmModules jvmModules,
            /** {@code [[contribute.lock-closure]]}: the closures the plugin resolves for {@code jk lock} to pin. */
            List<LockClosure> lockClosures,
            /** {@code [contribute.resolution.conditional-dependencies]}: what {@code jk lock} follows, or null. */
            @Nullable ConditionalDependencies conditionalDependencies,
            /**
             * {@code [contribute.test-system-properties]}: {@code -D} defaults for the module's forked
             * test JVMs, each one the module's own {@code [test]} setting of the same key replaces.
             */
            Map<String, String> testSystemProperties,
            /** {@code [contribute.lib-dir]}: when the module gets the lib-dir layout by default, or null. */
            @Nullable LibDir libDir,
            /**
             * {@code contribute.test-ports}: the fixed ports of this machine the framework's tests bind
             * unless the application says otherwise. Members whose tests share one take turns.
             */
            List<Integer> testPorts) {

        public static final Contributions NONE = new Contributions(
                List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(),
                List.of(), null, null, List.of(), null, Map.of(), null, List.of());

        public Contributions {
            platformDependencies = platformDependencies == null ? List.of() : List.copyOf(platformDependencies);
            compilerArgs = compilerArgs == null ? List.of() : List.copyOf(compilerArgs);
            nativeArgs = nativeArgs == null ? List.of() : List.copyOf(nativeArgs);
            kotlinPlugins = kotlinPlugins == null ? List.of() : List.copyOf(kotlinPlugins);
            processorDependencies = processorDependencies == null ? List.of() : List.copyOf(processorDependencies);
            packagerDependencies = packagerDependencies == null ? List.of() : List.copyOf(packagerDependencies);
            stepDependencies = stepDependencies == null ? List.of() : List.copyOf(stepDependencies);
            commandDependencies = commandDependencies == null ? List.of() : List.copyOf(commandDependencies);
            providedClasspath = providedClasspath == null ? List.of() : List.copyOf(providedClasspath);
            sourceRoots = sourceRoots == null ? List.of() : List.copyOf(sourceRoots);
            lockClosures = lockClosures == null ? List.of() : List.copyOf(lockClosures);
            testPorts = testPorts == null ? List.of() : List.copyOf(testPorts);
            testSystemProperties = testSystemProperties == null || testSystemProperties.isEmpty()
                    ? Map.of()
                    : Collections.unmodifiableMap(new LinkedHashMap<>(testSystemProperties));
        }

        /**
         * The keys of {@code scope} ({@code config.} or {@code entry.}) a contributed coordinate
         * carries as its version: {@code version} for {@code group:artifact:^${config.version}}.
         */
        public Set<String> versionVariables(String scope) {
            Set<String> out = new HashSet<>();
            Stream.of(
                            platformDependencies.stream().map(PlatformDependency::coordinate),
                            kotlinPlugins.stream().map(KotlinPlugin::coordinate),
                            processorDependencies.stream().map(ProcessorDependency::coordinate),
                            packagerDependencies.stream().map(PackagerDependency::coordinate),
                            stepDependencies.stream().map(StepDependency::coordinate),
                            commandDependencies.stream().map(StepDependency::coordinate))
                    .flatMap(s -> s)
                    .filter(Objects::nonNull)
                    .forEach(coordinate -> out.addAll(Interpolation.versionVariables(coordinate, scope)));
            return out;
        }

        public boolean isEmpty() {
            return platformDependencies.isEmpty()
                    && compilerArgs.isEmpty()
                    && kotlinPlugins.isEmpty()
                    && processorDependencies.isEmpty()
                    && packagerDependencies.isEmpty()
                    && stepDependencies.isEmpty()
                    && commandDependencies.isEmpty()
                    && providedClasspath.isEmpty()
                    && sourceRoots.isEmpty()
                    && jvmModules == null
                    && lockClosures.isEmpty()
                    && conditionalDependencies == null
                    && testSystemProperties.isEmpty()
                    && libDir == null
                    && testPorts.isEmpty();
        }
    }

    /**
     * {@code [contribute.lib-dir]}: a module declaring the owned table and an {@code [java.application]}
     * gets {@code [java.application] lib-dir = true} when {@code when} holds (always, when null), unless
     * the module writes {@code lib-dir} itself. Evaluated as the manifest is parsed, so {@code
     * classpath-has} cannot gate it.
     */
    public record LibDir(@Nullable Condition when) {}

    /**
     * {@code [contribute.resolution.conditional-dependencies]}: dependencies an artifact declares in
     * the properties file {@code descriptor} inside its jar rather than in its POM. Its {@code
     * dependencies} key lists them ({@code group:artifact[:classifier[:type]]:version}); each joins
     * the lock's graph when every artifact the {@code condition} key of its own jar's descriptor
     * names ({@code group:artifact[:classifier[:type]]}) is in the closure. Quarkus extensions
     * declare theirs this way.
     */
    public record ConditionalDependencies(String descriptor, String dependencies, String condition) {
        public ConditionalDependencies {
            Objects.requireNonNull(descriptor, "descriptor");
            Objects.requireNonNull(dependencies, "dependencies");
            Objects.requireNonNull(condition, "condition");
        }
    }

    /**
     * {@code [[contribute.lock-closure]]}: files a build of the module needs that only the plugin's
     * own resolution can name (Quarkus's extension deployment artifacts). {@code jk lock} asks the
     * plugin's worker for them ({@code LockExtension}) and pins every one, so {@code jk sync} stages
     * them and an offline build has them. {@code name} tells the plugin which closure is asked for;
     * {@code forSteps} names the steps that read it (empty: every step of the plugin), and only
     * those receive it and are keyed by it. {@code testEntries} says which of the module's rows it
     * is resolved from ({@code entries}): the test runtime closure, or the production one alone —
     * the rows that are its inputs, so a test-only change does not ask for a production closure.
     */
    public record LockClosure(String name, List<String> forSteps, boolean testEntries) {

        /** {@code entries = "runtime"}: the closure is resolved from the production closure alone. */
        public static final String RUNTIME_ENTRIES = "runtime";

        /** {@code entries = "test-runtime"} (the default): from the test runtime closure, a superset. */
        public static final String TEST_RUNTIME_ENTRIES = "test-runtime";

        public LockClosure {
            Objects.requireNonNull(name, "name");
            forSteps = forSteps == null ? List.of() : List.copyOf(forSteps);
        }

        /** True when the step or packager {@code consumer} reads this closure. */
        public boolean reaches(String consumer) {
            return forSteps.isEmpty() || forSteps.contains(consumer);
        }
    }

    /**
     * {@code [contribute.jvm-modules]}: every runtime-classpath jar whose explicit module name
     * starts with {@code modulePrefix} also rides {@code --module-path}, and {@code addModules}
     * (a template; a string-list key expands element by element) rides {@code --add-modules}.
     */
    public record JvmModules(String modulePrefix, String addModules) {
        public JvmModules {
            Objects.requireNonNull(modulePrefix, "modulePrefix");
            Objects.requireNonNull(addModules, "addModules");
        }
    }

    /**
     * One {@code [[contribute.source-roots]]} entry: a module-relative directory the plugin adds
     * to the module's input roots (Grails' {@code grails-app/domain}). {@code resource} = the
     * {@code kind = "resource"} spelling; source otherwise. {@code generated}: the plugin writes
     * the files under it (committed generated sources), so they compile but are never formatted.
     * Always relative and non-escaping — the parser rejects absolute or {@code ..} dirs at
     * manifest load.
     */
    public record SourceRoot(
            String dir,
            boolean resource,
            boolean generated,
            @Nullable Condition when) {
        public SourceRoot {
            Objects.requireNonNull(dir, "dir");
        }
    }

    /**
     * Extra packager artifact (fetch-only; not on the project graph). With {@code versionOf}, a
     * {@code group:artifact} of the project's own graph, {@code coordinate} writes no version: the
     * artifact is the one released with what the lock resolved that module to.
     */
    public record PackagerDependency(
            String artifact,
            String coordinate,
            @Nullable String versionOf,
            @Nullable Condition when) {}

    /**
     * One tool artifact entry — the shape of both {@code [[contribute.step-dependency]]} and
     * {@code [[contribute.command-dependency]]}: either a Maven {@code coordinate}
     * ({@code transitive} → full runtime closure) or an {@code sdk-component} (+ optional
     * {@code sdk-path}). Fetch-only. The lane is the list it sits in — step tools key steps and
     * packagers and are provisioned before a build; command tools are provisioned only when a
     * plugin command runs and key nothing.
     *
     * <p>{@code with} adds extra roots into the <em>same</em> resolve graph (one version per GA).
     * {@code managedBy} is a BOM GAV whose managed pins apply during that resolve — Maven-like
     * tool classpath alignment (no freestyle dual trees).
     *
     * <p>{@code forSteps} ({@code for-step}) names the steps or packagers that read the tool; only
     * those fetch it and key on it. Empty means every step and packager the plugin registers.
     *
     * <p>{@code perEntry} ({@code per-entry}) declares one tool per {@code [entries]} sub-table:
     * {@code artifact}, {@code coordinate}, {@code with}, {@code managedBy} and {@code forSteps}
     * are templates over {@code ${entry.name}} and {@code ${entry.<key>}}, expanded once per entry.
     */
    public record StepDependency(
            String artifact,
            @Nullable String coordinate,
            boolean transitive,
            @Nullable String sdkComponent,
            @Nullable String sdkPath,
            @Nullable String managedBy,
            List<String> with,
            List<String> forSteps,
            boolean perEntry,
            @Nullable Condition when,
            /**
             * A file at an http(s) URL in place of a coordinate, interpolated like one; declared
             * only when the value it resolves to is such a URL, so {@code ${config.<key>}} over a
             * key that names a module file — or nothing — is no tool.
             */
            @Nullable String url,
            /** The fetched file is a zip the tool is handed unpacked, as a directory. */
            boolean unpack,
            /**
             * With {@code unpack}: glob templates (over the zip's own paths) naming the only entries
             * extracted, expanded like any template, so a list-valued config key contributes one
             * glob per element. Empty extracts the whole archive.
             */
            List<String> unpackInclude) {

        public StepDependency {
            with = with == null ? List.of() : List.copyOf(with);
            forSteps = forSteps == null ? List.of() : List.copyOf(forSteps);
            unpackInclude = unpackInclude == null ? List.of() : List.copyOf(unpackInclude);
        }
    }

    /**
     * A step-dependency also on the compile and test classpaths (PROVIDED: never packaged).
     * {@code jars} are globs relative to an unpacked tool's directory, each matching jar an entry
     * (empty: the tool's own path); {@code testOnly} keeps it off the main compile classpath;
     * {@code compileOnly} keeps it off the test runtime classpath (it is compiled against, and the
     * test JVM gets the same classes from elsewhere); {@code runtimeOnly} puts it on the test
     * runtime classpath alone (the other half of that pair).
     */
    public record ProvidedClasspath(
            String dependency,
            List<String> jars,
            boolean testOnly,
            boolean compileOnly,
            boolean runtimeOnly,
            @Nullable Condition when) {

        public ProvidedClasspath {
            jars = jars == null ? List.of() : List.copyOf(jars);
        }
    }

    /**
     * BOM-style platform dependency; injected at parse time (may not use {@code classpath-has}).
     */
    public record PlatformDependency(
            String coordinate, @Nullable Condition when) {}

    /**
     * Default javac/kotlinc/groovyc/ksp args; skipped when the user already supplied the same arg.
     */
    public record CompilerArgs(
            List<String> javac,
            List<String> kotlin,
            List<String> groovy,
            List<String> ksp,
            @Nullable Condition when) {
        public CompilerArgs {
            javac = javac == null ? List.of() : List.copyOf(javac);
            kotlin = kotlin == null ? List.of() : List.copyOf(kotlin);
            groovy = groovy == null ? List.of() : List.copyOf(groovy);
            ksp = ksp == null ? List.of() : List.copyOf(ksp);
        }
    }

    /**
     * Extra {@code native-image} arguments a plugin's framework requires — chiefly class
     * initialization policy, which reachability metadata does not express and static analysis
     * cannot infer. Composed before the user's {@code [java.native] args}, so the user wins.
     *
     * @param applicationResources {@code application-resources = true}: the image also embeds the
     *     resources of the application's own modules, for a framework that opens them by name at
     *     run time (its configuration, templates, the logging setup). native-image leaves out a
     *     resource nothing names, without a word.
     */
    public record NativeArgs(
            List<String> args,
            boolean applicationResources,
            @Nullable Condition when) {
        public NativeArgs {
            args = args == null ? List.of() : List.copyOf(args);
        }
    }

    /**
     * An annotation processor the plugin appends to the processor path: the root coordinate of a
     * closure {@code jk lock} pins, and which compiles it joins ({@code main} is compile-main,
     * {@code test} compile-test).
     */
    public record ProcessorDependency(
            String coordinate,
            boolean main,
            boolean test,
            @Nullable Condition when) {}

    /** Kotlin compiler plugin: BTA id, jar coordinate, options. */
    public record KotlinPlugin(
            String id,
            String coordinate,
            List<String> options,
            @Nullable Condition when) {
        public KotlinPlugin {
            options = options == null ? List.of() : List.copyOf(options);
        }
    }

    /** Closed {@code when} predicates (exactly one per table); no expression language. */
    public sealed interface Condition {

        /** Whether it asks what the resolved classpath holds, which nothing fetched before can wait for. */
        default boolean readsClasspath() {
            return false;
        }

        /** Every one of {@code conditions} holds. */
        record All(List<Condition> conditions) implements Condition {

            public All {
                conditions = List.copyOf(conditions);
            }

            @Override
            public boolean readsClasspath() {
                return conditions.stream().anyMatch(Condition::readsClasspath);
            }
        }

        /** Module is on the resolved classpath. */
        record ClasspathHas(String module) implements Condition {

            @Override
            public boolean readsClasspath() {
                return true;
            }
        }

        /** Owned-table key equals a value. */
        record ConfigEquals(String key, String equals) implements Condition {}

        /**
         * Owned-table key holds a version at or above {@code bound} ({@code atLeast}), or below it:
         * a contribution that only some releases of a tool need. {@code latest} is above any bound.
         */
        record ConfigVersion(String key, String bound, boolean atLeast) implements Condition {}

        /** Owned-table key is set ({@code set}) or left out: a contribution only some tables need. */
        record ConfigSet(String key, boolean set) implements Condition {}

        /** Project declares {@code [java.native]}. */
        record NativeDeclared() implements Condition {}

        /** Project declares Kotlin. */
        record KotlinProject() implements Condition {}
    }

    /**
     * One schema key: its type ({@code string | coordinate | bool | int | string-list | string-map}), whether the table
     * must declare it, and the value applied when absent ({@code null} = stay absent — the
     * tri-state pattern). {@code example} and {@code hint} feed the required-key error message
     * so schema-driven validation keeps the hand-written diagnostics' quality. {@code inherit}
     * is an entry-schema key's: an entry that leaves it unset reads the table's value of the
     * same key wherever a per-entry tool names it as {@code ${entry.<key>}}. A string key may
     * carry {@code oneOf}, the only values it accepts, and {@code minVersion}, the lowest version
     * its value (a version selector) may be anchored on. {@code selector} marks a string key whose
     * value is a version selector: one with a {@code minVersion}, or one a contributed coordinate
     * carries as its version ({@code group:artifact:${config.version}}).
     */
    public record SchemaKey(
            String name,
            Type type,
            boolean required,
            @Nullable Object defaultValue,
            @Nullable String example,
            @Nullable String hint,
            boolean secret,
            boolean inherit,
            List<String> oneOf,
            @Nullable String minVersion,
            boolean selector) {

        public SchemaKey {
            oneOf = oneOf == null ? List.of() : List.copyOf(oneOf);
        }

        /** This key, its value a version selector. */
        public SchemaKey asSelector() {
            return selector
                    ? this
                    : new SchemaKey(
                            name,
                            type,
                            required,
                            defaultValue,
                            example,
                            hint,
                            secret,
                            inherit,
                            oneOf,
                            minVersion,
                            true);
        }

        public enum Type {
            STRING,
            /**
             * A Maven coordinate the user writes: {@code group:artifact:version}, a classifier and
             * {@code !type} allowed after it. Fewer than three segments is refused at parse time
             * naming the key, where a fetch-time error would name a coordinate and no table.
             */
            COORDINATE,
            BOOL,
            INT,
            STRING_LIST,
            /** An inline table of string values ({@code options = { a = "1", b = "2" }}). */
            STRING_MAP;

            public static Type parse(String raw, String where) {
                return switch (raw) {
                    case "string" -> STRING;
                    case "coordinate" -> COORDINATE;
                    case "bool" -> BOOL;
                    case "int" -> INT;
                    case "string-list" -> STRING_LIST;
                    case "string-map" -> STRING_MAP;
                    default ->
                        throw new IllegalArgumentException(where + ": unknown schema type `" + raw
                                + "` (string|coordinate|bool|int|string-list|string-map)");
                };
            }
        }

        /** The default's runtime shape, normalized to the {@code PluginConfig} value vocabulary. */
        public @Nullable Object normalizedDefault() {
            if (defaultValue instanceof List<?> l)
                return List.copyOf(l.stream().map(String::valueOf).toList());
            if (defaultValue instanceof Map<?, ?> m) {
                Map<String, String> out = new LinkedHashMap<>();
                m.forEach((k, v) -> out.put(String.valueOf(k), String.valueOf(v)));
                return Collections.unmodifiableMap(out);
            }
            return defaultValue;
        }
    }
}
