// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.JavaRelease;
import cc.jumpkick.host.JdkCompilerAccess;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.repo.Pom;
import java.io.File;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Properties;
import java.util.Set;
import java.util.function.Consumer;
import org.apache.maven.model.Build;
import org.apache.maven.model.BuildBase;
import org.apache.maven.model.Dependency;
import org.apache.maven.model.DependencyManagement;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.apache.maven.model.Profile;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * What the import reads out of an effective model's {@code <properties>} and {@code
 * <build><plugins>}: the compiler level and arguments, annotation processor paths, a toolchain
 * pin, the Kotlin plugin, the application main class and custom jar-manifest attributes. Values
 * are already interpolated; one that still carries {@code ${...}} had no definition anywhere in
 * the chain and is skipped.
 */
final class PluginFacts {

    /**
     * The lowest {@code java =} jk compiles for without a word; an older declared level is raised to
     * it, and written back by hand when the module needs an API a later JDK removed.
     */
    static final int JAVA_FLOOR = JavaRelease.FLOOR;

    /**
     * Plugins the import maps (or reports on its own terms); every other plugin gets the generic
     * row. os-maven-plugin's {@code detect} goal exports the {@code os.detected.*} properties the
     * effective model values from the host itself, so it has nothing to import.
     */
    static final Set<String> MAPPED_PLUGINS = Set.of(
            "maven-compiler-plugin",
            SchemaRegistryPlugin.ARTIFACT,
            JsonSchemaPlugin.ARTIFACT,
            AsyncApiPlugins.SCS,
            AsyncApiPlugins.ZENWAVE,
            FormatPlugins.SPOTLESS,
            FormatPlugins.FMT,
            "frontend-maven-plugin",
            "os-maven-plugin",
            "maven-toolchains-plugin",
            "maven-resources-plugin",
            "build-helper-maven-plugin",
            "openapi-generator-maven-plugin",
            "protobuf-maven-plugin",
            "localizer-maven-plugin",
            "antlr4-maven-plugin",
            "avro-maven-plugin",
            "jaxb2-maven-plugin",
            "maven-jaxb2-plugin",
            "jaxb-maven-plugin",
            "jooq-codegen-maven",
            "hibernate-enhance-maven-plugin",
            "javafx-maven-plugin",
            "maven-checkstyle-plugin",
            "maven-pmd-plugin",
            "spotbugs-maven-plugin",
            "flyway-maven-plugin",
            "liquibase-maven-plugin",
            "wire-maven-plugin",
            "graphqlcodegen-maven-plugin",
            "graphql-codegen-maven-plugin",
            "maven-jar-plugin",
            "maven-source-plugin",
            "maven-javadoc-plugin",
            "kotlin-maven-plugin",
            LanguagePlugins.GMAVENPLUS,
            LanguagePlugins.SCALA,
            LanguagePlugins.SCALA_OLD,
            "maven-surefire-plugin",
            "maven-failsafe-plugin",
            "jacoco-maven-plugin",
            "maven-shade-plugin",
            "maven-assembly-plugin",
            "spring-boot-maven-plugin",
            "git-commit-id-maven-plugin",
            "git-commit-id-plugin",
            "dokka-maven-plugin",
            ModuleServicesPlugin.ARTIFACT,
            "quarkus-maven-plugin",
            "native-maven-plugin",
            "jib-maven-plugin",
            "docker-maven-plugin",
            "maven-war-plugin");

    private static final String COMPILER = "maven-compiler-plugin";
    private static final String JAR = "maven-jar-plugin";
    private static final List<String> COMPILER_PROPERTIES =
            List.of("maven.compiler.release", "maven.compiler.target", "maven.compiler.source");
    private static final List<String> COMPILER_CONFIG = List.of("release", "target", "source");
    private static final List<String> MAIN_CLASS_PROPERTIES =
            List.of("start-class", "exec.mainClass", "main.class", "mainClass");
    /** Compiler plugin switches and the javac flag each one means. */
    private static final List<Map.Entry<String, String>> COMPILER_SWITCHES = List.of(
            Map.entry("parameters", "-parameters"),
            Map.entry("enablePreview", "--enable-preview"),
            Map.entry("failOnWarning", "-Werror"));
    /** javac options that take the following token as their value and that {@code java =} already states. */
    private static final Set<String> LEVEL_OPTIONS = Set.of("--release", "-source", "-target", "--source", "--target");

    private PluginFacts() {}

    /**
     * {@code version} when the POM names one, else the default the built-in plugin owning
     * {@code table} gives {@code key}, for a row that names the release the step will run.
     */
    static String versionOrDefault(@Nullable String version, String table, String key) {
        if (version != null) return version;
        PluginDescriptor manifest = JkBuildRenderer.installedManifest(table);
        PluginDescriptor.SchemaKey schemaKey =
                manifest == null ? null : manifest.schema().get(key);
        Object fallback = schemaKey == null ? null : schemaKey.defaultValue();
        return fallback != null ? fallback.toString() : key + "'s default";
    }

