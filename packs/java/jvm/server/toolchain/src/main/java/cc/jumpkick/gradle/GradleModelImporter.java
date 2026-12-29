// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.CatalogShortNames;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ImportedCompiler;
import cc.jumpkick.compat.ImportedJUnit;
import cc.jumpkick.compat.ImportedKotlin;
import cc.jumpkick.compat.ImportedLombok;
import cc.jumpkick.compat.NodeImportMapping;
import cc.jumpkick.compat.PortablePaths;
import cc.jumpkick.compat.ProjectFolders;
import cc.jumpkick.compat.RepositoryUrls;
import cc.jumpkick.config.UserConfigEditor;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.FixtureRoots;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.mvn.BuildInfoPlugins;
import cc.jumpkick.mvn.ModuleRows;
import cc.jumpkick.mvn.PomDependencies;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.EnumMap;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.function.Function;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * The project model Gradle evaluated ({@link GradleModel}) as a jk workspace: the root manifest
 * names every compiled project as a module, each module's manifest carries the dependencies its
 * configurations declare — a sibling as a workspace edge — and every Gradle construct jk has no
 * shape for (a script-registered task, a custom configuration, a plugin nothing maps) is a row
 * naming it at the module that has it.
 */
final class GradleModelImporter {

    /** The xjc schema-compiler plugin, whose extension is the {@code [java.jaxb]} table. */
    static final String XJC_PLUGIN = "com.github.bjornvester.xjc";

    /** The Avro Gradle plugin and its base plugin. */
    static final String AVRO_PLUGIN = "com.github.davidmc24.gradle.plugin.avro";

    static final String AVRO_BASE_PLUGIN = "com.github.davidmc24.gradle.plugin.avro-base";

    /** Dokka's plugin of its Javadoc format alone, the format {@code [java.dokka]} is written with. */
    private static final String DOKKA_JAVADOC_PLUGIN = "org.jetbrains.dokka-javadoc";

    /** The plugin ids every project is asked about, beside the installed plugins' import rules. */
    static final List<String> KNOWN_PLUGINS = List.of(
            "java",
            "java-library",
            "application",
            "war",
            "groovy",
            "scala",
            "java-platform",
            "java-test-fixtures",
            "java-gradle-plugin",
            "antlr",
            "codenarc",
            "ear",
            "ivy-publish",
            "signing",
            "eclipse",
            "idea",
            "maven-publish",
            "jacoco",
            "checkstyle",
            "pmd",
            "org.jetbrains.kotlin.jvm",
            "org.jetbrains.kotlin.multiplatform",
            "org.jetbrains.kotlin.kapt",
            "org.jetbrains.kotlin.plugin.spring",
            "org.jetbrains.kotlin.plugin.jpa",
            GradleKotlin.SERIALIZATION,
            GradleKotlin.ALL_OPEN,
            GradleKotlin.NO_ARG,
            GradleKotlin.SAM_WITH_RECEIVER,
            GradleKotlin.POWER_ASSERT,
            "com.google.devtools.ksp",
            GradleImporter.DOKKA_PLUGIN,
            DOKKA_JAVADOC_PLUGIN,
            GradleImporter.GIT_PROPERTIES_PLUGIN,
            GradleQuarkus.PLUGIN,
            // Beside the plugins whose classes they share a package with, which say nothing of them.
            "org.springframework.boot.aot",
            "org.jetbrains.kotlin.js",
            "org.jetbrains.kotlin.android",
            "org.jetbrains.kotlin.native.cocoapods",
            "com.diffplug.spotless",
            "com.gradleup.shadow",
            "com.github.johnrengelman.shadow",
            "io.github.goooler.shadow",
            AVRO_PLUGIN,
            AVRO_BASE_PLUGIN,
            XJC_PLUGIN,
            GradleSchemaRegistry.PLUGIN,
            GradleSchemaTables.SCS_MULTIAPI);

    /** Plugin ids whose effect needs no row: implicit in jk, or absorbed by another mapping. */
    static final Set<String> SILENT_PLUGINS = Set.of(
            GradleNodeImport.PLUGIN,
            "java",
            "java-library",
            "application",
            "war",
            "maven-publish",
            "eclipse",
            "idea",
            "org.jetbrains.kotlin.jvm",
            "org.jetbrains.kotlin.plugin.spring",
            "org.jetbrains.kotlin.plugin.jpa",
            GradleKotlin.SERIALIZATION,
            GradleKotlin.ALL_OPEN,
            GradleKotlin.NO_ARG,
            GradleKotlin.SAM_WITH_RECEIVER,
            GradleKotlin.POWER_ASSERT,
            "org.jetbrains.kotlin.kapt",
            "com.gradleup.shadow",
            "com.github.johnrengelman.shadow",
            "io.github.goooler.shadow",
            "com.google.devtools.ksp",
            GradleImporter.DOKKA_PLUGIN,
            DOKKA_JAVADOC_PLUGIN,
            GradleImporter.GIT_PROPERTIES_PLUGIN,
            GradleQuarkus.PLUGIN,
            "java-test-fixtures",
            AVRO_PLUGIN,
            AVRO_BASE_PLUGIN,
            XJC_PLUGIN,
            GradleSchemaRegistry.PLUGIN,
            GradleSchemaTables.SCS_MULTIAPI);

    /** The plugins whose import rule only names them: the code that maps each is here. */
    private static final Set<String> MAPPED_RULES =
            Set.of(HibernateGradle.PLUGIN, JavafxGradle.PLUGIN, "io.spring.dependency-management");

    /** Plugin class-name prefixes the probed ids already account for. */
    static final List<String> MAPPED_PLUGIN_CLASSES = List.of(
            // Its arguments reach [java.javac] args (or [java.nullness]) through the compile tasks.
            "net.ltgt.gradle.errorprone",
            "org.jetbrains.kotlin.gradle",
            "org.jetbrains.kotlin.allopen.gradle",
            "org.jetbrains.kotlin.noarg.gradle",
            "org.jetbrains.kotlinx.serialization.gradle",
            "org.springframework.boot.gradle",
            "io.spring.gradle.dependencymanagement",
            "org.jetbrains.dokka",
            "com.google.devtools.ksp",
            "com.gorylenko",
            GradleQuarkus.PLUGIN,
            "com.github.jengelman.gradle.plugins.shadow",
            "com.github.bjornvester.xjc",
            "com.github.davidmc24.gradle.plugin.avro",
            "com.github.imflog.schema.registry",
            "com.sngular.api.generator");

    /** Configurations Gradle and its plugins declare for their own tooling, not the build's dependencies. */
    private static final List<String> TOOL_CONFIGURATION_PREFIXES = List.of(
            "kotlin",
            "dokka",
            "ksp",
            "kapt",
            "quarkus",
            "spotless",
            "checkstyle",
            "pmd",
            "jacoco",
            "errorprone",
            "detekt",
            "ktlint",
            "animalsniffer",
            "signatures",
            "japicmp",
            "xjc",
            "bootArchives",
            "default",
            "archives");

    /** The modules whose version is the Groovy a Gradle {@code groovy} plugin compiles with. */
    private static final List<String> GROOVY_LIBRARIES = List.of(
            "org.apache.groovy:groovy",
            "org.codehaus.groovy:groovy",
            "org.apache.groovy:groovy-all",
            "org.codehaus.groovy:groovy-all",
            "org.apache.groovy:groovy-bom",
            "org.codehaus.groovy:groovy-bom");

    /** The modules whose version is the Scala a {@code scala} plugin compiles with, Scala 3's own first. */
    private static final List<String> SCALA_LIBRARIES =
            List.of("org.scala-lang:scala3-library_3", "org.scala-lang:scala-library");

    private final GradleModel model;
    private final Path buildRoot;
    private final RefreshVersions refreshVersions;
    private final CatalogShortNames shortNames = CatalogShortNames.layered();
    private final ImportReport.Builder report = ImportReport.builder();
    private final ModuleRows rows = new ModuleRows();
    private final Map<String, PluginRules.Rule> importRules;
    /** Gradle project path → the jk module name the sibling edge uses. */
    private final Map<String, String> namesByPath = new LinkedHashMap<>();

    /** Per module path, what the dependency-management plugin gives beside the BOMs written. */
    private final Map<String, GradleBuildImport.ManagedVersions> managed = new LinkedHashMap<>();

    private final Map<String, RepositorySpec> repositories = new LinkedHashMap<>();
    /** The {@code ~/.jk/config.toml} tables that carry the credentials the build reads from the environment. */
    private final List<UserConfigEditor.CredentialTable> machineCredentials = new ArrayList<>();

    /** Every repository whose credential the build reads, which CI sends through its own variables. */
    private final Set<String> credentialed = new LinkedHashSet<>();
    /** The workspace root's {@code java} and {@code jdk}, which a member inherits rather than repeats; 0 for none. */
    private int rootJava;

    private @Nullable String rootJdk;

    /** Whether the build asks Maven Central before any other repository it declares. */
    private boolean centralFirst;

    /**
     * The repositories in the build's order. Central is jk's after every declared one, so it is
     * written first when the build asks it first: the others are not asked for what Central serves.
     */
    private List<RepositorySpec> declaredRepositories() {
        List<RepositorySpec> out = new ArrayList<>();
        if (centralFirst && !repositories.isEmpty()) out.add(RepositorySpec.MAVEN_CENTRAL);
        out.addAll(repositories.values());
        return out;
    }

