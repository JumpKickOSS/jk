// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ImportedCompiler;
import cc.jumpkick.compat.ImportedKotlin;
import cc.jumpkick.compat.ImportedKotlinc;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.model.BuildBlock.KotlinPluginDecl;
import cc.jumpkick.model.KotlincConfig;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.version.LanguageCompiler;
import java.io.File;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.stream.Stream;
import org.apache.maven.model.Dependency;
import org.apache.maven.model.DependencyManagement;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * What the Kotlin, Groovy and Scala plugins say of their compiles. {@code kotlin-maven-plugin}'s
 * {@code <compilerPlugins>} are {@code [[java.kotlin-plugins]]}, its arguments {@code [java.kotlinc]}. A module with Groovy or Scala sources names the version it compiles with, the one
 * its library dependency pins, or the one jk advises when that is below its minimum.
 */
final class LanguagePlugins {

    private static final String KOTLIN = "kotlin-maven-plugin";

    /** A compiler plugin as {@code <plugin>} names it: its jar, its id, and the option the name stands for. */
    private record Known(String artifact, String id, List<String> options) {}

    private static final Known ALL_OPEN = new Known("allopen", "org.jetbrains.kotlin.allopen", List.of());
    private static final Known NO_ARG = new Known("noarg", "org.jetbrains.kotlin.noarg", List.of());

    private static final Map<String, Known> COMPILER_PLUGINS = Map.of(
            "all-open", ALL_OPEN,
            "spring", new Known(ALL_OPEN.artifact(), ALL_OPEN.id(), List.of("preset=spring")),
            "no-arg", NO_ARG,
            "jpa", new Known(NO_ARG.artifact(), NO_ARG.id(), List.of("preset=jpa")),
            "sam-with-receiver", new Known("sam-with-receiver", "org.jetbrains.kotlin.samWithReceiver", List.of()),
            "kotlinx-serialization", new Known("serialization", "org.jetbrains.kotlinx.serialization", List.of()));

    /** The parameters that stand for a kotlinc argument, besides {@code <args>}, and the property each reads. */
    private static final List<Parameter> KOTLINC = List.of(
            new Parameter("languageVersion", "kotlin.compiler.languageVersion", "-language-version", false),
            new Parameter("apiVersion", "kotlin.compiler.apiVersion", "-api-version", false),
            new Parameter("javaParameters", "kotlin.compiler.javaParameters", "-java-parameters", true),
            new Parameter("nowarn", "", "-nowarn", true),
            new Parameter("moduleName", "", "-module-name", false));

    private record Parameter(String element, String property, String argument, boolean isSwitch) {}

    private LanguagePlugins() {}

    /** The Kotlin compiler plugins the module's compiles run, what jk cannot run a row. */
    static List<KotlinPluginDecl> kotlinPlugins(Model model, ImportReport.Builder report) {
        Optional<Plugin> kotlin = PluginFacts.plugin(model, KOTLIN);
        if (kotlin.isEmpty()) return List.of();
        List<Xpp3Dom> configs = PluginFacts.configurations(kotlin.get());
        Map<String, Set<String>> named = new LinkedHashMap<>();
        for (Xpp3Dom config : configs) {
            for (String name : values(config.getChild("compilerPlugins")))
                named.computeIfAbsent(name, n -> new LinkedHashSet<>());
        }
        List<String> unread = new ArrayList<>();
        for (Xpp3Dom config : configs) {
            for (String option : values(config.getChild("pluginOptions"))) {
                int colon = option.indexOf(':');
                Set<String> options = colon < 0 ? null : named.get(option.substring(0, colon));
                if (options != null) options.add(option.substring(colon + 1));
                else if (!unread.contains(option)) unread.add(option);
            }
        }
        Map<String, Known> byId = new LinkedHashMap<>();
        Map<String, Set<String>> options = new LinkedHashMap<>();
        for (Map.Entry<String, Set<String>> e : named.entrySet()) {
            Known known = COMPILER_PLUGINS.get(e.getKey());
            if (known == null) {
                unread.add(e.getKey());
                continue;
            }
            byId.putIfAbsent(known.id(), known);
            Set<String> all = options.computeIfAbsent(known.id(), id -> new LinkedHashSet<>());
            all.addAll(known.options());
            all.addAll(e.getValue());
        }
        if (!unread.isEmpty()) {
            report.warning(KOTLIN + " <compilerPlugins> " + String.join(", ", unread)
                    + ": not imported; add each compiler plugin's jar as a [[java.kotlin-plugins]] entry");
        }
        List<KotlinPluginDecl> out = new ArrayList<>();
        byId.forEach((id, known) -> out.add(new KotlinPluginDecl(
                id,
                "org.jetbrains.kotlin:kotlin-" + known.artifact() + "-compiler-plugin-embeddable",
                List.copyOf(options.getOrDefault(id, Set.of())))));
        return out;
    }