    static List<Plugin> plugins(Model model) {
        Build build = model.getBuild();
        return build == null ? List.of() : build.getPlugins();
    }

    static Optional<Plugin> plugin(Model model, String artifactId) {
        return plugins(model).stream()
                .filter(p -> artifactId.equals(p.getArtifactId()))
                .findFirst();
    }

    /**
     * A plugin the lifecycle binds whether or not the POM lists it (compiler, surefire, jar,
     * resources) as that run is configured: the {@code <plugins>} entry, else the {@code
     * <pluginManagement>} one, since Maven configures the bound run from the managed entry.
     */
    static Optional<Plugin> lifecycleBoundPlugin(Model model, String artifactId) {
        return lifecycleBoundPlugin(model.getBuild(), artifactId);
    }

    /** {@link #lifecycleBoundPlugin(Model, String)} over a profile's or a model's {@code <build>}. */
    static Optional<Plugin> lifecycleBoundPlugin(@Nullable BuildBase build, String artifactId) {
        if (build == null) return Optional.empty();
        Optional<Plugin> declared = build.getPlugins().stream()
                .filter(p -> artifactId.equals(p.getArtifactId()))
                .findFirst();
        if (declared.isPresent() || build.getPluginManagement() == null) return declared;
        return build.getPluginManagement().getPlugins().stream()
                .filter(p -> artifactId.equals(p.getArtifactId()))
                .findFirst();
    }

    /**
     * The plugins whose configuration Maven applies here: every {@code <plugins>} entry, then the
     * jar plugin when {@code <pluginManagement>} alone configures it, since the jar lifecycle binds
     * it either way.
     */
    private static List<Plugin> configuredPlugins(Model model) {
        List<Plugin> out = new ArrayList<>(plugins(model));
        if (out.stream().noneMatch(p -> JAR.equals(p.getArtifactId()))) {
            lifecycleBoundPlugin(model, JAR).ifPresent(out::add);
        }
        return out;
    }

    /** A declared compiler level and the key that declared it ({@code maven.compiler.source}, {@code <release>}). */
    record CompilerLevel(int release, String origin) {}

    /** The Java level: {@code maven.compiler.*} properties, else the compiler plugin's configuration. */
    static Optional<CompilerLevel> compilerLevel(Model model) {
        Properties props = model.getProperties();
        for (String key : COMPILER_PROPERTIES) {
            Optional<Integer> level = javaLevel(props.getProperty(key));
            if (level.isPresent()) return Optional.of(new CompilerLevel(level.get(), key));
        }
        Optional<Plugin> compiler = lifecycleBoundPlugin(model, COMPILER);
        if (compiler.isEmpty()) return Optional.empty();
        for (Xpp3Dom config : lifecycleCompiles(compiler.get())) {
            for (String key : COMPILER_CONFIG) {
                Optional<Integer> level = javaLevel(text(config.getChild(key)));
                if (level.isPresent()) return Optional.of(new CompilerLevel(level.get(), "<" + key + ">"));
            }
        }
        return Optional.empty();
    }

    /**
     * Whether Maven compiles the module with {@code -source}/{@code -target} against the build JDK's
     * API: its level comes from {@code <source>}/{@code <target>} (or {@code maven.compiler.source},
     * {@code .target}) and nothing names a {@code release}.
     */
    static boolean compilesAgainstJdk(Model model) {
        return compilerLevel(model).map(l -> !l.origin().contains("release")).orElse(false);
    }

    /**
     * The test compile's own level: {@code maven.compiler.testRelease} (or {@code testTarget},
     * {@code testSource}), else the compiler plugin's {@code <testRelease>} ({@code <testTarget>},
     * {@code <testSource>}) on the plugin or an execution. Empty when the tests compile at the
     * module's level.
     */
    static Optional<Integer> testLevel(Model model) {
        Properties props = model.getProperties();
        for (String key :
                List.of("maven.compiler.testRelease", "maven.compiler.testTarget", "maven.compiler.testSource")) {
            Optional<Integer> level = javaLevel(props.getProperty(key));
            if (level.isPresent()) return level;
        }
        Optional<Plugin> compiler = lifecycleBoundPlugin(model, COMPILER);
        if (compiler.isEmpty()) return Optional.empty();
        for (Xpp3Dom config : configurations(compiler.get())) {
            for (String key : List.of("testRelease", "testTarget", "testSource")) {
                Optional<Integer> level = javaLevel(text(config.getChild(key)));
                if (level.isPresent()) return level;
            }
        }
        return Optional.empty();
    }