    /** Whether the {@code mavenLocal()} row was written; one row however many projects declare it. */
    private boolean mavenLocal;

    private GradleModelImporter(GradleModel model, Path buildRoot, RefreshVersions refreshVersions) {
        this.model = model;
        this.buildRoot = buildRoot;
        this.refreshVersions = refreshVersions;
        try {
            this.importRules = PluginRules.forBuild(buildRoot);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /** The plugin ids the model query asks each project of the build at {@code buildRoot} about. */
    static List<String> probedPluginIds(Path buildRoot) throws IOException {
        Set<String> ids = new LinkedHashSet<>(KNOWN_PLUGINS);
        ids.addAll(PluginRules.forBuild(buildRoot).keySet());
        return List.copyOf(ids);
    }

    /**
     * Import the JSON the init script wrote for the build rooted at {@code buildRoot}; {@code
     * refreshVersions} is the build's {@code versions.properties}, which a {@code _} version reads.
     */
    static GradleBuildImport.Result importModel(String json, Path buildRoot, RefreshVersions refreshVersions) {
        return importModel(GradleModel.parse(json), buildRoot, refreshVersions);
    }

    /** As {@link #importModel(String, Path, RefreshVersions)}, of a model already parsed. */
    static GradleBuildImport.Result importModel(GradleModel model, Path buildRoot, RefreshVersions refreshVersions) {
        return new GradleModelImporter(model, buildRoot, refreshVersions).run();
    }

    private GradleBuildImport.Result run() {
        GradleModel.Project root = model.projects().stream()
                .filter(GradleModel.Project::isRoot)
                .findFirst()
                .orElseGet(() -> model.projects().getFirst());
        List<GradleModel.Project> members = new ArrayList<>();
        List<String> skipped = new ArrayList<>();
        List<GradleModel.Project> byPath = new ArrayList<>(model.projects());
        byPath.sort(Comparator.comparing(GradleModel.Project::path));
        for (GradleModel.Project p : byPath) {
            if (p.isRoot()) continue;
            if (p.applies("java-platform")) {
                report.warning(
                        p.path() + " (" + p.dir() + ") is a java-platform BOM, not a module: the modules that take"
                                + " it have its versions; publish it with jk export bom if needed");
            } else if (!p.hasJvmSources() && p.configurations().isEmpty()) {
                skipped.add(p.path());
            } else {
                members.add(p);
            }
        }
        if (!skipped.isEmpty()) {
            report.warning(String.join(", ", skipped) + ": no JVM plugin, nothing declared; not imported as modules");
        }
        for (GradleModel.IncludedBuild b : model.includedBuilds()) {
            report.warning("includeBuild " + b.dir() + ": not imported; run jk import in it for the modules it holds."
                    + " Plugins it gives this build have no jk form");
        }
        for (GradleModel.Unread u : model.unread()) unread(u, report);
        for (GradleModel.Repository r : model.settingsRepositories()) repository(r);
        if (members.isEmpty()) {
            for (GradleModel.Repository r : root.repositories()) repository(r);
            JkBuild single =
                    memberBuild(root, GradleModuleSettings.artifactName(root, report), "", declaredRepositories());
            return new GradleBuildImport.Result(single, Map.of(), finish(), machineCredentials, true, managed);
        }
        nameMembers(members);
        Project rootProject = rootProject(root, members);
        rootJava = rootProject.java();
        rootJdk = rootProject.jdk();
        Map<String, JkBuild> modules = new LinkedHashMap<>();
        for (GradleModel.Project p : members) {
            String name = Objects.requireNonNull(namesByPath.get(p.path()), p.path());
            modules.put(p.dir(), memberBuild(p, name, p.dir(), List.of()));
        }
        ImportReport.Builder rootRows = ImportReport.builder();
        boolean sources = holdsSources(root);
        if (sources || declaresDependencies(root)) {
            rootRows.warning("root project " + root.name() + " has its own "
                    + (!sources ? "dependencies" : declaresDependencies(root) ? "sources and dependencies" : "sources")
                    + ": not imported; move them into a module");
        }
        for (GradleModel.Unread u : root.unread()) unread(u, rootRows);
        reportPlugins(root, new LinkedHashSet<>(root.plugins()), importRules, rootRows);
        GradleOutputDirs.reportTasks(root, rootRows, Set.of());
        for (GradleModel.Repository r : root.repositories()) repository(r);
        rows.addAll("", rootRows.build());
        JkBuild rootBuild = JkBuild.builder(rootProject)
                .workspace(new Workspace(
                        members.stream().map(GradleModel.Project::dir).toList()))
                .repositories(declaredRepositories())
                .build();
        return new GradleBuildImport.Result(rootBuild, modules, finish(), machineCredentials, true, managed);
    }

    /** What the init script could not read is said; it may be what makes the imported build another one. */
    private static void unread(GradleModel.Unread u, ImportReport.Builder local) {
        local.warning("could not read " + u.what() + " (" + u.why() + "), so it is not imported; compare it by hand");
    }

    private ImportReport finish() {
        rows.flush(report);
        // CI has no ~/.jk/config.toml: each repository takes its credential from JK_REPO_<ID>_*.
        if (!credentialed.isEmpty()) {
            report.warning("on CI, set JK_REPO_<ID>_* for " + String.join(", ", credentialed));
        }
        return report.build();
    }

    /**
     * The jk name of each member: its Gradle project name, unless two members share one, in which
     * case each is named by its root-relative path with {@code /} as {@code -}, and a row says so.
     */
    private void nameMembers(List<GradleModel.Project> members) {
        Map<String, List<GradleModel.Project>> byName = new TreeMap<>();
        for (GradleModel.Project p : members)
            byName.computeIfAbsent(GradleModuleSettings.artifactName(p, report), k -> new ArrayList<>())
                    .add(p);
        for (Map.Entry<String, List<GradleModel.Project>> e : byName.entrySet()) {
            List<GradleModel.Project> carriers = e.getValue();
            if (carriers.size() == 1) {
                namesByPath.put(carriers.getFirst().path(), e.getKey());
                continue;
            }
            List<String> renamed = new ArrayList<>();
            for (GradleModel.Project p : carriers) {
                String name = p.dir().replace('/', '-');
                namesByPath.put(p.path(), name);
                renamed.add(p.dir() + " → `" + name + "`");
            }
            report.warning(String.join(
                            ", ",
                            carriers.stream().map(GradleModel.Project::dir).toList())
                    + " share the name " + e.getKey() + "; named by path instead: " + String.join(", ", renamed));
        }
    }

    /** The root's coordinates, filled from the members where Gradle left the root's blank or {@code unspecified}. */
    private Project rootProject(GradleModel.Project root, List<GradleModel.Project> members) {
        String group =
                root.group().isBlank() ? mostCommon(members, GradleModel.Project::group, "com.example") : root.group();
        String version = versionOf(root.version());
        if (version == null) version = mostCommon(members, p -> versionOf(p.version()), "0.1.0");
        Project.Builder builder =
                Project.builder(group, model.rootName().isBlank() ? root.name() : model.rootName(), version);
        String jdk = null;
        int java = 0;
        for (GradleModel.Project p : members) {
            String pin = GradleJdks.pin(p);
            if (Project.majorOf(pin) > Project.majorOf(jdk)) jdk = pin;
            java = Math.max(java, GradleLevels.raised(GradleLevels.main(p)));
        }
        if (jdk != null) builder.jdk(jdk);
        if (java > 0) builder.java(java);
        return builder.description(root.description()).build();
    }

    private static @Nullable String versionOf(String gradleVersion) {
        return gradleVersion.isBlank() || gradleVersion.equals("unspecified") ? null : gradleVersion;
    }

    private static String mostCommon(
            List<GradleModel.Project> members, Function<GradleModel.Project, @Nullable String> field, String fallback) {
        Map<String, Integer> counts = new LinkedHashMap<>();
        for (GradleModel.Project p : members) {
            String v = field.apply(p);
            if (v != null && !v.isBlank()) counts.merge(v, 1, Integer::sum);
        }
        return counts.entrySet().stream()
                .max(Map.Entry.comparingByValue())
                .map(Map.Entry::getKey)
                .orElse(fallback);
    }

    // --- one module ---------------------------------------------------------

    private JkBuild memberBuild(GradleModel.Project p, String name, String modulePath, List<RepositorySpec> repos) {
        Set<String> applied = new LinkedHashSet<>(p.plugins());
        ImportReport.Builder local = ImportReport.builder();
        Map<Scope, List<Dependency>> deps = new EnumMap<>(Scope.class);
        List<String> boms = bomPlatforms(p, applied, deps, local);
        boolean platformed = !boms.isEmpty();
        if (platformed) managed.put(modulePath, new GradleBuildImport.ManagedVersions(boms, managedAsResolved(p)));
        for (GradleModel.Unread u : p.unread()) unread(u, local);
        for (String what : p.notCarried()) local.warning(what + ": not imported");
        for (GradleModel.Configuration c : p.configurations()) mapConfiguration(p, c, deps, local, platformed);
        GradleProcessors processors = new GradleProcessors(
                p,
                p.sourceSets().stream()
                        .filter(s -> !s.name().equals("test") && suiteRoot(p, s) != null)
                        .toList(),
                holdsTests(p));
        processors.declare(
                deps,
                namesByPath,
                (scope, d) -> mapDependency(p, scope.tomlTable(), scope, d, deps, local, platformed));
        processors.report(local);
        shipped(p, deps, local);
        leftOut(p, deps, platformed);
        compileOnly(p, deps);
        ruled(p, deps, platformed, local);
        testsReach(p, deps, platformed, local);
        PomDependencies.uniquifyHandles(deps, local);
        deps.replaceAll((scope, declared) -> declared.stream()
                .map(d -> ImportedJUnit.raiseToEngineFloor(d, scope, local))
                .collect(Collectors.toCollection(ArrayList::new)));
        ImportedJUnit.tooOld(deps, p.resolved(), local);
        if (p.kotlinVersion() != null) {
            VersionSelector declared = VersionSelector.parse(p.kotlinVersion());
            ImportedKotlin.raisePins(
                    deps,
                    declared,
                    ImportedKotlin.resolved(declared, kotlinGraph(p), ImportReport.builder()),
                    local,
                    p.resolved());
        }
        for (GradleModel.Repository r : p.repositories()) repository(r);
        List<PluginConfig> plugins = new ArrayList<>(PluginRules.map(
                applied,
                p.pluginVersions(),
                p.ruled(),
                buildRoot.resolve(p.dir()),
                importRules,
                local,
                this::ruleCredential));
        PluginConfig quarkus = GradleQuarkus.map(p, buildRoot.resolve(p.dir()), local);
        if (quarkus != null) plugins.add(quarkus);
        PluginConfig hibernate = HibernateGradle.map(p, local);
        if (hibernate != null) plugins.add(hibernate);
        PluginConfig javafx = JavafxGradle.map(p, deps, local);
        if (javafx != null) plugins.add(javafx);
        GradleModel.Xjc xjc = p.xjc();
        if (xjc != null) plugins.add(GradleSchemaTables.jaxb(xjc, local));
        GradleModel.SchemaRegistry sr = p.schemaRegistry();
        GradleSchemaRegistry.Mapped registry = sr == null
                ? GradleSchemaRegistry.Mapped.NONE
                : GradleSchemaRegistry.map(sr, local, this::ruleCredential);
        if (registry.table() != null) plugins.add(registry.table());
        PluginConfig asyncApi = GradleSchemaTables.asyncApi(p, local);
        if (asyncApi != null) plugins.add(asyncApi);
        GradleModel.Avro avro = p.avro();
        boolean fromRegistry = plugins.stream().anyMatch(c -> c.id().equals("schema-registry"));
        if (avro != null) plugins.add(GradleSchemaTables.avro(p, avro, fromRegistry, registry.outputs(), local));
        plugins = merged(plugins);
        VersionSelector groovy = compilerOf(p, applied, LanguageCompiler.GROOVY, GROOVY_LIBRARIES, deps, local);
        VersionSelector scala = compilerOf(p, applied, LanguageCompiler.SCALA, SCALA_LIBRARIES, deps, local);
        Set<String> unreported = new LinkedHashSet<>(applied);
        unreported.remove("groovy");
        unreported.remove("scala");
        reportPlugins(p, unreported, importRules, local);
        GradleOutputDirs.Carried carried = GradleOutputDirs.carry(p, local);
        GradleOutputDirs.reportTasks(p, local, carried.tasks());
        reportSourceSets(p, local);

        String jdk = GradleJdks.pin(p);
        Map<String, String> versions = new HashMap<>(p.managedVersions());
        versions.putAll(p.resolved());
        ImportedLombok.tooOld(deps, versions, local);
        int java = GradleLevels.written(p, local);
        GradleJdks.reportVendor(p, local);
        String kotlin = p.kotlinVersion();
        Project.Builder project = Project.builder(
                        p.group().isBlank() ? "com.example" : p.group(),
                        name,
                        versionOf(p.version()) == null ? "0.1.0" : p.version())
                .kotlin(
                        kotlin == null
                                ? null
                                : ImportedKotlin.resolved(VersionSelector.parse(kotlin), kotlinGraph(p), local))
                .groovy(groovy)
                .scala(scala)
                .description(p.description() != null ? p.description() : GradleModuleSettings.pomDescription(p));
        // Only a toolchain the host JDK cannot stand in for is a `jdk` pin (see GradleJdks). A
        // Kotlin or Groovy module compiles Java only when `java` is declared, as Gradle compiles its
        // src/*/java: written when the module has Java sources, at the level of the JDK compiling
        // when Gradle names none. One of Kotlin alone has its jvmTarget. A member does not repeat the level or the JDK
        // its root declares.
        if (jdk != null && !jdk.equals(rootJdk)) project.jdk(jdk);
        int level = kotlin == null && groovy == null && scala == null
                ? java
                : hasJavaSources(p)
                        ? (java > 0 ? java : Runtime.version().feature())
                        : GradleLevels.raised(p.kotlinJvmTarget());
        if (level > 0 && level != rootJava) project.java(level);
        Map<String, String> manifest = new LinkedHashMap<>(p.manifest());
        manifest.remove("Manifest-Version");
        GradleContents.leaveOutBnd(p, manifest, local);
        String mainClass = p.mainClass() != null ? p.mainClass() : manifest.remove("Main-Class");
        manifest.remove("Main-Class");
        BuildBlock build = carried.into(BuildBlock.EMPTY.withFixtures(fixturesRoot(p, applied, local)));
        if (applied.contains("war")) build = build.withWar(warOf(p, name, local));
        if (p.bootBuildInfo() || applied.contains(GradleImporter.GIT_PROPERTIES_PLUGIN)) {
            build = build.withBuildInfo(BuildBlock.BuildInfo.DEFAULT);
            if (p.bootBuildInfo()) BuildInfoPlugins.reportBoot(report);
            else BuildInfoPlugins.reportGit(GradleImporter.GIT_PROPERTIES_PLUGIN, report);
        }
        if (applied.contains(GradleImporter.DOKKA_PLUGIN) || applied.contains(DOKKA_JAVADOC_PLUGIN)) {
            String dokka = dokkaVersion(p);
            if (dokka == null) local.warning("Dokka: no version found; add it to [java.dokka] by hand");
            else
                build = build.withDokka(
                        new BuildBlock.Dokka(VersionSelector.parse(dokka), BuildBlock.Dokka.Format.JAVADOC));
        }
        boolean shadow = applied.stream().anyMatch(GradleImporter.SHADOW_PLUGINS::contains)
                || !p.relocations().isEmpty();
        if (mainClass == null) {
            ShadowRelocations.reportLibrary(shadow, p.relocations(), local);
            if (!p.jvmArgs().isEmpty())
                local.warning("applicationDefaultJvmArgs " + String.join(" ", p.jvmArgs())
                        + ": not imported, for the build names no main class; add both to [java.application]");
        }
        PortablePaths paths = new PortablePaths(buildRoot.resolve(p.dir()), buildRoot);
        JkBuild.Builder builder = JkBuild.builder(project.build())
                .dependencies(new JkBuild.Dependencies(deps, processors.testsInherit()))
                .repositories(repos)
                .application(
                        mainClass == null
                                ? null
                                : new JkBuild.Application(
                                        mainClass,
                                        shadow,
                                        false,
                                        false,
                                        null,
                                        ShadowRelocations.map(p.relocations(), local),
                                        GradleModuleSettings.applicationJvmArgs(p, paths, local)))
                .build(build);
        for (PluginConfig config : plugins) builder.pluginConfig(config);
        JkBuild jkBuild = builder.build();
        if (!manifest.isEmpty()) jkBuild = jkBuild.withManifest(manifest);
        jkBuild = GradleModuleSettings.compilerArgs(
                p, jkBuild, p.sourceSets().stream().anyMatch(s -> suiteRoot(p, s) != null), paths, local);
        jkBuild = processors.unsearched(jkBuild, buildRoot.resolve(p.dir()), local);
        jkBuild = GradleLevels.apply(
                p,
                jkBuild,
                level == 0 ? 0 : java > 0 ? java : level,
                p.sourceSets().stream().filter(s -> compiledAsTests(p, s)).toList(),
                applied.contains("java-test-fixtures"),
                local);
        if (holdsTests(p)) {
            Project declared = jkBuild.project();
            jkBuild = GradleJdks.forTests(
                    p,
                    jkBuild,
                    declared.java() > 0 ? declared.java() : rootJava,
                    Project.majorOf(declared.jdk() != null ? declared.jdk() : rootJdk),
                    local);
        }
        GradleModuleSettings.suggestNullness(p, buildRoot.resolve(p.dir()), jkBuild, local);
        jkBuild = GradleModuleSettings.testJvm(p, jkBuild, paths, local);
        jkBuild = GradleModuleSettings.testScan(p, holdsTests(p), jkBuild, local);
        jkBuild = GradleTests.apply(p, buildRoot.resolve(p.dir()), jkBuild, paths, set -> suiteRoot(p, set), local);
        jkBuild = GradleContents.apply(p, buildRoot.resolve(p.dir()), jkBuild, local);
        // The sources of a root with modules are not imported, and its layout would be theirs too.
        if (!p.path().equals(":") || model.projects().size() == 1) {
            jkBuild = new GradleSourceFolders(p, buildRoot.resolve(p.dir()), dir -> writtenByMapped(p, dir), local)
                    .apply(jkBuild);
        }
        jkBuild =
                GradleKotlin.apply(p, applied, quarkus != null, jkBuild, set -> compiledAsTests(p, set), paths, local);
        jkBuild = GradleModuleSettings.jarExcludes(p, jkBuild);
        jkBuild = GradleModuleSettings.sourceGlobs(p, jkBuild);
        jkBuild = GradleModuleSettings.publication(p, jkBuild);
        Path projectDir = buildRoot.resolve(p.dir());
        NodeImportMapping.Mapped node = GradleNodeImport.map(projectDir, applied, local);
        if (node == null) node = NodeImportMapping.quinoa(projectDir, local);
        jkBuild = NodeImportMapping.apply(jkBuild, node);
        rows.addAll(modulePath, local.build());
        return jkBuild;
    }

    /** {@code [java.war]}: the {@code war} task's file name where it is not jk's own, and its web application. */
    private static BuildBlock.War warOf(GradleModel.Project p, String name, ImportReport.Builder report) {
        GradleModel.War war = p.war();
        String file = war == null || war.name() == null ? null : war.name().replaceFirst("\\.war$", "");
        String version = versionOf(p.version());
        if (version == null ? p.name().equals(file) : (name + "-" + version).equals(file)) file = null;
        String webapp = war == null || war.webapp() == null ? "" : war.webapp();
        if (!webapp.isEmpty() && ProjectFolders.leaves(webapp)) {
            report.error("war: its web application " + webapp + " is left out: [java.war] webapp takes a folder inside"
                    + " the module; move or copy it into " + BuildBlock.War.DEFAULT_WEBAPP);
            webapp = BuildBlock.War.DEFAULT_WEBAPP;
        }
        return new BuildBlock.War(file, webapp);
    }

    /**
     * The {@code [java.test] fixtures} root of a project that applies {@code java-test-fixtures}: its
     * {@code testFixtures} source set's Java root, read where it is. {@code null} without the plugin.
     */
    private @Nullable String fixturesRoot(GradleModel.Project p, Set<String> applied, ImportReport.Builder local) {
        if (!applied.contains("java-test-fixtures")) return null;
        GradleModel.SourceSet fixtures = p.sourceSets().stream()
                .filter(s -> s.name().equals("testFixtures"))
                .findFirst()
                .orElse(null);
        List<String> java = fixtures == null ? List.of() : fixtures.java();
        String root = java.isEmpty() ? "src/testFixtures/java" : java.getFirst();
        if (java.size() > 1) {
            local.warning("testFixtures: imported " + root + " only");
        }
        if (fixtures != null) {
            // jk reads the other languages' folders beside a root named java (FixtureRoots).
            List<String> read = Objects.requireNonNull(FixtureRoots.of(BuildBlock.EMPTY.withFixtures(root), false))
                    .languages();
            List<String> others = new ArrayList<>(fixtures.kotlin());
            others.addAll(fixtures.rootsOf(LanguageCompiler.GROOVY));
            others.addAll(fixtures.rootsOf(LanguageCompiler.SCALA));
            for (String dir : others) {
                if (read.contains(dir) || java.contains(dir)) continue;
                if (holdsFiles(buildRoot.resolve(p.dir()).resolve(dir)))
                    local.warning("testFixtures: sources of " + dir + " not imported");
            }
        }
        return root;
    }

    /** The Dokka the project's plugin runs, which only its tool configurations name since 2.0. */
    private static @Nullable String dokkaVersion(GradleModel.Project p) {
        String version = p.pluginVersions().get(GradleImporter.DOKKA_PLUGIN);
        if (version != null) return version;
        return p.configurations().stream()
                .filter(c -> c.name().startsWith("dokka"))
                .flatMap(c -> c.dependencies().stream())
                .filter(d -> d.kind().equals("module") && d.module().equals("org.jetbrains.dokka:javadoc-plugin"))
                .map(GradleModel.Dependency::effectiveVersion)
                .filter(v -> !v.isBlank())
                .findFirst()
                .orElse(null);
    }

    /**
     * What {@code p} resolves, kotlin-stdlib at the newest version one of its libraries asks for: an
     * enforced platform (Quarkus's) may hold it below that, which jk's lock does not.
     */
    private static Map<String, String> kotlinGraph(GradleModel.Project p) {
        Map<String, String> out = new LinkedHashMap<>(p.resolved());
        for (String asked : p.kotlinStdlibAsked()) {
            out.merge(ImportedKotlin.STDLIB, asked, (a, b) -> Versions.compare(a, b) >= 0 ? a : b);
        }
        return out;
    }

    /** Whether a {@code .java} file sits under the project's main or test Java roots, or anywhere under its src/. */
    private boolean hasJavaSources(GradleModel.Project p) {
        Path dir = buildRoot.resolve(p.dir());
        for (GradleModel.SourceSet s : p.sourceSets()) {
            for (String root : s.java()) {
                if (Languages.anySourceUnder(dir.resolve(root), ".java")) return true;
            }
        }
        return Languages.anySourceUnder(dir.resolve("src"), ".java");
    }

    /**
     * The version of the compiler a {@code groovy} or {@code scala} plugin runs over the main sources,
     * null when {@code p} does not apply it or has none there: the language of the tests alone
     * (Spock's) compiles with the version on their class path, and {@code [java]} naming it would put
     * its runtime in what the module ships. It is the one of {@code libraries} the classpaths resolve, else the one a
     * dependency declares; failing both the version jk compiles with when none is named, with a row.
     * One older than jk drives is written as the version it advises, its libraries in {@code deps}
     * with it.
     */
    private @Nullable VersionSelector compilerOf(
            GradleModel.Project p,
            Set<String> applied,
            LanguageCompiler compiler,
            List<String> libraries,
            Map<Scope, List<Dependency>> deps,
            ImportReport.Builder local) {
        if (!applied.contains(compiler.key())) return null;
        String version = libraries.stream()
                .map(p.resolved()::get)
                .filter(Objects::nonNull)
                .findFirst()
                .or(() -> p.configurations().stream()
                        .flatMap(c -> c.dependencies().stream())
                        .filter(d -> d.kind().equals("module") && libraries.contains(d.module()))
                        .map(GradleModel.Dependency::effectiveVersion)
                        .filter(v -> !v.isBlank())
                        .findFirst())
                .orElse(null);
        if (!holdsSources(p, compiler, true)) {
            if (version == null) version = ImportedCompiler.testLibraryFor(compiler, deps);
            if (version != null && holdsSources(p, compiler, false))
                ImportedCompiler.raiseTestLibraries(compiler, deps, VersionSelector.parse(version), local);
            return null;
        }
        if (version == null) return ImportedCompiler.unnamed(compiler, local);
        VersionSelector wrote = ImportedCompiler.accepted(compiler, VersionSelector.parse(version), local);
        ImportedCompiler.raiseLibraries(compiler, deps, wrote, local);
        return wrote;
    }

    /** Whether {@code compiler}'s language has files in {@code p}'s main source set, or in one jk compiles as tests. */
    private boolean holdsSources(GradleModel.Project p, LanguageCompiler compiler, boolean main) {
        Path dir = buildRoot.resolve(p.dir());
        return p.sourceSets().stream()
                .filter(s -> main ? s.name().equals("main") : s.name().equals("test") || suiteRoot(p, s) != null)
                .flatMap(s -> s.rootsOf(compiler).stream())
                .anyMatch(root -> Languages.anySourceUnder(dir.resolve(root), "." + compiler.key()));
    }

    /** Whether any source set of {@code p} holds a file. */
    private boolean holdsSources(GradleModel.Project p) {
        Path dir = buildRoot.resolve(p.dir());
        return p.sourceSets().stream()
                .flatMap(s -> Stream.of(s.java(), s.kotlin(), s.groovy(), s.scala(), s.resources()))
                .flatMap(List::stream)
                .anyMatch(root -> holdsFiles(dir.resolve(root)));
    }

    /** One table per plugin, the keys of every config for it in order. */
    private static List<PluginConfig> merged(List<PluginConfig> configs) {
        Map<String, Map<String, Object>> byId = new LinkedHashMap<>();
        for (PluginConfig c : configs)
            byId.computeIfAbsent(c.id(), k -> new LinkedHashMap<>()).putAll(c.values());
        List<PluginConfig> out = new ArrayList<>();
        byId.forEach((id, values) -> out.add(new PluginConfig(id, values)));
        return out;
    }

    /**
     * The BOMs the project's {@code dependencyManagement { imports { mavenBom … } } } block names are
     * its {@code [java.platform-dependencies]} entries, so the version-less dependencies they manage stay
     * platform-managed; a block naming none under a Boot plugin on the classpath imports Boot's BOM.
     * Boot's BOM is written only without the Boot plugin, whose {@code [java.spring-boot]} table brings it.
     * A BOM whose version reads a property nothing defines is a row. Answers the BOMs the manifest then has.
     */
    private List<String> bomPlatforms(
            GradleModel.Project p, Set<String> applied, Map<Scope, List<Dependency>> deps, ImportReport.Builder local) {
        List<String> boms = new ArrayList<>(p.importedBoms());
        if (boms.isEmpty() && p.springBootBom() != null) boms.add(p.springBootBom());
        List<String> written = new ArrayList<>();
        for (String bom : boms) {
            if (bom.indexOf('$') >= 0) {
                local.warning("BOM " + bom + ": version reads an undefined property; declare it in"
                        + " [java.platform-dependencies]");
                continue;
            }
            String[] parts = bom.split(":");
            if (parts.length != 3) {
                local.warning(
                        "BOM " + bom + " is not group:artifact:version; declare it in [java.platform-dependencies]");
                continue;
            }
            if (bom.equals(p.springBootBom()) && applied.contains("org.springframework.boot")) {
                written.add(bom);
                continue;
            }
            List<Dependency> platforms = deps.computeIfAbsent(Scope.PLATFORM, s -> new ArrayList<>());
            String module = parts[0] + ":" + parts[1];
            written.add(bom);
            if (platforms.stream().anyMatch(d -> d.module().equals(module))) continue;
            platforms.add(
                    Dependency.of(shortNames.of(module).orElse(parts[1]), module, VersionSelector.parse(parts[2])));
        }
        return written;
    }

    /** What the dependency-management plugin manages and Gradle has at that version, or resolves on no class path. */
    private static Map<String, String> managedAsResolved(GradleModel.Project p) {
        Map<String, String> out = new LinkedHashMap<>(p.managedVersions());
        out.entrySet()
                .removeIf(e ->
                        !p.resolved().getOrDefault(e.getKey(), e.getValue()).equals(e.getValue()));
        return out;
    }

    // --- configurations -----------------------------------------------------

    private void mapConfiguration(
            GradleModel.Project p,
            GradleModel.Configuration c,
            Map<Scope, List<Dependency>> deps,
            ImportReport.Builder local,
            boolean platformed) {
        Scope scope = scopeOf(p, c, local);
        if (scope == null) {
            if (!isToolConfiguration(c.name())
                    && !GradleProcessors.only(p, c)
                    && !c.dependencies().isEmpty()) {
                List<String> coords = c.dependencies().stream()
                        .map(d -> d.kind().equals("module")
                                ? d.module()
                                : d.kind().equals("project") ? "project(" + d.projectPath() + ")" : d.kind())
                        .toList();
                local.warning("configuration " + c.name() + " has no jk table; declare " + String.join(", ", coords)
                        + " under the right scope");
            }
            return;
        }
        for (GradleModel.Dependency d : c.dependencies()) mapDependency(p, c.name(), scope, d, deps, local, platformed);
        // compileOnly.extendsFrom(annotationProcessor): what it declares is compiled against too.
        if (scope == Scope.PROCESSOR && c.feeds() != null) {
            for (GradleModel.Dependency d : c.dependencies())
                mapDependency(p, c.name(), Scope.PROVIDED, d, deps, local, platformed);
        }
        for (GradleModel.Constraint k : c.constraints()) {
            if (k.version().isBlank() || k.module().indexOf(':') <= 0 || isMember(k.module())) continue;
            List<Dependency> managed = deps.computeIfAbsent(Scope.MANAGED, s -> new ArrayList<>());
            if (managed.stream().anyMatch(d -> d.module().equals(k.module()))) continue;
            String artifact = k.module().substring(k.module().indexOf(':') + 1);
            String version = GradleVersions.resolvedOr(p, k.module(), k.version(), local);
            managed.add(Dependency.of(
                    shortNames.of(k.module()).orElse(artifact),
                    k.module(),
                    GradleVersions.selector(k.module(), version, local)));
        }
        if (scope == Scope.TEST
                && c.name().equals("testCompileOnly")
                && !c.dependencies().isEmpty()) {
            local.warning("testCompileOnly "
                    + String.join(
                            ", ",
                            c.dependencies().stream()
                                    .map(GradleModel.Dependency::module)
                                    .toList())
                    + " went to [java.test-dependencies], so also on the test runtime");
        }
    }

    private void ruled(
            GradleModel.Project p, Map<Scope, List<Dependency>> deps, boolean platformed, ImportReport.Builder local) {
        List<Dependency> managed = new ArrayList<>(deps.getOrDefault(Scope.MANAGED, List.of()));
        Set<String> written = managed.stream().map(Dependency::module).collect(Collectors.toCollection(HashSet::new));
        for (String[] given : GradleVersions.ruled(p, written, platformed, local)) {
            String artifact = given[0].substring(given[0].indexOf(':') + 1);
            written.add(given[0]);
            managed.add(
                    Dependency.of(shortNames.of(given[0]).orElse(artifact), given[0], VersionSelector.parse(given[1])));
        }
        p.managedExclusions().forEach((module, patterns) -> {
            List<String> excluded = membersToo(patterns);
            if (written.contains(module)) {
                managed.replaceAll(d -> d.module().equals(module) ? d.withExclusions(excluded) : d);
                return;
            }
            String artifact = module.substring(module.indexOf(':') + 1);
            managed.add(Dependency.platformManaged(shortNames.of(module).orElse(artifact), module)
                    .withExclusions(excluded));
        });
        if (!managed.isEmpty()) deps.put(Scope.MANAGED, managed);
    }

    /**
     * Moves to {@code [java.dependencies]} what a compile-only configuration declares and another
     * dependency brings to where the project runs: Gradle's {@code compileOnly} takes nothing off
     * that class path, as {@code [java.provided-dependencies]} does. What the war plugin's own
     * configurations keep out of the war stays.
     */
    private void shipped(GradleModel.Project p, Map<Scope, List<Dependency>> deps, ImportReport.Builder local) {
        List<Dependency> provided = deps.getOrDefault(Scope.PROVIDED, List.of());
        Set<String> members = new HashSet<>();
        for (String path : p.shipped()) {
            String member = namesByPath.get(path);
            if (member != null) members.add(member);
        }
        List<String> moved = new ArrayList<>();
        for (Dependency d : List.copyOf(provided)) {
            boolean ships = d.isWorkspace()
                    ? members.contains(d.workspaceName())
                    : p.shipped().contains(d.module());
            if (!ships || declares(deps, d)) continue;
            provided.remove(d);
            deps.computeIfAbsent(Scope.MAIN, s -> new ArrayList<>()).add(d);
            moved.add(d.isWorkspace() ? d.library() : d.module());
        }
        if (!moved.isEmpty()) {
            local.warning("compileOnly " + String.join(", ", moved) + " went to [java.dependencies]: another"
                    + " dependency brings it to the runtime class path, which [java.provided-dependencies] is off");
        }
    }

    /**
     * Declares provided what Gradle's war plugin leaves out of the war together with what the build
     * names there: jk leaves out what a table names and what that alone brings, so what another
     * dependency brings too needs a line of its own.
     */
    private void leftOut(GradleModel.Project p, Map<Scope, List<Dependency>> deps, boolean platformed) {
        for (String entry : p.leftOut()) {
            String[] parts = entry.split(":", 4);
            if (parts.length < 3) continue;
            String module = parts[0] + ":" + parts[1];
            String shortName = shortNames.of(module).orElse(parts[1]);
            Dependency d = platformed && parts.length == 4
                    ? Dependency.platformManaged(shortName, module)
                    : Dependency.of(shortName, module, VersionSelector.parse(parts[2]));
            if (declares(deps, d)) continue;
            List<Dependency> provided = deps.computeIfAbsent(Scope.PROVIDED, s -> new ArrayList<>());
            if (provided.stream().noneMatch(e -> e.packageKey().equals(d.packageKey()))) provided.add(d);
        }
    }

    /**
     * Declares for the tests what an exclusion of the program's leaves out and a test dependency brings
     * again. Gradle then runs the tests with it; jk's and Maven's tests run with what the program has.
     */
    private void testsReach(
            GradleModel.Project p, Map<Scope, List<Dependency>> deps, boolean platformed, ImportReport.Builder local) {
        List<String> written = new ArrayList<>();
        p.testsReach().forEach((module, version) -> {
            String shortName = shortNames.of(module).orElse(module.substring(module.indexOf(':') + 1));
            boolean managed = p.supplied().getOrDefault(module, Set.of()).equals(Set.of(version))
                    || platformed && version.equals(p.managedVersions().get(module));
            Dependency d = managed
                    ? Dependency.platformManaged(shortName, module)
                    : Dependency.of(shortName, module, VersionSelector.parse(version));
            List<Dependency> tests = deps.computeIfAbsent(Scope.TEST, s -> new ArrayList<>());
            if (tests.stream().anyMatch(e -> e.packageKey().equals(d.packageKey()))) return;
            tests.add(d);
            written.add(module + " " + version);
        });
        if (written.isEmpty()) return;
        local.warning(
                "a test dependency brings again what [java.dependencies] excludes, and Gradle's tests run with it: "
                        + String.join(", ", written)
                        + " went to [java.test-dependencies]. Delete it there for tests that run with what the program has, as"
                        + " with Maven");
    }

    /**
     * Marks optional what a framework that runs its own program has as {@code compileOnly}: it runs and
     * ships with what is provided ({@code providedRuntime}), and not with that.
     */
    private static void compileOnly(GradleModel.Project p, Map<Scope, List<Dependency>> deps) {
        List<Dependency> provided = deps.get(Scope.PROVIDED);
        if (provided == null || RUNS_PROVIDED.stream().noneMatch(p.plugins()::contains)) return;
        Set<String> brought = new HashSet<>();
        for (GradleModel.Configuration c : p.configurations()) {
            if (!c.name().startsWith("provided")) continue;
            for (GradleModel.Dependency d : c.dependencies()) brought.add(d.module());
        }
        for (String entry : p.leftOut()) brought.add(entry.split(":", 3)[0] + ":" + entry.split(":", 3)[1]);
        provided.replaceAll(d -> d.isWorkspace() || brought.contains(d.module()) ? d : d.withOptional(true));
    }

    /** The Gradle plugins whose programs run with what {@code providedRuntime} has. */
    private static final List<String> RUNS_PROVIDED =
            List.of("org.springframework.boot", "org.apache.grails.gradle.grails-web");

    /** Whether a table of what ships declares {@code d} itself, so that its provided entry takes nothing away. */
    private static boolean declares(Map<Scope, List<Dependency>> deps, Dependency d) {
        return Stream.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)
                .flatMap(s -> deps.getOrDefault(s, List.of()).stream())
                .anyMatch(e -> e.packageKey().equals(d.packageKey()));
    }

    /** Whether {@code module} is one of the build's own projects, which a platform's constraint may name. */
    private boolean isMember(String module) {
        return model.projects().stream().anyMatch(q -> module.equals(q.group() + ":" + q.name()));
    }

    /**
     * The scope of {@code c}: its name's, else what a configuration of the build's own feeds, else the
     * tests' for one of a source set jk compiles with them ({@link #suiteRoot}).
     */
    private @Nullable Scope scopeOf(GradleModel.Project p, GradleModel.Configuration c, ImportReport.Builder local) {
        Scope named = GradleDependencies.mapConfiguration(c.name());
        if (named != null || isToolConfiguration(c.name()) || GradleProcessors.only(p, c)) return named;
        if (c.feeds() != null) {
            return switch (c.feeds()) {
                case "main" -> Scope.MAIN;
                case "runtime" -> Scope.RUNTIME;
                case "test" -> Scope.TEST;
                default -> {
                    if (!c.dependencies().isEmpty())
                        local.warning("configuration " + c.name() + " is not published with the library; written to"
                                + " [java.provided-dependencies]");
                    yield Scope.PROVIDED;
                }
            };
        }
        for (GradleModel.SourceSet s : p.sourceSets()) {
            if (suiteRoot(p, s) == null) continue;
            for (String use : List.of("Implementation", "Api", "CompileOnly", "RuntimeOnly")) {
                if (c.name().equals(s.name() + use)) return Scope.TEST;
            }
            if (c.name().equals(s.name() + "AnnotationProcessor")) return Scope.TEST_PROCESSOR;
            // me.champeau.jmh's own: JMH, which it puts on the class path of src/jmh.
            if (c.name().equals(JMH) && s.name().equals(JMH)) return Scope.TEST;
        }
        return null;
    }

    /**
     * The {@code src/<name>} jk reads source set {@code s} from as a test suite of its own, which
     * compiles with the tests; null for {@code main}, {@code test}, sources in no such place and
     * those that {@code main} or {@code test} reads too, which are its own.
     */
    private @Nullable String suiteRoot(GradleModel.Project p, GradleModel.SourceSet s) {
        if (Set.of("main", "test", "testFixtures").contains(s.name()) || sharedWith(p, s) != null) return null;
        Path dir = buildRoot.resolve(p.dir());
        List<String> suites = TestSuites.discover(dir, false);
        for (List<String> roots : List.of(s.java(), s.kotlin(), s.groovy(), s.scala())) {
            for (String root : roots) {
                Matcher suite = SUITE_ROOT.matcher(root);
                if (suite.matches()
                        && suites.contains(suite.group(1))
                        && !suite.group(1).equals(TestSuites.DEFAULT)) return suite.group(1);
            }
        }
        return null;
    }

    /** Which of {@code main} and {@code test} reads a source folder of {@code s} as well; null for neither. */
    private static @Nullable String sharedWith(GradleModel.Project p, GradleModel.SourceSet s) {
        List<String> own = sources(s).toList();
        for (GradleModel.SourceSet other : p.sourceSets()) {
            if (Set.of("main", "test").contains(other.name()) && sources(other).anyMatch(own::contains))
                return other.name();
        }
        return null;
    }

    private static Stream<String> sources(GradleModel.SourceSet s) {
        return Stream.of(s.java(), s.kotlin(), s.groovy(), s.scala()).flatMap(List::stream);
    }

    private static final Pattern SUITE_ROOT = Pattern.compile("src/([^/]+)/(?:java|kotlin|groovy|scala)");

    /** The source set and the configuration of the {@code me.champeau.jmh} plugin. */
    private static final String JMH = "jmh";

    /** What that plugin writes a benchmark's harness with, after the compile: a tool's, never the tests'. */
    private static final String JMH_GENERATORS = "org.openjdk.jmh:jmh-generator-";

    /** Whether {@code p} declares a dependency on a configuration jk maps — tool configurations do not count. */
    private static boolean declaresDependencies(GradleModel.Project p) {
        for (GradleModel.Configuration c : p.configurations()) {
            if (GradleDependencies.mapConfiguration(c.name()) != null
                    && !c.dependencies().isEmpty()) return true;
        }
        return false;
    }

    private static boolean isToolConfiguration(String name) {
        if (name.endsWith("Classpath") || name.endsWith("Elements") || name.contains("~")) return true;
        for (String prefix : TOOL_CONFIGURATION_PREFIXES) {
            if (name.startsWith(prefix)) return true;
        }
        return false;
    }

    private void mapDependency(
            GradleModel.Project p,
            String configuration,
            Scope scope,
            GradleModel.Dependency d,
            Map<Scope, List<Dependency>> deps,
            ImportReport.Builder local,
            boolean platformed) {
        switch (d.kind()) {
            case "project" -> {
                // A project's own fixtures and main are on its tests already; java-test-fixtures
                // also declares testFixturesApi(project(self)).
                if (p.path().equals(d.projectPath())) return;
                String sibling = d.projectPath() == null ? null : namesByPath.get(d.projectPath());
                if (sibling == null) {
                    local.warning("project " + d.projectPath() + " (" + configuration + ") is not a workspace module;"
                            + " dropped");
                    return;
                }
                boolean fixtures = d.fixtures() && scope == Scope.TEST;
                if (d.fixtures() && !fixtures) {
                    local.warning(
                            configuration + ": testFixtures(" + d.projectPath() + ") imported as " + d.projectPath());
                }
                boolean tests = d.tests() && scope == Scope.TEST;
                if (d.tests() && !tests) {
                    local.warning(configuration + ": the tests of " + d.projectPath() + " imported as "
                            + d.projectPath() + ": jk has a module's tests on another's tests alone");
                }
                Dependency edge =
                        tests ? testsOf(sibling) : Dependency.workspace(sibling).withFixtures(fixtures);
                List<String> exclusions = exclusions(d);
                if (!exclusions.isEmpty()) edge = edge.withExclusions(exclusions);
                addWorkspaceEdge(deps.computeIfAbsent(scope, s -> new ArrayList<>()), edge);
                if (fixtures) fixturesApi(p, d.projectPath(), deps, local, platformed);
            }
            case "module" -> mapModule(p, scope, d, deps, local, platformed);
            case "files" -> {
                // The module's own classes (sourceSets.main.output), which the tests have.
                if (scope == Scope.TEST
                        && !d.files().isEmpty()
                        && d.files().stream().allMatch(f -> f.startsWith(ownOutput(p)))) return;
                Dependency output = siblingOutput(scope, d.files());
                if (output != null) {
                    addWorkspaceEdge(deps.computeIfAbsent(scope, s -> new ArrayList<>()), output);
                    return;
                }
                local.warning("file dependency " + String.join(", ", d.files()) + " (" + configuration
                        + ") has no coordinate; dropped");
            }
            default ->
                local.warning((d.text() == null ? d.kind() : d.text()) + " (" + configuration
                        + ") is not a coordinate or project; dropped");
        }
    }

    /**
     * The edge on the one project {@code files} are the output of ({@code
     * project(':a').sourceSets.test.output}): its main, or its tests for a test scope; null for others.
     */
    private @Nullable Dependency siblingOutput(Scope scope, List<String> files) {
        if (files.isEmpty()) return null;
        for (GradleModel.Project q : model.projects()) {
            String sibling = namesByPath.get(q.path());
            String output = ownOutput(q);
            if (sibling == null || !files.stream().allMatch(f -> f.startsWith(output))) continue;
            Set<String> sets = files.stream()
                    .map(f -> OUTPUT_OF_SET.matcher(f.substring(output.length())))
                    .map(m -> m.matches() ? m.group(1) : "")
                    .collect(Collectors.toSet());
            if (sets.equals(Set.of("main"))) return Dependency.workspace(sibling);
            if (sets.equals(Set.of("test")) && scope == Scope.TEST) {
                return testsOf(sibling);
            }
        }
        return null;
    }

    private static Dependency testsOf(String sibling) {
        return Dependency.workspace(sibling).withLibrary(sibling + "-tests").withKind(DependencyKind.TESTS);
    }

    /** {@code classes/java/test}, {@code classes/test} before Gradle 4, {@code resources/test}. */
    private static final Pattern OUTPUT_OF_SET = Pattern.compile("(?:classes(?:/[^/]+)?|resources)/([^/]+)");

    /** The root-relative directory {@code p} builds into, with a trailing {@code /}. */
    private static String ownOutput(GradleModel.Project p) {
        return (p.dir().isEmpty() ? "" : p.dir() + "/") + p.buildDir() + "/";
    }

    /**
     * Add {@code edge} to {@code scope}, folded into an edge on the same sibling already there: one
     * entry per sibling, with fixtures when either declaration asked for them, and without what both
     * leave out.
     */
    private static void addWorkspaceEdge(List<Dependency> scope, Dependency edge) {
        for (int i = 0; i < scope.size(); i++) {
            Dependency existing = scope.get(i);
            if (!existing.isWorkspace() || !existing.library().equals(edge.library())) continue;
            List<String> both = existing.exclusions().stream()
                    .filter(edge.exclusions()::contains)
                    .toList();
            scope.set(
                    i,
                    existing.withFixtures(existing.fixtures() || edge.fixtures())
                            .withExclusions(both));
            return;
        }
        scope.add(edge);
    }

    /**
     * The libraries the producer's {@code testFixturesApi} exports, onto the consumer's test scope:
     * Gradle puts them on every fixtures consumer's classpath, and a jk fixtures edge does not carry
     * the producer's test dependencies.
     */
    private void fixturesApi(
            GradleModel.Project consumer,
            @Nullable String producerPath,
            Map<Scope, List<Dependency>> deps,
            ImportReport.Builder local,
            boolean platformed) {
        GradleModel.Project producer = model.projects().stream()
                .filter(q -> q.path().equals(producerPath))
                .findFirst()
                .orElse(null);
        if (producer == null) return;
        List<Dependency> test = deps.computeIfAbsent(Scope.TEST, s -> new ArrayList<>());
        for (GradleModel.Configuration c : producer.configurations()) {
            if (!c.name().equals("testFixturesApi")) continue;
            for (GradleModel.Dependency d : c.dependencies()) {
                if (!d.kind().equals("module") || d.isPlatform()) continue;
                if (test.stream()
                        .anyMatch(e -> e.module().equals(d.module()) && Objects.equals(e.classifier(), d.classifier())))
                    continue;
                mapModule(consumer, Scope.TEST, d, deps, local, platformed);
            }
        }
    }

    private void mapModule(
            GradleModel.Project p,
            Scope scope,
            GradleModel.Dependency d,
            Map<Scope, List<Dependency>> deps,
            ImportReport.Builder local,
            boolean platformed) {
        if (d.group().isBlank() || d.artifact().isBlank()) {
            local.error(d.module() + " lacks a group or artifact; dropped");
            return;
        }
        if (scope == Scope.TEST && d.module().startsWith(JMH_GENERATORS)) return;
        Scope target = d.isPlatform() ? Scope.PLATFORM : scope;
        if (scope == Scope.TEST) d = kotlinTest(p, d);
        String module = d.module();
        // jk has one platform table for every scope: a BOM each configuration imports is one row.
        if (target == Scope.PLATFORM
                && deps.getOrDefault(Scope.PLATFORM, List.of()).stream()
                        .anyMatch(e -> e.module().equals(module))) return;
        String shortName = shortNames.of(module).orElse(d.artifact());
        String version = d.effectiveVersion();
        if (p.fromIncluded().contains(module)) {
            local.warning(module + " is built by an included build, which is not imported; "
                    + (version.isBlank()
                            ? "written as managed: give it a version"
                            : "written as the published " + version));
        }
        Dependency dep;
        if (version.isBlank()) {
            // A BOM written as a platform row manages the version; without one, the version the
            // dependency-management plugin supplies is all there is to write.
            String managed = platformed ? null : p.managedVersions().get(module);
            if (managed != null && !managed.isBlank()) {
                dep = Dependency.of(shortName, module, VersionSelector.parse(managed));
                local.warning(module + " " + managed + " from dependencyManagement { }; pinned exactly");
            } else {
                String resolved = GradleVersions.unmanaged(p, d, local);
                dep = resolved == null
                        ? Dependency.platformManaged(shortName, module)
                        : Dependency.of(shortName, module, VersionSelector.parse(resolved));
            }
        } else if (version.equals(GradleDependencies.REFRESH_VERSIONS_PLACEHOLDER)) {
            RefreshVersions.Lookup pin = refreshVersions.lookup(d.group(), d.artifact());
            if (pin.found()) {
                dep = Dependency.of(shortName, module, VersionSelector.parse(Objects.requireNonNull(pin.version())));
            } else {
                local.warning(GradleDependencies.placeholderRow(module, pin));
                dep = Dependency.platformManaged(shortName, module);
            }
        } else if (GradleVersions.moves(version) || GradleVersions.range(version)) {
            // What the class paths resolve says nothing of the processors' own path, unless it fits.
            String resolved = p.resolved().get(module);
            boolean processor = scope == Scope.PROCESSOR || scope == Scope.TEST_PROCESSOR;
            if (processor && resolved != null && !GradleVersions.takes(version, resolved)) resolved = null;
            dep = Dependency.of(shortName, module, GradleVersions.moving(module, version, resolved, local));
        } else if (platformed && managedAbove(p, module, version)) {
            // Gradle's dependency-management lets a declared version undercut the BOM; a jk pin below
            // the version the platform aligns the rest of the graph on does not resolve.
            local.warning(module + " " + version + " is below its BOM's "
                    + p.managedVersions().get(module) + "; wrote managed");
            dep = Dependency.platformManaged(shortName, module);
        } else {
            dep = Dependency.of(
                    shortName,
                    module,
                    GradleVersions.selector(module, raised(p, scope, module, version, local), local));
        }
        if (d.classifier() != null && !d.classifier().isBlank()) dep = dep.withClassifier(d.classifier());
        if (d.type() != null && !d.type().isBlank()) {
            GradleVersions.typeDropped(module, d.type(), local);
        }
        List<String> exclusions = exclusions(d);
        if (!exclusions.isEmpty()) dep = dep.withExclusions(exclusions);
        // Two configurations of one scope may declare the same library (a suite's and the tests').
        List<Dependency> declared = deps.computeIfAbsent(target, s -> new ArrayList<>());
        if (!declared.contains(dep)) declared.add(dep);
    }

    /**
     * {@code kotlin("test")} as the library Gradle resolved it to. The Kotlin plugin asks
     * {@code kotlin-test} for the variant of the framework the test task runs, {@code kotlin.test.Test}
     * is in that one ({@code kotlin-test-junit5}), and Maven's metadata, which jk reads, has no variants.
     */
    private static GradleModel.Dependency kotlinTest(GradleModel.Project p, GradleModel.Dependency d) {
        if (!d.module().equals(KOTLIN_TEST) || d.isPlatform()) return d;
        List<String> variants = Stream.of("-junit5", "-junit", "-testng")
                .filter(v -> p.resolved().containsKey(KOTLIN_TEST + v))
                .toList();
        boolean declared = p.configurations().stream()
                .flatMap(c -> c.dependencies().stream())
                .anyMatch(o -> variants.stream().anyMatch(v -> o.module().equals(KOTLIN_TEST + v)));
        return variants.isEmpty() || declared ? d : d.withArtifact(d.artifact() + variants.getFirst());
    }

    private static final String KOTLIN_TEST = "org.jetbrains.kotlin:kotlin-test";

    /** Whether the dependency-management plugin manages {@code module} at a version above {@code version}. */
    private static boolean managedAbove(GradleModel.Project p, String module, String version) {
        String managed = p.managedVersions().get(module);
        return managed != null && !managed.isBlank() && Versions.compare(managed, version) > 0;
    }

    /**
     * The version to pin for a declared one: Gradle's ({@link GradleVersions#resolvedOr}). A
     * processor's path is not among those {@code resolved} speaks of, so one is never lowered.
     */
    private static String raised(
            GradleModel.Project p, Scope scope, String module, String version, ImportReport.Builder local) {
        String resolved = p.resolved().get(module);
        boolean processor = scope == Scope.PROCESSOR || scope == Scope.TEST_PROCESSOR;
        if (processor && resolved != null && Versions.compare(resolved, version) < 0) return version;
        return GradleVersions.resolvedOr(p, module, version, local);
    }

    /** What {@code d} leaves out of what comes through it, a project of the build under the name jk gives it. */
    private List<String> exclusions(GradleModel.Dependency d) {
        return d.intransitive() ? List.of("*:*") : membersToo(d.excludes());
    }

    /** {@code patterns}, and each that names a project of the build under the name jk gives that as well. */
    private List<String> membersToo(List<String> patterns) {
        Set<String> out = new LinkedHashSet<>();
        for (String pattern : patterns) {
            out.add(pattern);
            for (GradleModel.Project q : model.projects()) {
                String name = namesByPath.get(q.path());
                if (name != null && pattern.endsWith(":" + q.name()) && !name.equals(q.name()))
                    out.add(pattern.substring(0, pattern.length() - q.name().length()) + name);
            }
        }
        return List.copyOf(out);
    }

    // --- rows ---------------------------------------------------------------

    private static void reportPlugins(
            GradleModel.Project p,
            Set<String> applied,
            Map<String, PluginRules.Rule> rules,
            ImportReport.Builder local) {
        for (String id : applied) {
            PluginRules.Rule rule = rules.get(id);
            if (SILENT_PLUGINS.contains(id) || (rule != null && (rule.maps() || MAPPED_RULES.contains(id)))) continue;
            switch (id) {
                case "checkstyle", "pmd" -> local.warning(id + ": configure [java.lint] by hand");
                case "com.diffplug.spotless" -> local.warning(id + ": configure [format] by hand");
                case "jacoco" -> local.warning(id + ": not imported; run jk test -T for coverage");
                default -> local.warning("Gradle plugin " + id + ": not imported");
            }
        }
        for (String cls : p.pluginClasses()) {
            if (MAPPED_PLUGIN_CLASSES.stream().anyMatch(cls::startsWith)) continue;
            // The JavaFX plugin's own, which says the host's platform to it.
            if (cls.startsWith("com.google.gradle.osdetector") && applied.contains(JavafxGradle.PLUGIN)) continue;
            local.warning("Gradle plugin " + cls + ": not imported");
        }
    }

    private void reportSourceSets(GradleModel.Project p, ImportReport.Builder local) {
        for (GradleModel.SourceSet s : p.sourceSets()) {
            if (s.name().equals("testFixtures")) {
                Path dir = buildRoot.resolve(p.dir());
                // The resources directory beside the java root is the fixtures' own (FixtureRoots).
                String root =
                        s.java().isEmpty() ? "src/testFixtures/java" : s.java().getFirst();
                FixtureRoots taken = FixtureRoots.of(BuildBlock.EMPTY.withFixtures(root), false);
                for (String r : s.resources()) {
                    if (taken != null && r.equals(taken.resources())) continue;
                    if (holdsFiles(dir.resolve(r))) local.warning("testFixtures: resources of " + r + " not imported");
                }
                continue;
            }
            if (!s.name().equals("main") && !s.name().equals("test")) {
                String suite = suiteRoot(p, s);
                String shared = sharedWith(p, s);
                if (shared != null) {
                    local.warning("source set " + s.name() + " has no jk equivalent; what source set " + shared
                            + " reads of it is compiled there");
                    continue;
                }
                local.warning(
                        suite == null
                                ? "source set " + s.name() + " has no jk equivalent; sources not imported"
                                        + (ranBy(p, s) ? ", and jk does not run its tests" : "")
                                : "source set " + s.name() + ": src/" + suite
                                        + " is a test suite, compiled with the tests;" + " jk test -s " + suite
                                        + " runs it");
                if (suite != null) reportBesideSuite(p, s, "src/" + suite + "/", local);
            }
        }
    }

    /** Whether a {@code Test} task beside {@code test} runs source set {@code s}. */
    private static boolean ranBy(GradleModel.Project p, GradleModel.SourceSet s) {
        return p.otherTests().stream().anyMatch(t -> s.name().equals(t.sourceSet()));
    }

    /** The folders of source set {@code s} that lie elsewhere than in {@code suite}, of which jk reads nothing. */
    private void reportBesideSuite(
            GradleModel.Project p, GradleModel.SourceSet s, String suite, ImportReport.Builder local) {
        String out = p.buildDir() == null || p.buildDir().isEmpty() ? "build/" : p.buildDir() + "/";
        String left = Stream.of(s.java(), s.kotlin(), s.groovy(), s.scala(), s.resources())
                .flatMap(List::stream)
                .distinct()
                .filter(root -> !root.startsWith(suite) && !root.startsWith(out))
                .filter(root -> holdsFiles(buildRoot.resolve(p.dir()).resolve(root)))
                .collect(Collectors.joining(", "));
        if (!left.isEmpty())
            local.error("source set " + s.name() + ": " + left + " not imported: the suite is " + suite
                    + " alone; move what they hold there");
    }

    /** Whether a task of a plugin an import rule maps writes {@code dir}: that table generates it. */
    private boolean writtenByMapped(GradleModel.Project p, String dir) {
        for (GradleModel.Producer w : p.producers().getOrDefault(dir, List.of())) {
            if (w.plugin() != null && (importRules.containsKey(w.plugin()) || SILENT_PLUGINS.contains(w.plugin())))
                return true;
            if (MAPPED_PLUGIN_CLASSES.stream().anyMatch(w.type()::startsWith)) return true;
        }
        return false;
    }

    /** Whether {@code p} has test sources: files of its test source set, or of one jk compiles with it. */
    private boolean holdsTests(GradleModel.Project p) {
        return p.sourceSets().stream().anyMatch(s -> compiledAsTests(p, s));
    }

    /** Whether {@code s} has sources and is the tests' source set, or one jk compiles with it. */
    private boolean compiledAsTests(GradleModel.Project p, GradleModel.SourceSet s) {
        if (!s.name().equals("test") && suiteRoot(p, s) == null) return false;
        Path dir = buildRoot.resolve(p.dir());
        return Stream.of(s.java(), s.kotlin(), s.groovy(), s.scala())
                .flatMap(List::stream)
                .anyMatch(root -> holdsFiles(dir.resolve(root)));
    }

    /** Whether a regular file sits anywhere under {@code dir}. */
    private static boolean holdsFiles(Path dir) {
        if (!Files.isDirectory(dir)) return false;
        try {
            return PathUtil.anyRegularFile(dir, d -> false, f -> true);
        } catch (IOException unreadable) {
            return false;
        }
    }

    /**
     * A repository the build declares, under its Gradle name: the groups its {@code content { }}
     * filter includes are its {@code groups}, and a credential the build reads from environment
     * variables becomes a {@code ~/.jk/config.toml} table naming them, since a project manifest may
     * read no variable but the repository's own {@code JK_REPO_<ID>_*}.
     */
    private void repository(GradleModel.Repository repo) {
        String url = repo.url();
        if (GradleImporter.isCentral(url) && repositories.isEmpty()) centralFirst = true;
        if (url.isBlank() || GradleImporter.isCentral(url)) return;
        if (url.startsWith("file:") && url.replace('\\', '/').matches(".*/\\.m2/repository/?")) {
            if (mavenLocal) return;
            mavenLocal = true;
            report.warning("mavenLocal() ignored; JumpKick reads ~/.m2 already");
            return;
        }
        String normalized = url.endsWith("/") ? url : url + "/";
        if (repositories.containsKey(normalized)) return;
        URI uri = RepositoryUrls.read(repo.name(), normalized, report);
        if (uri == null) return;
        String name = repositoryName(repo.name());
        repositories.put(
                normalized,
                new RepositorySpec(name, uri, null, null, repo.groups()).withPolicy(repo.releases(), repo.snapshots()));
        if (!repo.unmappedContent().isEmpty()) {
            report.warning(name + ": content filters " + String.join(", ", repo.unmappedContent())
                    + " not written; jk binds whole groups");
        }
        GradleModel.Credential credential = repo.credential();
        if (credential != null) credential(name, uri, credential);
    }

    private void credential(String name, URI url, GradleModel.Credential credential) {
        String secretEnv = credential.secretEnv();
        Map<String, String> keys = new LinkedHashMap<>();
        switch (credential.kind()) {
            case "header" -> {
                if (secretEnv != null) keys.put("token", envReference(secretEnv));
            }
            case "password" -> {
                String usernameEnv = credential.usernameEnv();
                String username = usernameEnv != null ? envReference(usernameEnv) : credential.username();
                if (secretEnv != null && username != null) {
                    keys.put("username", username);
                    keys.put("password", envReference(secretEnv));
                }
            }
            default -> {}
        }
        credentialed.add(name);
        if (keys.isEmpty()) {
            report.warning(name + ": no credential found; run jk repo login " + name);
            return;
        }
        machineCredentials.add(new UserConfigEditor.CredentialTable(name, url, keys));
        report.warning(name + ": credential added to ~/.jk/config.toml");
    }

    /** A credential an import rule found, once per repository id however many modules name it. */
    private void ruleCredential(PluginRules.Credential c) {
        if (credentialed.contains(c.id())) return;
        credential(
                c.id(),
                URI.create(c.url()),
                new GradleModel.Credential("password", c.passwordEnv(), c.usernameEnv(), null));
    }

    private static String envReference(String variable) {
        return "${env:" + variable + "}";
    }

    /**
     * The jk name of a repository Gradle names {@code gradleName}: lower-case, {@code -} for
     * anything else; {@code repoN} for Gradle's generated {@code maven}, {@code maven2}, … and for a
     * name jk reserves or another repository already took.
     */
    private String repositoryName(String gradleName) {
        String name = gradleName
                .toLowerCase(Locale.ROOT)
                .replaceAll("[^a-z0-9]+", "-")
                .replaceAll("^-+|-+$", "");
        boolean taken = repositories.values().stream().anyMatch(r -> r.name().equals(name));
        if (name.isEmpty() || name.matches("maven\\d*") || RESERVED_REPOSITORY_NAMES.contains(name) || taken) {
            return "repo" + (repositories.size() + 1);
        }
        return name;
    }

    /** Repository names jk gives its own remotes and store. */
    private static final Set<String> RESERVED_REPOSITORY_NAMES = Set.of(
            RepositorySpec.CENTRAL, RepositorySpec.GOOGLE, RepositorySpec.JUMPKICK_NAME, RepositorySpec.JK_LOCAL);
}