    /**
     * The arguments of the plugin's {@code compile} and {@code test-compile} runs as {@code
     * [java.kotlinc]}: each run's {@code <args>} and the parameters that stand for one, configured as
     * Maven does, the execution's over the plugin's. {@code wrote} is the Kotlin the import writes.
     */
    static KotlincConfig kotlinc(Model model, @Nullable VersionSelector wrote, ImportReport.Builder report) {
        Optional<Plugin> kotlin = PluginFacts.plugin(model, KOTLIN);
        if (kotlin.isEmpty()) return KotlincConfig.EMPTY;
        List<String> main = arguments(kotlin.get(), "compile", model);
        List<String> test = arguments(kotlin.get(), "test-compile", model);
        String declared = PluginFacts.usable(kotlin.get().getVersion());
        return ImportedKotlinc.table(
                KOTLIN + " compiler arguments",
                ImportedKotlinc.of(main, declared, wrote),
                ImportedKotlinc.of(test, declared, wrote),
                report);
    }

    /** What the runs of {@code goal} are given; a goal no execution names runs with the plugin's own configuration. */
    private static List<String> arguments(Plugin kotlin, String goal, Model model) {
        Xpp3Dom shared = kotlin.getConfiguration() instanceof Xpp3Dom c ? c : new Xpp3Dom("configuration");
        List<Xpp3Dom> configs = new ArrayList<>();
        for (PluginExecution execution : kotlin.getExecutions()) {
            if (!execution.getGoals().contains(goal) || !CompilerRuns.runs(execution)) continue;
            configs.add(
                    execution.getConfiguration() instanceof Xpp3Dom own
                            ? Xpp3Dom.mergeXpp3Dom(new Xpp3Dom(own), shared)
                            : shared);
        }
        if (configs.isEmpty()) configs.add(shared);
        List<String> out = new ArrayList<>();
        for (Xpp3Dom config : configs) {
            out.addAll(values(config.getChild("args")));
            for (Parameter p : KOTLINC) {
                String value = PluginFacts.child(config, p.element());
                if (value == null && !p.property().isEmpty())
                    value = PluginFacts.usable(model.getProperties().getProperty(p.property()));
                if (value == null) continue;
                if (!p.isSwitch()) out.addAll(List.of(p.argument(), value.trim()));
                else if (EnvValues.parseBool(value).orElse(false)) out.add(p.argument());
            }
        }
        return out;
    }

    /**
     * {@code paths} with what {@code kotlin-maven-plugin}'s {@code kapt} goals run: jk has no kapt, and
     * runs those that are KSP processors as well over Kotlin and the others over the Java alone.
     */
    static PluginFacts.ProcessorPaths kapt(Model model, PluginFacts.ProcessorPaths paths, ImportReport.Builder report) {
        List<Pom.Dep> main = kaptPaths(model, "kapt");
        List<Pom.Dep> test = kaptPaths(model, "test-kapt");
        if (main.isEmpty() && test.isEmpty()) return paths;
        Set<String> named = new LinkedHashSet<>();
        for (Pom.Dep path : main) named.add(path.module());
        for (Pom.Dep path : test) named.add(path.module());
        report.warning(ImportedKotlin.kapt(KOTLIN + "'s kapt", named));
        main.addAll(0, paths.shared());
        test.addAll(0, paths.test());
        List<Pom.Dep> shared = PluginFacts.distinct(main);
        List<Pom.Dep> own = PluginFacts.distinct(test);
        if (!paths.testOwn())
            own.removeIf(t -> shared.stream().anyMatch(s -> s.module().equals(t.module())));
        return new PluginFacts.ProcessorPaths(shared, own, paths.testOwn());
    }