    /** The level one compiler configuration names: its {@code <release>}, else {@code <target>}, else {@code <source>}. */
    static Optional<Integer> configuredLevel(Xpp3Dom config) {
        for (String key : COMPILER_CONFIG) {
            Optional<Integer> level = javaLevel(text(config.getChild(key)));
            if (level.isPresent()) return level;
        }
        return Optional.empty();
    }

    /**
     * The compiler arguments each compile step gets: {@code main} is {@code [java.javac] args} and
     * {@code test} is {@code [java.javac.test] args}; {@code granted} is every {@code -J} line the POM spelled that jk starts every compiler worker with anyway
     * ({@link JdkCompilerAccess#JVM_FLAGS}), left out of both tables.
     */
    record CompilerArgs(List<String> main, List<String> test, List<String> granted) {
        /** Whether compile-test gets other arguments than compile-main, so the manifest needs both tables. */
        boolean split() {
            return !main.equals(test);
        }
    }

    /** Which compile step a compiler-plugin execution binds. */
    private enum CompileStep {
        MAIN,
        TEST,
        BOTH
    }

    /**
     * The compiler plugin's {@code <compilerArgs>} and switches, in order, minus the level options
     * {@code java =} states ({@code --release N}, {@code -source}, {@code -target}) — everything
     * else, {@code -A} processor options included, is a verbatim args entry. The plugin's own
     * {@code <configuration>} reaches both compile steps; an execution's reaches the step its goal
     * binds: {@code compile} (or the {@code default-compile} id) compile-main alone, {@code
     * testCompile} (or {@code default-testCompile}) compile-test alone, as Maven runs them.
     */
    static CompilerArgs compilerArgs(Model model) {
        List<String> main = new ArrayList<>();
        List<String> test = new ArrayList<>();
        Optional<Plugin> compiler = lifecycleBoundPlugin(model, COMPILER);
        if (compiler.isEmpty()) return new CompilerArgs(main, test, List.of());
        if (compiler.get().getConfiguration() instanceof Xpp3Dom config) {
            collectCompilerArgs(config, main);
            collectCompilerSwitches(config, main);
            collectCompilerArgs(config, test);
            collectCompilerSwitches(config, test);
        }
        for (PluginExecution execution : compiler.get().getExecutions()) {
            if (!(execution.getConfiguration() instanceof Xpp3Dom config)) continue;
            // Its arguments (guava's -sourcepath <its root>, --add-reads) are not the main compile's.
            if (compilesApart(execution)) continue;
            CompileStep step = compileStep(execution);
            if (step != CompileStep.TEST) {
                collectCompilerArgs(config, main);
                collectCompilerSwitches(config, main);
            }
            if (step != CompileStep.MAIN) {
                collectCompilerArgs(config, test);
                collectCompilerSwitches(config, test);
            }
        }
        List<String> granted = new ArrayList<>();
        for (String arg : main) if (JdkCompilerAccess.grants(arg) && !granted.contains(arg)) granted.add(arg);
        for (String arg : test) if (JdkCompilerAccess.grants(arg) && !granted.contains(arg)) granted.add(arg);
        main.removeIf(JdkCompilerAccess::grants);
        test.removeIf(JdkCompilerAccess::grants);
        return new CompilerArgs(main, test, granted);
    }

    /**
     * The compiler plugin's {@code <element>} globs ({@code testExcludes}, {@code excludes}, …) from
     * its own configuration and every execution reaching the step: {@code test} is compile-test,
     * else compile-main. Declaration order, no repeats.
     */
    static List<String> compilerSourceGlobs(Model model, String element, boolean test) {
        Set<String> out = new LinkedHashSet<>();
        Optional<Plugin> compiler = lifecycleBoundPlugin(model, COMPILER);
        if (compiler.isEmpty()) return List.of();
        List<Xpp3Dom> configs = new ArrayList<>();
        if (compiler.get().getConfiguration() instanceof Xpp3Dom config) configs.add(config);
        for (PluginExecution execution : compiler.get().getExecutions()) {
            CompileStep step = compileStep(execution);
            if (step == (test ? CompileStep.MAIN : CompileStep.TEST)) continue;
            if (execution.getConfiguration() instanceof Xpp3Dom config && !compilesApart(execution))
                configs.add(config);
        }
        for (Xpp3Dom config : configs) {
            Xpp3Dom list = config.getChild(element);
            if (list == null) continue;
            for (Xpp3Dom child : list.getChildren()) {
                String glob = usable(text(child));
                if (glob != null) out.add(glob.trim());
            }
        }
        return List.copyOf(out);
    }

    /** Whether a compiler execution writes {@code META-INF/versions/} ({@code <multiReleaseOutput>}): a [java.multi-release] entry. */
    static boolean multiReleaseOutput(Xpp3Dom config) {
        return EnvValues.parseBool(usable(text(config.getChild("multiReleaseOutput"))))
                .orElse(false);
    }

    /**
     * Whether a compiler-plugin execution is a compile of its own beside the lifecycle's, whose
     * settings are not the main compile's: a multi-release one ({@code [java.multi-release]}, {@link
     * MultiReleasePlugins}), or one of the module descriptor alone.
     */
    static boolean compilesApart(PluginExecution execution) {
        return execution.getConfiguration() instanceof Xpp3Dom config
                && (multiReleaseOutput(config) || descriptorAlone(execution, config));
    }

    /** Whether a further {@code compile} execution's {@code <includes>} name {@code module-info.java} and no other source. */
    static boolean descriptorAlone(PluginExecution execution, Xpp3Dom config) {
        Xpp3Dom includes = config.getChild("includes");
        if (includes == null || includes.getChildCount() == 0) return false;
        if ("default-compile".equals(execution.getId()) || compileStep(execution) != CompileStep.MAIN) return false;
        for (Xpp3Dom include : includes.getChildren()) {
            String glob = usable(text(include));
            if (glob == null || !namesDescriptor(glob.trim())) return false;
        }
        return true;
    }

    static boolean namesDescriptor(String glob) {
        return glob.equals("module-info.java") || glob.endsWith("/module-info.java");
    }

    /** The compiler plugin's configurations that reach the lifecycle's two compiles, its own first. */
    private static List<Xpp3Dom> lifecycleCompiles(Plugin compiler) {
        List<Xpp3Dom> out = new ArrayList<>();
        if (compiler.getConfiguration() instanceof Xpp3Dom dom) out.add(dom);
        for (PluginExecution execution : compiler.getExecutions()) {
            if (execution.getConfiguration() instanceof Xpp3Dom dom && !compilesApart(execution)) out.add(dom);
        }
        return out;
    }

    /**
     * The step an execution's goals bind: {@code compile} without {@code testCompile} is
     * compile-main, {@code testCompile} without {@code compile} is compile-test; no goals fall back
     * to Maven's default execution ids, and anything else reaches both.
     */
    private static CompileStep compileStep(PluginExecution execution) {
        List<String> goals = execution.getGoals();
        boolean compile = goals.contains("compile");
        boolean testCompile = goals.contains("testCompile");
        if (compile && !testCompile) return CompileStep.MAIN;
        if (testCompile && !compile) return CompileStep.TEST;
        if (goals.isEmpty()) {
            if ("default-compile".equals(execution.getId())) return CompileStep.MAIN;
            if ("default-testCompile".equals(execution.getId())) return CompileStep.TEST;
        }
        return CompileStep.BOTH;
    }

    /**
     * The compiler plugin's own boolean switches that stand for a javac flag: {@code <parameters>}
     * (set by the Spring Boot parent), {@code <enablePreview>} and {@code <failOnWarning>}. Each
     * lands once, whether the POM spelled it as a switch, in {@code <compilerArgs>}, or both.
     */
    static void collectCompilerSwitches(Xpp3Dom config, List<String> args) {
        for (Map.Entry<String, String> e : COMPILER_SWITCHES) {
            boolean on = EnvValues.parseBool(usable(text(config.getChild(e.getKey()))))
                    .orElse(false);
            if (on && !args.contains(e.getValue())) args.add(e.getValue());
        }
        // <proc> is javac's -proc: none, only, full; a later configuration's value replaces an
        // earlier one, as an execution's does the plugin's.
        String proc = usable(text(config.getChild("proc")));
        if (proc != null && PROC_VALUES.contains(proc)) {
            args.removeIf(a -> a.startsWith("-proc:"));
            args.add("-proc:" + proc);
        }
    }

    /** The values of maven-compiler-plugin's {@code <proc>}: javac's own. */
    private static final Set<String> PROC_VALUES = Set.of("none", "only", "full");

    static void collectCompilerArgs(Xpp3Dom config, List<String> args) {
        collectLegacyCompilerArgs(config, args);
        Xpp3Dom list = config.getChild("compilerArgs");
        if (list == null) return;
        boolean skipValue = false;
        for (Xpp3Dom arg : list.getChildren()) {
            String v = usable(arg.getValue());
            if (v == null) continue;
            if (skipValue) {
                skipValue = false;
                continue;
            }
            if (LEVEL_OPTIONS.contains(v)) {
                skipValue = true;
                continue;
            }
            if (!args.contains(v)) args.add(v);
        }
    }