    private static List<Pom.Dep> kaptPaths(Model model, String goal) {
        List<Pom.Dep> paths = new ArrayList<>();
        Optional<Plugin> kotlin = PluginFacts.plugin(model, KOTLIN);
        if (kotlin.isEmpty()) return paths;
        for (PluginExecution execution : kotlin.get().getExecutions()) {
            if (!execution.getGoals().contains(goal) || !CompilerRuns.runs(execution)) continue;
            Xpp3Dom shared = kotlin.get().getConfiguration() instanceof Xpp3Dom c ? c : null;
            Xpp3Dom own = execution.getConfiguration() instanceof Xpp3Dom c ? new Xpp3Dom(c) : null;
            Xpp3Dom config = own == null ? shared : shared == null ? own : Xpp3Dom.mergeXpp3Dom(own, shared);
            if (config != null) PluginFacts.collectProcessorPaths(model, config, paths);
        }
        return paths;
    }

    static final String GMAVENPLUS = "gmavenplus-plugin";

    static final String SCALA = "scala-maven-plugin";

    /** {@link #SCALA} before 3.0. */
    static final String SCALA_OLD = "maven-scala-plugin";

    /** The goals of {@link #GMAVENPLUS} that compile; the others run scripts and shells. */
    private static final List<String> GROOVY_COMPILES = List.of("compile", "compileTests");

    /** The goals that set a compile up or clean up after it, which jk needs no key for. */
    private static final Set<String> AROUND_A_COMPILE = Set.of(
            "addSources", "addTestSources", "generateStubs", "generateTestStubs", "removeStubs", "removeTestStubs");

    private static final List<String> GROOVY_LIBRARIES = List.of(
            "org.apache.groovy:groovy",
            "org.codehaus.groovy:groovy",
            "org.apache.groovy:groovy-all",
            "org.codehaus.groovy:groovy-all",
            "org.apache.groovy:groovy-bom");

    private static final String KOTLIN_LIBRARY = "org.jetbrains.kotlin:kotlin-stdlib";

    private static final List<String> SCALA_LIBRARIES =
            List.of("org.scala-lang:scala3-library_3", "org.scala-lang:scala-library");

    /**
     * The Groovy the module's sources compile with: by {@link #GMAVENPLUS}, or by another plugin when the
     * module has the library. Null without Groovy sources, or without a compile or a version for them.
     */
    static @Nullable VersionSelector groovy(Model model, ImportReport.Builder report) {
        List<String> goals = PluginFacts.plugin(model, GMAVENPLUS).stream()
                .flatMap(p -> p.getExecutions().stream())
                .flatMap(e -> e.getGoals().stream())
                .distinct()
                .toList();
        List<String> others = goals.stream()
                .filter(g -> !GROOVY_COMPILES.contains(g) && !AROUND_A_COMPILE.contains(g))
                .toList();
        if (!others.isEmpty()) {
            report.warning(GMAVENPLUS + " goals " + String.join(", ", others) + ": not imported");
        }
        return compiler(
                LanguageCompiler.GROOVY,
                model,
                ".groovy",
                goals.stream().anyMatch(GROOVY_COMPILES::contains),
                libraryVersion(model, GROOVY_LIBRARIES),
                report);
    }

    /** The Scala the module's sources compile with, as {@link #groovy}; {@code <scalaVersion>} goes first. */
    static @Nullable VersionSelector scala(Model model, ImportReport.Builder report) {
        Optional<Plugin> plugin = Stream.of(SCALA, SCALA_OLD)
                .flatMap(id -> PluginFacts.plugin(model, id).stream())
                .findFirst();
        String version = plugin.stream()
                .flatMap(p -> PluginFacts.configurations(p).stream())
                .map(c -> c.getChild("scalaVersion"))
                .filter(Objects::nonNull)
                .map(Xpp3Dom::getValue)
                .map(PluginFacts::usable)
                .filter(Objects::nonNull)
                .findFirst()
                .orElseGet(() -> libraryVersion(model, SCALA_LIBRARIES));
        return compiler(LanguageCompiler.SCALA, model, ".scala", plugin.isPresent(), version, report);
    }