    /**
     * The compiler plugin's older spellings, as the plugin turns them into javac arguments: each
     * {@code <compilerArguments>} child {@code <name>value</name>} is {@code -name value}, or {@code
     * -Aname=value} for a processor option, and {@code <compilerArgument>} is its words. Level
     * options are left to {@code java =}, as in {@code <compilerArgs>}.
     */
    private static void collectLegacyCompilerArgs(Xpp3Dom config, List<String> args) {
        Xpp3Dom map = config.getChild("compilerArguments");
        if (map != null) {
            for (Xpp3Dom child : map.getChildren()) {
                String key = child.getName().startsWith("-") ? child.getName() : "-" + child.getName();
                if (LEVEL_OPTIONS.contains(key)) continue;
                String value = usable(text(child));
                if (key.startsWith("-A") && value != null) {
                    addOnce(args, key + "=" + value.trim());
                } else {
                    addOnce(args, key);
                    if (value != null) args.add(value.trim());
                }
            }
        }
        String single = usable(text(config.getChild("compilerArgument")));
        if (single == null) return;
        String[] words = single.trim().split("\\s+");
        for (int i = 0; i < words.length; i++) {
            if (LEVEL_OPTIONS.contains(words[i])) {
                i++;
                continue;
            }
            addOnce(args, words[i]);
        }
    }

    private static void addOnce(List<String> args, String arg) {
        if (!args.contains(arg)) args.add(arg);
    }

    /**
     * The compiler plugin's {@code <annotationProcessorPaths>} as jk's two tables: {@code shared}
     * is compile-main's path ({@code [java.processor-dependencies]}), {@code test} what {@code
     * [java.test-processor-dependencies]} holds. With {@code testOwn} false the test table adds to the
     * shared path (empty when both compiles run the same path); with it true the test table is
     * compile-test's whole path ({@code inherit = false}), an empty one meaning testCompile hands
     * javac no processor path and discovers processors on its classpath.
     */
    record ProcessorPaths(List<Pom.Dep> shared, List<Pom.Dep> test, boolean testOwn) {
        /** Every path, the shared ones first. */
        List<Pom.Dep> all() {
            List<Pom.Dep> all = new ArrayList<>(shared);
            for (Pom.Dep path : test) {
                if (all.stream().noneMatch(p -> p.module().equals(path.module()))) all.add(path);
            }
            return all;
        }
    }

    /**
     * Every {@code <annotationProcessorPaths><path>} of the compiler plugin as a dependency, by the
     * compile step Maven runs it in. Each execution reads its own {@code <configuration>} merged over
     * the plugin's, as Maven configures a mojo, so an execution's list replaces the plugin's (or
     * appends to it under {@code combine.children="append"}). {@code default-compile} and {@code
     * default-testCompile} run whether the POM lists them or not, with the plugin's configuration
     * when it does not; another execution bound to a step runs beside the default one. A path
     * without a version takes the effective {@code dependencyManagement} pin for its GA, the way the
     * compiler plugin itself resolves it; nothing there leaves the version unusable.
     *
     * <p>When the two steps' paths match the result is today's single table. When compile-test's
     * path is compile-main's followed by more, the extras are the additive test table. Otherwise
     * compile-test's path is its own table ({@code testOwn}): a Helidon module whose {@code
     * default-compile} adds an API-stability enforcer to the plugin-level paths must not run it over
     * its tests.
     */
    static ProcessorPaths annotationProcessorPaths(Model model) {
        Optional<Plugin> compiler = lifecycleBoundPlugin(model, COMPILER);
        if (compiler.isEmpty()) return new ProcessorPaths(List.of(), List.of(), false);
        @Nullable Xpp3Dom pluginConfig = compiler.get().getConfiguration() instanceof Xpp3Dom c ? c : null;
        List<Pom.Dep> main = new ArrayList<>();
        List<Pom.Dep> test = new ArrayList<>();
        boolean mainDefault = false;
        boolean testDefault = false;
        List<PluginExecution> executions = compiler.get().getExecutions();
        for (PluginExecution execution : executions) {
            mainDefault |= "default-compile".equals(execution.getId());
            testDefault |= "default-testCompile".equals(execution.getId());
        }
        if (pluginConfig != null) {
            if (!mainDefault) collectProcessorPaths(model, pluginConfig, main);
            if (!testDefault) collectProcessorPaths(model, pluginConfig, test);
        }
        for (PluginExecution execution : executions) {
            if (compilesApart(execution)) continue;
            Xpp3Dom own =
                    execution.getConfiguration() instanceof Xpp3Dom c ? new Xpp3Dom(c) : new Xpp3Dom("configuration");
            Xpp3Dom config = pluginConfig == null ? own : Xpp3Dom.mergeXpp3Dom(own, pluginConfig);
            CompileStep step = compileStep(execution);
            if (step != CompileStep.TEST) collectProcessorPaths(model, config, main);
            if (step != CompileStep.MAIN) collectProcessorPaths(model, config, test);
        }
        List<Pom.Dep> shared = distinct(main);
        List<Pom.Dep> testPath = distinct(test);
        if (modules(shared).equals(modules(testPath))) return new ProcessorPaths(shared, List.of(), false);
        if (testPath.size() > shared.size()
                && modules(testPath.subList(0, shared.size())).equals(modules(shared))) {
            return new ProcessorPaths(shared, testPath.subList(shared.size(), testPath.size()), false);
        }
        return new ProcessorPaths(shared, testPath, true);
    }

    /** {@code paths} with each module's first entry alone. */
    private static List<Pom.Dep> distinct(List<Pom.Dep> paths) {
        Map<String, Pom.Dep> first = new LinkedHashMap<>();
        for (Pom.Dep path : paths) first.putIfAbsent(path.module(), path);
        return new ArrayList<>(first.values());
    }

    private static List<String> modules(List<Pom.Dep> paths) {
        return paths.stream().map(Pom.Dep::module).toList();
    }

    private static void collectProcessorPaths(Model model, Xpp3Dom config, List<Pom.Dep> paths) {
        Xpp3Dom list = config.getChild("annotationProcessorPaths");
        if (list == null) return;
        for (Xpp3Dom path : list.getChildren()) {
            String group = usable(text(path.getChild("groupId")));
            String artifact = usable(text(path.getChild("artifactId")));
            if (group == null || artifact == null) continue;
            String version = usable(text(path.getChild("version")));
            if (version == null) version = managedVersion(model, group, artifact);
            paths.add(new Pom.Dep(
                    group, artifact, version, null, false, usable(text(path.getChild("classifier"))), null, List.of()));
        }
    }

    /** The effective {@code dependencyManagement} pin for {@code group:artifact}, when there is one. */
    static @Nullable String managedVersion(Model model, String group, String artifact) {
        DependencyManagement dm = model.getDependencyManagement();
        if (dm == null) return null;
        for (Dependency d : dm.getDependencies()) {
            if (group.equals(d.getGroupId()) && artifact.equals(d.getArtifactId())) return usable(d.getVersion());
        }
        return null;
    }

    /**
     * A deliberate toolchain pin: {@code maven-toolchains-plugin}'s {@code <toolchains><jdk>} or the
     * compiler plugin's {@code <jdkToolchain>}, as jk's {@code jdk} spec ({@code temurin-17},
     * {@code 17}). Empty when the POM names no toolchain — a compiler level alone is not a pin.
     */
    static Optional<String> toolchainJdk(Model model) {
        for (String artifactId : new String[] {"maven-toolchains-plugin", COMPILER}) {
            Optional<Plugin> plugin = plugin(model, artifactId);
            if (plugin.isEmpty()) continue;
            for (Xpp3Dom config : configurations(plugin.get())) {
                List<Xpp3Dom> jdks = new ArrayList<>();
                visit(config, "jdkToolchain", jdks::add);
                visit(config, "toolchains", toolchains -> {
                    Xpp3Dom jdk = toolchains.getChild("jdk");
                    if (jdk != null) jdks.add(jdk);
                });
                for (Xpp3Dom jdk : jdks) {
                    Optional<String> spec = jdkSpec(jdk);
                    if (spec.isPresent()) return spec;
                }
            }
        }
        return Optional.empty();
    }

    /** {@code <version>17</version><vendor>temurin</vendor>} → {@code temurin-17}; a range keeps its lower bound. */
    private static Optional<String> jdkSpec(Xpp3Dom jdk) {
        String version = usable(text(jdk.getChild("version")));
        if (version == null) return Optional.empty();
        Optional<Integer> major = javaLevel(version.replaceFirst("^[\\[(]", "").split("[,)\\]]", 2)[0]);
        if (major.isEmpty()) return Optional.empty();
        String vendor = usable(text(jdk.getChild("vendor")));
        return Optional.of(vendor == null ? Integer.toString(major.get()) : vendor + "-" + major.get());
    }

    /** {@code 17} → 17; the {@code 1.8} spelling → 8. */
    static Optional<Integer> javaLevel(@Nullable String value) {
        if (value == null || value.isBlank() || value.contains("${")) return Optional.empty();
        String v = value.trim();
        if (v.startsWith("1.")) v = v.substring(2);
        try {
            return Optional.of(Integer.parseInt(v));
        } catch (NumberFormatException e) {
            return Optional.empty();
        }
    }

    /** A declared {@code kotlin-maven-plugin}; {@code version} is null when nothing in the chain pins it. */
    record Kotlin(@Nullable String version) {}