    private static @Nullable VersionSelector compiler(
            LanguageCompiler compiler,
            Model model,
            String suffix,
            boolean compiled,
            @Nullable String version,
            ImportReport.Builder report) {
        File dir = model.getProjectDirectory();
        if (dir == null ? !compiled : !inMain(model, dir.toPath(), suffix)) return null;
        if (version != null) return ImportedCompiler.accepted(compiler, VersionSelector.parse(version), report);
        return compiled ? ImportedCompiler.unnamed(compiler, report) : null;
    }

    /**
     * The Groovy and Scala libraries of {@code deps} older than the compilers written for {@code
     * project} move with them. A language only the tests are written in has no compiler in the
     * manifest, for that would put its library beside the main classes: it is the tests' own
     * dependency, raised when jk does not drive its version.
     */
    static void raiseLibraries(
            Model model,
            Project project,
            Map<Scope, List<cc.jumpkick.model.Dependency>> deps,
            ImportReport.Builder report) {
        if (project.groovy() != null) {
            ImportedCompiler.raiseLibraries(LanguageCompiler.GROOVY, deps, project.groovy(), report);
        } else {
            raiseTestLibraries(LanguageCompiler.GROOVY, model, ".groovy", GROOVY_LIBRARIES, deps, report);
        }
        if (project.scala() != null) {
            ImportedCompiler.raiseLibraries(LanguageCompiler.SCALA, deps, project.scala(), report);
        } else {
            raiseTestLibraries(LanguageCompiler.SCALA, model, ".scala", SCALA_LIBRARIES, deps, report);
        }
    }

    private static void raiseTestLibraries(
            LanguageCompiler compiler,
            Model model,
            String suffix,
            List<String> libraries,
            Map<Scope, List<cc.jumpkick.model.Dependency>> deps,
            ImportReport.Builder report) {
        File dir = model.getProjectDirectory();
        if (dir == null || !inTests(model, dir.toPath(), suffix)) return;
        String version = libraryVersion(model, libraries);
        if (version == null) version = ImportedCompiler.testLibraryFor(compiler, deps);
        if (version != null)
            ImportedCompiler.raiseTestLibraries(compiler, deps, VersionSelector.parse(version), report);
    }

    /** The version of kotlin-stdlib a build manages, a BOM it imports included; null where it manages none. */
    static @Nullable String kotlinLibrary(Model model) {
        DependencyManagement managed = model.getDependencyManagement();
        if (managed == null) return null;
        return managed.getDependencies().stream()
                .filter(d ->
                        KOTLIN_LIBRARY.equals(d.getGroupId() + ":" + d.getArtifactId()) && d.getClassifier() == null)
                .map(d -> PluginFacts.usable(d.getVersion()))
                .filter(Objects::nonNull)
                .findFirst()
                .orElse(null);
    }

    /** The version of the first of {@code modules} the POM depends on or manages. */
    private static @Nullable String libraryVersion(Model model, List<String> modules) {
        DependencyManagement managed = model.getDependencyManagement();
        for (String module : modules) {
            Optional<String> version = Stream.concat(
                            model.getDependencies().stream(),
                            managed == null ? Stream.empty() : managed.getDependencies().stream())
                    .filter(d -> module.equals(d.getGroupId() + ":" + d.getArtifactId()))
                    .map(Dependency::getVersion)
                    .map(PluginFacts::usable)
                    .filter(Objects::nonNull)
                    .findFirst();
            if (version.isPresent()) return version.get();
        }
        return null;
    }

    private static boolean inMain(Model model, Path dir, String suffix) {
        return Languages.anySourceUnder(dir.resolve("src/main"), suffix)
                || Languages.anySourceUnder(dir.resolve(PluginFacts.mainSourceDirectory(model)), suffix);
    }

    private static boolean inTests(Model model, Path dir, String suffix) {
        String declared = PluginFacts.testSourceDirectory(model);
        return Languages.anySourceUnder(dir.resolve("src/test"), suffix)
                || declared != null && Languages.anySourceUnder(dir.resolve(declared), suffix);
    }

    private static List<String> values(@Nullable Xpp3Dom list) {
        List<String> out = new ArrayList<>();
        if (list == null) return out;
        for (Xpp3Dom child : list.getChildren()) {
            String value = PluginFacts.text(child);
            if (value != null && !value.isBlank()) out.add(value.trim());
        }
        return out;
    }
}