    /**
     * Whether the module's main tree carries Java sources for javac beside the Kotlin plugin: a
     * {@code .java} file under {@link #mainSourceDirectory}. A model with no directory behind it
     * (an archive's POM) is judged by the plugin's executions — one that never binds the {@code
     * compile} goal leaves the main tree to javac.
     */
    static boolean javaMainSources(Model model) {
        File dir = model.getProjectDirectory();
        if (dir != null) {
            return Languages.anySourceUnder(dir.toPath().resolve(mainSourceDirectory(model)), ".java");
        }
        Optional<Plugin> kotlin = plugin(model, "kotlin-maven-plugin");
        return kotlin.isPresent()
                && kotlin.get().getExecutions().stream()
                        .noneMatch(e -> e.getGoals().contains("compile"));
    }

    /** The module-relative main source directory: {@code <build><sourceDirectory>}, else {@code src/main/java}. */
    static String mainSourceDirectory(Model model) {
        Build build = model.getBuild();
        String declared = build == null ? null : usable(build.getSourceDirectory());
        if (declared == null) return "src/main/java";
        File dir = model.getProjectDirectory();
        Path path = Path.of(declared);
        if (dir != null && path.isAbsolute() && path.startsWith(dir.toPath())) {
            return dir.toPath().relativize(path).toString().replace('\\', '/');
        }
        return declared.replace('\\', '/');
    }

    /**
     * The module-relative {@code <build><testSourceDirectory>} when it is a directory under the
     * module that neither of jk's layouts takes for tests ({@code src/test/java}, {@code test/src});
     * null otherwise.
     */
    static @Nullable String testSourceDirectory(Model model) {
        Build build = model.getBuild();
        String declared = build == null ? null : usable(build.getTestSourceDirectory());
        File dir = model.getProjectDirectory();
        if (declared == null || dir == null) return null;
        Path path = Path.of(declared);
        Path abs = path.isAbsolute() ? path : dir.toPath().resolve(path);
        if (!abs.normalize().startsWith(dir.toPath().normalize()) || !Files.isDirectory(abs)) return null;
        String rel =
                dir.toPath().normalize().relativize(abs.normalize()).toString().replace('\\', '/');
        return rel.isEmpty() || rel.equals("src/test/java") || rel.equals("test/src") ? null : rel;
    }

    /**
     * The Kotlin plugin when declared, with the plugin's own version, else the {@code
     * kotlin.version} property. Empty when the plugin is absent (a Java project).
     */
    static Optional<Kotlin> kotlin(Model model) {
        Optional<Plugin> plugin = plugin(model, "kotlin-maven-plugin");
        if (plugin.isEmpty()) return Optional.empty();
        String version = usable(plugin.get().getVersion());
        if (version == null) {
            Properties props = model.getProperties();
            version = usable(props.getProperty("kotlin.version"));
            if (version == null) version = usable(props.getProperty("kotlin.compiler.version"));
        }
        return Optional.of(new Kotlin(version));
    }

    /**
     * The application main class: the first {@code <mainClass>} in any plugin configuration
     * (jar / assembly / shade / exec / boot), else a {@code start-class}-style property.
     */
    static @Nullable String mainClass(Model model) {
        List<String> found = new ArrayList<>();
        for (Plugin plugin : configuredPlugins(model)) {
            for (Xpp3Dom config : configurations(plugin)) {
                visit(config, "mainClass", node -> {
                    String v = usable(node.getValue());
                    // javafx-maven-plugin names a modular main as module/class; the class is the main.
                    if (v != null) found.add(v.substring(v.indexOf('/') + 1));
                });
            }
            if (!found.isEmpty()) return found.getFirst();
        }
        for (String key : MAIN_CLASS_PROPERTIES) {
            String v = usable(model.getProperties().getProperty(key));
            if (v != null) return v;
        }
        return null;
    }

    /**
     * Custom jar-manifest attributes from every {@code <archive><manifestEntries>} (jar / assembly
     * / shade). {@code Main-Class} is excluded — it routes to {@code [java.application].main}.
     */
    static Map<String, String> manifestEntries(Model model) {
        Map<String, String> attrs = new LinkedHashMap<>();
        for (Plugin plugin : configuredPlugins(model)) {
            for (Xpp3Dom config : configurations(plugin)) {
                visit(config, "manifestEntries", entries -> {
                    for (Xpp3Dom entry : entries.getChildren()) {
                        String value = usable(entry.getValue());
                        if (value == null || entry.getName().equalsIgnoreCase("Main-Class")) continue;
                        attrs.put(entry.getName(), value);
                    }
                });
            }
        }
        return attrs;
    }

    /**
     * The Maven profile whose declaration is what makes {@code plugin} do anything: the effective
     * model declares it bare (no executions, no configuration of its own) and a profile of this POM
     * or of an ancestor carries its executions or configuration under {@code <plugins>} or {@code
     * <pluginManagement>}. That profile is not active here, else its payload would be in the
     * effective model, so under Maven the plugin runs only with {@code -P}. Empty when the plugin
     * carries executions or configuration itself, or when no profile adds any.
     */
    static Optional<String> boundOnlyInProfile(EffectiveModel em, Plugin plugin) {
        if (bound(plugin)) return Optional.empty();
        String artifactId = plugin.getArtifactId();
        List<Model> chain = new ArrayList<>();
        chain.add(em.raw());
        for (EffectiveModel.Ancestor ancestor : em.ancestors()) chain.add(ancestor.raw());
        for (Model model : chain) {
            for (Profile profile : model.getProfiles()) {
                if (profile.getBuild() != null && bindsPlugin(profile.getBuild(), artifactId)) {
                    String id = profile.getId();
                    return Optional.of(id == null || id.isBlank() ? "<unnamed>" : id);
                }
            }
        }
        return Optional.empty();
    }

    /** Whether the plugin carries an execution or a configuration of its own. */
    private static boolean bound(Plugin plugin) {
        return !plugin.getExecutions().isEmpty()
                || (plugin.getConfiguration() instanceof Xpp3Dom dom && dom.getChildCount() > 0);
    }

    /** Whether {@code build}'s plugins or plugin management carry a bound declaration of {@code artifactId}. */
    private static boolean bindsPlugin(BuildBase build, String artifactId) {
        List<Plugin> declared = new ArrayList<>(build.getPlugins());
        if (build.getPluginManagement() != null)
            declared.addAll(build.getPluginManagement().getPlugins());
        return declared.stream().anyMatch(p -> artifactId.equals(p.getArtifactId()) && bound(p));
    }

    /**
     * The jar plugin's {@code <excludes>} for the module's own jar, as {@code [java.jar] exclude}: the
     * plugin's configuration and its {@code default-jar} execution's (an execution of its own makes
     * another jar). Globs over entry names in Maven's spelling ({@code **}{@code /Foo*}), which
     * {@code [java.jar] exclude} reads alike. Empty when the jar plugin leaves nothing out.
     */
    static List<String> jarExcludes(Model model) {
        Optional<Plugin> jar = lifecycleBoundPlugin(model, JAR);
        if (jar.isEmpty()) return List.of();
        List<Xpp3Dom> configs = new ArrayList<>();
        if (jar.get().getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
        for (PluginExecution execution : jar.get().getExecutions()) {
            if ("default-jar".equals(execution.getId()) && execution.getConfiguration() instanceof Xpp3Dom dom)
                configs.add(dom);
        }
        List<String> out = new ArrayList<>();
        for (Xpp3Dom config : configs) {
            Xpp3Dom excludes = config.getChild("excludes");
            if (excludes == null) continue;
            for (Xpp3Dom exclude : excludes.getChildren()) {
                String glob = usable(exclude.getValue());
                if (glob == null || glob.contains("${")) continue;
                glob = glob.strip().replace('\\', '/');
                while (glob.startsWith("/")) glob = glob.substring(1);
                if (!glob.isEmpty() && !out.contains(glob)) out.add(glob);
            }
        }
        return List.copyOf(out);
    }

    /** The plugin's configuration followed by each execution's, in declaration order. */
    static List<Xpp3Dom> configurations(Plugin plugin) {
        List<Xpp3Dom> out = new ArrayList<>();
        if (plugin.getConfiguration() instanceof Xpp3Dom dom) out.add(dom);
        for (PluginExecution execution : plugin.getExecutions()) {
            if (execution.getConfiguration() instanceof Xpp3Dom dom) out.add(dom);
        }
        return out;
    }

    /** Depth-first over {@code node}, calling {@code sink} on every element named {@code name}. */
    static void visit(Xpp3Dom node, String name, Consumer<Xpp3Dom> sink) {
        if (name.equals(node.getName())) {
            sink.accept(node);
            return;
        }
        for (Xpp3Dom child : node.getChildren()) visit(child, name, sink);
    }

    static @Nullable String text(@Nullable Xpp3Dom node) {
        return node == null ? null : node.getValue();
    }

    /** The usable text of {@code parent}'s child {@code name}; null when absent, blank or a placeholder. */
    static @Nullable String child(@Nullable Xpp3Dom parent, String name) {
        return parent == null ? null : usable(text(parent.getChild(name)));
    }

    /** Trimmed, or null when blank or still a {@code ${...}} placeholder. */
    static @Nullable String usable(@Nullable String value) {
        if (value == null) return null;
        String v = value.trim();
        return v.isEmpty() || v.contains("${") ? null : v;
    }
}
