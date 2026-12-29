// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ImportedJUnit;
import cc.jumpkick.compat.ImportedJavac;
import cc.jumpkick.compat.ImportedKotlin;
import cc.jumpkick.compat.ImportedLombok;
import cc.jumpkick.compat.JavacOptions;
import cc.jumpkick.compat.ManagedOverride;
import cc.jumpkick.compat.NodeImportMapping;
import cc.jumpkick.compat.ProjectFolders;
import cc.jumpkick.compat.RepositoryUrls;
import cc.jumpkick.config.JavaRelease;
import cc.jumpkick.config.UserConfigEditor;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.Http;
import cc.jumpkick.http.InFlightRequests;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.layout.SourceFilter;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Features;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Jlink;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.Profile;
import cc.jumpkick.model.Profiles;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.ReleaseSources;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.repo.PomParseException;
import cc.jumpkick.resolver.stall.StallWatch;
import java.io.File;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.URI;
import java.net.http.HttpResponse;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Properties;
import java.util.Set;
import java.util.jar.Attributes;
import org.apache.maven.model.Model;
import org.apache.maven.model.Parent;
import org.apache.maven.model.Repository;
import org.jspecify.annotations.Nullable;

/**
 * Converts a Maven {@code pom.xml} into a {@link JkBuild} plus an {@link ImportReport} of
 * unfaithful constructs. The POM is read as Maven's effective model ({@link EffectiveModel}):
 * parents flattened, {@code dependencyManagement} applied, BOM imports and properties resolved,
 * profiles active on this machine folded in. Coordinates, scoped deps (bare versions → exact pins),
 * BOM imports, repositories, the compiler level and arguments, annotation processors, source roots,
 * the test and packaging plugins and the inactive profiles' payloads are mapped; other POM features
 * land in the report, which also names what each parent contributed.
 */
public final class PomImporter {

    /**
     * {@code overrides} are the rows of {@code jkBuild} that a version of the POM's own made ({@link
     * ManagedOverrides}); {@code declared} is the {@code group:artifact} of its dependencies, in Maven's order.
     */
    public record Result(
            JkBuild jkBuild, ImportReport report, List<ManagedOverride> overrides, List<String> declared) {}

    /**
     * Outcome of importing a multi-module POM tree: the root's {@link JkBuild} (carrying the
     * workspace block), each module's {@link JkBuild} keyed by the relative module path, one
     * aggregated {@link ImportReport} spanning the root + every child, and every pom.xml of the
     * tree the import read (the root, each module's, the ones inactive profiles list included).
     */
    public record WorkspaceImportResult(
            JkBuild root,
            Map<String, JkBuild> modules,
            ImportReport report,
            Set<Path> pomFiles,
            /** The {@code ~/.jk/config.toml} tables naming the variables the build's credentials come from. */
            List<UserConfigEditor.CredentialTable> machineCredentials,
            /** As {@link Result#overrides}, of every module. */
            List<ManagedOverride> overrides,
            /** As {@link Result#declared}, by the module's path; {@code .} for a POM on its own. */
            Map<String, List<String>> declared) {}

    /** Fetches a file the POM names by URL (a generator's remote spec); an {@link IOException} is the row's reason. */
    @FunctionalInterface
    public interface RemoteFile {
        byte[] fetch(URI uri) throws IOException;
    }

    /** How a refusal for a POM read that stopped advancing opens. */
    public static final String BUDGET_EXCEEDED = "Resolution budget exceeded: ";

    /** The credential tables the POMs' plugins read from the environment, once per id. */
    private final List<UserConfigEditor.CredentialTable> machineCredentials = new ArrayList<>();

    private final ManagedOverrides managedOverrides = new ManagedOverrides();

    final RepoModelResolver resolver;
    private final RemoteFile remote;

    /** How long the POM reads may stand still before the import stops; {@code JK_RESOLVE_TIMEOUT_MS}. */
    private long stallWindowMs = StallWatch.envWindowMs();

    /** The clock the stall window is measured on. */
    private Clock stallClock = Clock.SYSTEM;

    /** The profile ids activated by name ({@code jk import -P}), beside what each POM activates itself. */
    private List<String> activeProfiles = List.of();

    private FrontendCollector frontends = FrontendCollector.OFF;

    /**
     * Maven's {@code settings.xml}: the repositories of its active profiles join every imported
     * manifest's {@code [java.repositories]}, the way Maven consults them beside a POM's own.
     */
    private final MavenSettings settings;

    /**
     * Parents and BOM imports are fetched through {@code repos}, any {@code <repository>} the POM declares
     * among them, and what a generator plugin's URL names over {@code http}.
     */
    public PomImporter(LockRepositories repos, Http http) {
        this(repos, overHttp(http));
    }

    /** {@code remote} answers the URLs a POM's generator plugins read their specs from. */
    public PomImporter(LockRepositories repos, RemoteFile remote) {
        this(repos, remote, MavenSettings.current());
    }

    /** As above over the given Maven settings rather than this machine's — tests. */
    public PomImporter(LockRepositories repos, RemoteFile remote, MavenSettings settings) {
        this.resolver = new RepoModelResolver(repos);
        this.remote = remote;
        this.settings = settings;
    }

    private static RemoteFile overHttp(Http http) {
        return uri -> {
            try {
                HttpResponse<byte[]> response = http.documents().get(uri);
                if (response.statusCode() / 100 != 2) throw new IOException("HTTP " + response.statusCode());
                return response.body();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new IOException("interrupted", e);
            }
        };
    }

    /** This importer with another stall window for its POM reads, in milliseconds ({@code 0} never stops) — tests. */
    PomImporter stallWindowMs(long windowMs) {
        this.stallWindowMs = windowMs;
        return this;
    }

    /** This importer measuring its stall window on {@code clock} — tests. */
    PomImporter stallClock(Clock clock) {
        this.stallClock = clock;
        return this;
    }

    /**
     * This importer activating {@code ids} in every POM it reads, as Maven's {@code -P} does: a
     * profile's modules, dependencies and plugins join the effective model whether or not the POM
     * would activate it here.
     */
    public PomImporter activeProfiles(List<String> ids) {
        this.activeProfiles =
                ids.stream().flatMap(id -> MavenConfig.profileIds(id).stream()).toList();
        return this;
    }

    /** What {@code .mvn/maven.config} says of {@code pom}'s build, with the profiles asked for here joined to its own. */
    private MavenConfig.Options options(Path pom) {
        MavenConfig.Options config = MavenConfig.read(pom);
        List<String> profiles = new ArrayList<>(config.profiles());
        profiles.addAll(activeProfiles);
        return new MavenConfig.Options(config.properties(), List.copyOf(profiles));
    }

    /** Place frontend-maven-plugin builds into {@code frontends}; only {@code jk import} moves files. */
    public PomImporter frontends(FrontendCollector frontends) {
        this.frontends = frontends;
        return this;
    }

    public Result importFrom(Path pomXml) throws IOException {
        Path file = pomXml.toAbsolutePath();
        byte[] xml = Files.readAllBytes(file);
        return watched(() -> {
            Judged single = singleModel(file, xml, options(file));
            Imported imported = importModel(single.model(), remote, settings, null, null, null);
            return withJdkLine(imported, single.jdk(), single.model()).complete();
        });
    }

    /**
     * {@code member} with a managed row for each of {@code versions}, which its Gradle build manages,
     * that the BOMs {@code boms} do not say and it does not write itself; each is added to {@code overrides}.
     */
    public JkBuild managed(
            JkBuild member,
            List<RepositorySpec> repositories,
            List<String> boms,
            Map<String, String> versions,
            List<ManagedOverride> overrides,
            ImportReport.Builder report)
            throws IOException {
        return watched(
                () -> managedOverrides.beside(member, boms, versions, resolver.with(repositories), overrides, report));
    }

    /** A POM with no file behind it (an archive's embedded pom.xml): no {@code relativePath} lookup. */
    public Result importFromBytes(byte[] xml) {
        try {
            return watched(() -> importModel(
                            EffectiveModel.build(
                                    xml,
                                    null,
                                    resolver.newCopy(),
                                    null,
                                    activeProfiles,
                                    new Properties(),
                                    ImportJdk.LTS_BASE),
                            remote,
                            settings,
                            null,
                            null,
                            null)
                    .complete());
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }

    /** One import pass over the POMs; the reads inside may park on a repository. */
    @FunctionalInterface
    private interface Read<T> {
        T run() throws IOException;
    }

    /**
     * Run {@code read} under the stall watch: the parent, BOM and POM reads are the progress, and an
     * import whose reads stop advancing for the window fails with {@link #BUDGET_EXCEEDED} followed
     * by the coordinate being read and the URL waited on, as a lock's resolve does. The window
     * opens with the first read, since nothing before it can park on a repository; an import that
     * reads no POM is never stopped.
     */
    private <T> T watched(Read<T> read) throws IOException {
        StallWatch watch = new StallWatch(
                stallClock,
                stallWindowMs,
                "no POM read",
                resolver::readsCompleted,
                resolver::phase,
                InFlightRequests::waitingOn);
        Thread importing = Thread.currentThread();
        resolver.onFirstRead(() -> watch.start(importing));
        try {
            T out = read.run();
            if (watch.tripped()) throw new IOException(BUDGET_EXCEEDED + watch.stall());
            return out;
        } catch (RepoModelResolver.ReadInterrupted | RepoModelResolver.Unanswered e) {
            if (watch.tripped()) throw new IOException(BUDGET_EXCEEDED + watch.stall(), e);
            throw new IOException(e.getMessage(), e);
        } catch (IOException | RuntimeException e) {
            if (watch.tripped()) throw new IOException(BUDGET_EXCEEDED + watch.stall(), e);
            throw e;
        } finally {
            resolver.onFirstRead(null);
            watch.stop();
        }
    }

    /**
     * One POM imported, before the workspace pass decides which of its platform-supplied versions
     * are written: {@code platformSupplied} names the modules declared without a version that a
     * {@code [java.platform-dependencies]} entry of the manifest supplies, and {@code bomSupplied} those
     * of them a BOM import supplied rather than an ancestor's own {@code dependencyManagement} entry
     * — the ones a BOM of the reactor may turn out to own ({@link ReactorManaged}). {@code
     * reactorSupplied} names the modules declared without a version that a reactor parent's own
     * {@code dependencyManagement} entry supplies: the workspace's version ({@link ReactorVersions}).
     */
    private record Imported(
            JkBuild jkBuild,
            ImportReport report,
            Set<String> platformSupplied,
            Set<String> bomSupplied,
            Set<String> reactorSupplied,
            List<ManagedOverride> overrides,
            List<String> declared) {

        /** The result with every platform-supplied dependency written without a version. */
        Result platformManaged() {
            return platformManaged(platformSupplied);
        }

        /** The result with each dependency on a module of {@code supplied} written without a version. */
        Result platformManaged(Set<String> supplied) {
            return new Result(PlatformManaged.apply(jkBuild, supplied), report, overrides, declared);
        }

        /** {@link #platformManaged()} for a POM imported on its own, less what nothing gives a version. */
        Result complete() {
            ImportReport.Builder rows = ImportReport.builder();
            for (ImportReport.Issue issue : report.issues()) rows.add(issue);
            Result managed = platformManaged();
            return new Result(Versionless.leaveOut(managed.jkBuild(), rows::error), rows.build(), overrides, declared);
        }
    }

    /**
     * {@code inherited} collects the rows a workspace module inherits and {@code hoisted} the managed
     * pins its reactor parents own; both {@code null} for a POM imported on its own.
     */
    private Imported importModel(
            EffectiveModel em,
            RemoteFile remote,
            MavenSettings settings,
            @Nullable ReactorModelResolver reactor,
            @Nullable InheritedRows inherited,
            @Nullable List<Dependency> hoisted) {
        ImportReport.Builder report = ImportReport.builder();
        reportInheritanceFailure(em, report);
        GeneratorPlugins.Generators generators = GeneratorPlugins.map(em.model(), remote, report);
        UserConfigEditor.CredentialTable registryCredential = generators.registryCredential();
        if (registryCredential != null
                && machineCredentials.stream().noneMatch(c -> c.name().equals(registryCredential.name())))
            machineCredentials.add(registryCredential);
        Set<String> consumedPlugins = new HashSet<>(generators.consumedPlugins());
        consumedPlugins.addAll(BuildExtensions.extensionPlugins(em.model()));
        // hibernate-maven-plugin is the table only when it enhances; its other goals keep the row.
        PluginConfig hibernate = HibernateEnhancePlugin.map(em.model(), report);
        if (hibernate != null) consumedPlugins.add(HibernateEnhancePlugin.MAVEN_PLUGIN);
        LibDirPlugins.Mapped libDir = LibDirPlugins.map(em.model(), PluginFacts.mainClass(em.model()), report);
        if (libDir.consumed()) consumedPlugins.add(LibDirPlugins.DEPENDENCY_PLUGIN);
        HelidonPlugins.Helidon helidon =
                HelidonPlugins.map(em, libDir.libDir(), PluginFacts.mainClass(em.model()), report);
        if (helidon != null) consumedPlugins.addAll(helidon.consumedPlugins());
        SourceTreePlugins.SourceTree sourceTree =
                SourceTreePlugins.map(em, generators.outputRoots(), consumedPlugins, report, inherited, false);
        Project project = mapProject(em, report, sourceTree);
        PluginFacts.ProcessorPaths processorPaths = PluginFacts.annotationProcessorPaths(em.model());
        boolean searched = processorPaths.all().isEmpty();
        // The [java.helidon] table contributes Helidon's processors and its BOM.
        if (helidon != null) processorPaths = helidon.processors(processorPaths);
        processorPaths = LanguagePlugins.kapt(em.model(), processorPaths, report);
        // Maven compiles nothing in a pom module, so asks no version of the paths its parent gives it.
        if ("pom".equals(em.model().getPackaging())) processorPaths = processorPaths.versioned();
        Set<String> platformSupplied = new HashSet<>();
        Set<String> bomSupplied = new HashSet<>();
        Set<String> reactorSupplied = new HashSet<>();
        List<ManagedOverride> overrides = new ArrayList<>();
        PomAggregators aggregators = new PomAggregators(resolver, reactor, report);
        Map<Scope, List<Dependency>> byScope = PomDependencies.map(
                em,
                report,
                processorPaths.all(),
                hoisted,
                helidon == null ? module -> false : helidon::replacesPlatform,
                aggregators,
                platformSupplied,
                bomSupplied,
                reactorSupplied,
                (mgmt, rows) -> overrides.addAll(managedOverrides.add(
                        em,
                        mgmt,
                        resolver.with(withSettingsRepositories(
                                mapRepositories(em.model().getRepositories(), ImportReport.builder()), settings)),
                        gav -> reactor != null && reactor.contains(gav),
                        rows,
                        report)));
        PomDependencies.processorPaths(processorPaths, byScope, report);
        ImportedJUnit.tooOld(Versionless.others(byScope), Map.of(), report);
        ImportedLombok.tooOld(Versionless.others(byScope), Map.of(), report);
        PluginFacts.kotlin(em.model()).map(PluginFacts.Kotlin::version).ifPresent(declared -> {
            VersionSelector from = VersionSelector.parse(declared);
            ImportedKotlin.raisePins(
                    byScope,
                    from,
                    ImportedKotlin.managed(from, LanguagePlugins.kotlinLibrary(em.model()), ImportReport.builder()),
                    report);
        });
        LanguagePlugins.raiseLibraries(em.model(), project, byScope, report);
        ProfileMapping.Mapped profiles =
                ProfileMapping.map(em, report, PomDependencies.profileBoms(resolver, report), aggregators);
        var renamedHandles = OptionalProfileDeps.add(byScope, profiles.optionalDeps(), profiles.optionalDepFeatures());
        Features profileFeatures = OptionalProfileDeps.renameHandles(profiles.features(), renamedHandles);
        List<Repository> repositories = new ArrayList<>(em.model().getRepositories());
        repositories.addAll(profiles.repositories());
        List<RepositorySpec> repos = withSettingsRepositories(mapRepositories(repositories, report), settings);
        warnUnsupportedSections(em, report, /* isWorkspaceRoot= */ false, inherited);

        String mainClass = PluginFacts.mainClass(em.model());
        TestPlugins.TestSettings tests = TestPlugins.map(em.model(), reactorRoot(em, inherited), report);
        if (helidon != null) tests = helidon.tests(tests);
        MigrationPlugins.report(em.model(), report);
        PluginElements.report(em, libDir.consumed(), report);
        PackagingPlugins.Packaging packaging = PackagingPlugins.map(em, mainClass, report);
        JkBuild.Application application = mainClass != null
                ? new JkBuild.Application(
                        mainClass,
                        packaging.fatJar(),
                        false,
                        false,
                        null,
                        packaging.relocate(),
                        List.of(),
                        helidon == null ? libDir.libDir() : helidon.libDir(libDir.libDir()))
                : null;
        JkBuild.Builder builder = JkBuild.builder(project)
                // The workspace root's [format] is the one jk reads; a member inherits the plugin, not the table.
                .format(
                        inherited == null
                                ? FormatPlugins.map(em.model(), report).orElse(JkBuild.FormatConfig.EMPTY)
                                : JkBuild.FormatConfig.EMPTY)
                .dependencies(new JkBuild.Dependencies(byScope, !processorPaths.testOwn()))
                .repositories(repos)
                .features(profileFeatures)
                .profiles(toProfiles(profiles.profiles()))
                .application(application)
                .nativeConfig(packaging.nativeConfig())
                .image(packaging.image())
                .pluginConfig(packaging.springBoot())
                .pluginConfig(packaging.quarkus())
                .pluginConfig(helidon == null ? null : helidon.table())
                .pluginConfig(hibernate)
                .pluginConfig(JavafxMavenPlugin.map(em.model(), report))
                .pluginConfig(LintPlugins.map(em, report, inherited, resolver.repos()));
        for (PluginConfig table : generators.tables()) builder.pluginConfig(table);
        List<ReleaseSources> releases = MultiReleasePlugins.map(em.model(), report);
        JkBuild jkBuild = builder.build(buildBlock(em.model(), sourceTree, tests, report)
                        .withBuildInfo(BuildInfoPlugins.map(em, report).orElse(null))
                        .withModuleServices(ModuleServicesPlugin.map(em, report))
                        .withDokka(BuildInfoPlugins.mapDokka(em, report).orElse(BuildBlock.Dokka.DEFAULT))
                        .withMultiRelease(releases)
                        .withWar(packaging.war())
                        .withJlink(jlink(em, mainClass, helidon, report)))
                .build();
        File module = em.model().getProjectDirectory();
        if (module != null) {
            jkBuild = ProjectFolders.layout(
                    jkBuild, module.toPath(), List.of(PluginFacts.mainSourceDirectory(em.model())));
        }
        jkBuild = withTestRelease(jkBuild, em.model(), report);
        jkBuild = withTestJdk(jkBuild, em.model());
        jkBuild = FoldedJdkRange.apply(jkBuild, em, report);
        if (searched) jkBuild = withoutSearch(jkBuild, em, report);
        List<String> jarExclude = PluginFacts.jarExcludes(em.model());
        if (!jarExclude.isEmpty()) jkBuild = jkBuild.withBuild(jkBuild.build().withJarExclude(jarExclude));
        jkBuild = NullnessImport.map(jkBuild, report);
        jkBuild = withSourceTarget(jkBuild, em.model(), report);
        Map<String, String> manifest = new LinkedHashMap<>(PluginFacts.manifestEntries(em.model()));
        // A [java.multi-release] jar carries the attribute already.
        if (!releases.isEmpty()) manifest.remove(Attributes.Name.MULTI_RELEASE.toString());
        if (!manifest.isEmpty()) jkBuild = jkBuild.withManifest(manifest);
        jkBuild = frontends.member(em.model(), jkBuild, report, inherited == null);
        if (jkBuild.project().nodeSpec().isEmpty() && em.model().getProjectDirectory() != null) {
            jkBuild = NodeImportMapping.apply(
                    jkBuild,
                    NodeImportMapping.quinoa(em.model().getProjectDirectory().toPath(), report));
        }
        return new Imported(
                jkBuild,
                report.build(),
                platformSupplied,
                bomSupplied,
                reactorSupplied,
                overrides,
                em.model().getDependencies().stream()
                        .map(d -> d.getGroupId() + ":" + d.getArtifactId())
                        .toList());
    }

    /** The JDK whose javac looks for no processor on the class path unless told to. */
    private static final int SEARCHES_NO_MORE = 23;

    /**
     * {@code build} without a search for processors where Maven has none: its POM names no processor,
     * and javac stopped looking for them on the class path in JDK 23, on which this build runs at
     * the earliest. jk looks there whatever the JDK.
     */
    private static JkBuild withoutSearch(JkBuild build, EffectiveModel em, ImportReport.Builder report) {
        if (em.jdk() < SEARCHES_NO_MORE) return build;
        File dir = em.model().getProjectDirectory();
        if (dir != null) {
            List<String> roots = new ArrayList<>(List.of(
                    PluginFacts.mainSourceDirectory(em.model()),
                    "src/test/java",
                    "src/main/groovy",
                    "src/test/groovy"));
            roots.addAll(build.build().extraSrc());
            roots.addAll(build.build().testExtraSrc());
            if (roots.stream()
                    .map(dir.toPath()::resolve)
                    .noneMatch(r -> Languages.anySourceUnder(r, ".java") || Languages.anySourceUnder(r, ".groovy")))
                return build;
        }
        JkBuild written = ImportedJavac.withoutProcessors(build, true, true);
        if (written.equals(build)) return build;
        report.warning(
                "the POM names no annotation processor and is built on JDK " + em.jdk() + ", whose javac runs none"
                        + " it finds on the class path: wrote -proc:none to [java.javac] args; delete it to run them");
        return written;
    }

    /**
     * {@code [java.jlink]} for an application: {@code javafx-maven-plugin}'s jlink settings, else
     * {@code helidon-maven-plugin}'s {@code jlink-image} goal under a {@code [java.helidon]} table.
     */
    private static @Nullable Jlink jlink(
            EffectiveModel em,
            @Nullable String mainClass,
            HelidonPlugins.@Nullable Helidon helidon,
            ImportReport.Builder report) {
        if (mainClass == null) return null;
        Jlink javafx = JavafxMavenPlugin.jlink(em.model(), report);
        if (javafx != null || helidon == null) return javafx;
        return helidon.jlink();
    }

    /**
     * {@code [java.javac] args} from {@code <compilerArgs>}, with a {@code [java.javac.test]} table when a
     * compiler execution reached one compile step alone; {@code [java.build]} / {@code [test]} extra
     * source roots; {@code [java.build] include-src} / {@code exclude-src} and {@code [test]
     * include-src} / {@code exclude-src} from the compiler's {@code <includes>}, {@code <excludes>},
     * {@code <testIncludes>} and {@code <testExcludes>}; {@code [test]} tag
     * filters, excluded classes and dependencies, JVM flags and system properties from Surefire and
     * Failsafe; Failsafe's class patterns and excludes as {@code [test.suites.integration]}.
     */
    private static BuildBlock buildBlock(
            Model model,
            SourceTreePlugins.SourceTree sourceTree,
            TestPlugins.TestSettings tests,
            ImportReport.Builder report) {
        // A POM's direct version is the version Maven used, whatever a transitive asked for.
        BuildBlock build = BuildBlock.EMPTY.withTestFailures(tests.failures());
        PluginFacts.CompilerArgs args =
                withoutModuleLints(model, onTheTestsPath(model, sourceTree, PluginFacts.compilerArgs(model)), report);
        if (args.split()) {
            build = build.withJavac(new JavacConfig(Map.of(), args.main(), new JavacConfig(Map.of(), args.test())));
            report.warning("<compilerArgs> split into [java.javac] args and [java.javac.test] args");
        } else if (!args.main().isEmpty()) {
            build = build.withJavac(new JavacConfig(Map.of(), args.main()));
        }
        if (!args.granted().isEmpty()) {
            report.warning("<compilerArgs>: dropped "
                    + packagesOf(args.granted()).size() + " -J jdk.compiler opens jk already grants");
        }
        if (!sourceTree.extraSrc().isEmpty()) build = build.withExtraSrc(sourceTree.extraSrc());
        List<String> testExtraSrc = new ArrayList<>(sourceTree.testExtraSrc());
        // A <testSourceDirectory> neither layout has (guava's `test`, beside its `src`) is where
        // the tests are: [java.test] extra-src, or jk compiles and runs none of them.
        String testDir = PluginFacts.testSourceDirectory(model);
        if (testDir != null && !testExtraSrc.contains(testDir)) testExtraSrc.add(0, testDir);
        if (!testExtraSrc.isEmpty()) build = build.withTestExtraSrc(testExtraSrc);
        if (!sourceTree.resources().isEmpty()) build = build.withResources(sourceTree.resources());
        if (!tests.excludeClasses().isEmpty()) build = build.withTestExcludeClasses(tests.excludeClasses());
        if (!tests.scan().isDefault()) build = build.withTestScan(tests.scan());
        if (!tests.excludeDependencies().isEmpty())
            build = build.withTestExcludeDependencies(tests.excludeDependencies());
        Map<String, DeclaredSuite> suites = TestPlugins.suites(tests, model, report);
        if (!suites.isEmpty()) build = build.withTestSuites(suites);
        if (!tests.jvm().isEmpty()) build = build.withTestJvm(tests.jvm());
        if (!tests.env().isEmpty()) build = build.withTestEnv(tests.env());
        List<String> mainRoots = new ArrayList<>(List.of(PluginFacts.mainSourceDirectory(model)));
        mainRoots.addAll(sourceTree.extraSrc());
        List<String> testRoots = new ArrayList<>(List.of("src/test/java"));
        testRoots.addAll(testExtraSrc);
        SourceFilter main = CompilerRuns.sources(model, false, mainRoots, report);
        SourceFilter test = CompilerRuns.sources(model, true, testRoots, report);
        CompilerRuns.reportMerged(model, false, report);
        CompilerRuns.reportMerged(model, true, report);
        if (!test.exclude().isEmpty()) build = build.withTestExcludeSrc(test.exclude());
        BuildBlock.SourceGlobs globs =
                new BuildBlock.SourceGlobs(main.include(), mainExcludes(model, main.exclude(), report), test.include());
        if (!globs.isDefault()) build = build.withSourceGlobs(globs);
        List<BuildBlock.KotlinPluginDecl> kotlinPlugins = LanguagePlugins.kotlinPlugins(model, report);
        if (!kotlinPlugins.isEmpty()) build = build.withKotlinPlugins(kotlinPlugins);
        return build.withKotlinc(LanguagePlugins.kotlinc(model, kotlinFrom(model, ImportReport.builder()), report));
    }

    /**
     * The compiler's main {@code <excludes>} as {@code [java.build] exclude-src}, less a {@code
     * module-info.java} the main compile keeps: Maven compiles the classes without the descriptor
     * and a later step (ModiTect, gson's) adds it to the jar, which jk does not run, so jk compiles
     * the descriptor with the classes ({@link #javaLevel}, {@link #withoutModuleLints}) and the jar
     * stays a module. A descriptor a {@code [java.multi-release]} entry takes stays excluded.
     */
    private static List<String> mainExcludes(Model model, List<String> globs, ImportReport.Builder report) {
        if (globs.isEmpty() || !declaresModule(model) || descriptorVersioned(model)) return globs;
        List<String> kept =
                globs.stream().filter(g -> !PluginFacts.namesDescriptor(g)).toList();
        boolean linted = PluginFacts.compilerArgs(model).main().stream()
                .anyMatch(a -> a.startsWith("-Xlint") && !a.equals("-Xlint:none"));
        if (kept.size() != globs.size() && !linted) {
            // A linted compile has withoutModuleLints' row, which says the same.
            report.warning("maven-compiler-plugin <excludes> module-info.java: not imported; the descriptor"
                    + " compiles with the classes, so the jar is a module as the one a later Maven step writes");
        }
        return kept;
    }

    /** {@code com.sun.tools.javac.api} out of {@code -J--add-exports=jdk.compiler/com.sun.tools.javac.api=ALL-UNNAMED}. */
    private static List<String> packagesOf(List<String> granted) {
        List<String> out = new ArrayList<>();
        for (String line : granted) {
            int slash = line.indexOf('/');
            int eq = line.indexOf('=', slash);
            out.add(slash < 0 || eq < 0 ? line : line.substring(slash + 1, eq));
        }
        return out;
    }

    private static Profiles toProfiles(List<ProfileMapping.CompilerProfile> mapped) {
        Map<String, Profile> byName = new LinkedHashMap<>();
        for (ProfileMapping.CompilerProfile p : mapped) {
            byName.put(p.id(), new Profile(p.id(), null, p.javac(), p.jvmArgs()));
        }
        return new Profiles(byName);
    }

    /** The top of the checkout the module is in; null for a POM with no directory. */
    private static @Nullable Path reactorRoot(EffectiveModel em, @Nullable InheritedRows inherited) {
        if (inherited != null) return inherited.rootDir();
        File dir = em.model().getProjectDirectory();
        return dir == null ? null : LintPlugins.reactorRoot(em, dir.toPath());
    }

    /** A parent no repository has is a Tier-3 row: the POM is imported on its own declarations. */
    private static void reportInheritanceFailure(EffectiveModel em, ImportReport.Builder report) {
        if (em.failure() == null) return;
        Parent parent = em.raw().getParent();
        String subject = parent == null
                ? "effective model not built"
                : "parent " + parent.getGroupId() + ":" + parent.getArtifactId() + ":" + parent.getVersion()
                        + " not resolved";
        report.error(subject + " (" + em.failure() + "); nothing inherited, and what it gives a version is left out");
    }

    /**
     * Import a multi-module Maven build into a workspace-root {@code JkBuild} plus per-module
     * builds. No {@code <modules>} anywhere → single-POM import. The reactor is walked the way
     * Maven walks it ({@link ReactorModules}): aggregators recurse, active profiles contribute, and
     * sibling POMs answer parent and BOM lookups first, so the reactor never goes to the network
     * for itself.
     */
    public WorkspaceImportResult importWorkspace(Path rootPom) throws IOException {
        return watched(() -> importReactor(rootPom));
    }

    private WorkspaceImportResult importReactor(Path rootPom) throws IOException {
        machineCredentials.clear();
        Path rootFile = rootPom.toAbsolutePath();
        byte[] rootXml = Files.readAllBytes(rootFile);
        Model rootRaw = EffectiveModel.rawModel(rootXml);
        MavenConfig.Options options = options(rootFile);
        if (!ReactorModules.declaresModules(rootRaw)) {
            Judged judged = singleModel(rootFile, rootXml, options);
            Result single = withJdkLine(
                            importModel(judged.model(), remote, settings, null, null, null),
                            judged.jdk(),
                            judged.model())
                    .complete();
            return new WorkspaceImportResult(
                    single.jkBuild(),
                    Map.of(),
                    single.report(),
                    Set.of(rootFile),
                    List.copyOf(machineCredentials),
                    single.overrides(),
                    Map.of(".", single.declared()));
        }

        ImportReport.Builder report = ImportReport.builder();
        ImportJdk jdk = reactorJdk(rootFile, rootXml, rootRaw, options);
        int jdkLine = report.size();
        reportUnknownProfiles(options.profiles(), rootRaw, report);
        ReactorModelResolver reactor =
                new ReactorModelResolver(resolver, options.profiles(), options.properties(), jdk.feature());
        List<String> activated = new ArrayList<>();
        // A profile an ancestor activates is listed once, under the first module inheriting it.
        Set<String> seenProfiles = new HashSet<>();
        // Each module is imported as the walk reaches it and its effective model is dropped right
        // after: what stays of a module is its JkBuild and its rows.
        Map<String, Imported> imported = new LinkedHashMap<>();
        Map<String, Set<String>> reactorSupplied = new LinkedHashMap<>();
        ModuleRows moduleRows = new ModuleRows();
        InheritedRows inherited = new InheritedRows(Objects.requireNonNull(rootFile.getParent()));
        // The managed pins a reactor parent owns are written once, on the root, whose table every
        // member's lock reads.
        List<Dependency> hoistedManaged = new ArrayList<>();
        ReactorManaged reactorManaged = new ReactorManaged();
        ReactorModules.Reactor found =
                ReactorModules.collect(rootFile, rootXml, rootRaw, reactor, report, (leaf, model) -> {
                    List<String> here = ImportJdk.activatedHere(model, seenProfiles);
                    if (!here.isEmpty()) activated.add(leaf.path() + ": " + String.join(", ", here));
                    Imported child = importModel(model, remote, settings, reactor, inherited, hoistedManaged);
                    imported.put(leaf.path(), child);
                    reactorSupplied.put(leaf.path(), child.reactorSupplied());
                    moduleRows.addAll(leaf.path(), child.report());
                    if ("pom".equals(model.model().getPackaging())) reactorManaged.add(leaf.ga(), model);
                });
        List<ReactorModules.Leaf> leaves = found.modules();
        EffectiveModel rootModel = reactor.effective(rootFile);
        List<String> atRoot = ImportJdk.activatedHere(rootModel, seenProfiles);
        if (!atRoot.isEmpty()) activated.add("pom.xml: " + String.join(", ", atRoot));
        report.insertWarning(jdkLine, jdk.reportLine(activated));
        reactorManaged.add(
                rootModel.model().getGroupId() + ":" + rootModel.model().getArtifactId(), rootModel);
        for (ReactorModules.Leaf bom : found.boms()) reactorManaged.add(bom.ga(), reactor.effective(bom.pomFile()));
        reportInheritanceFailure(rootModel, report);
        if (leaves.isEmpty() && found.boms().isEmpty()) reportInactiveModules(rootModel, report);
        SourceTreePlugins.SourceTree rootSourceTree = SourceTreePlugins.map(
                rootModel, Map.of(), BuildExtensions.extensionPlugins(rootModel.model()), report, inherited, true);
        Project rootProject = mapProject(rootModel, report, rootSourceTree);
        warnUnsupportedSections(rootModel, report, /* isWorkspaceRoot= */ true, inherited);
        inherited.flush(report);
        String rootMainClass = PluginFacts.mainClass(rootModel.model());
        JkBuild.Application rootApplication =
                rootMainClass != null ? new JkBuild.Application(rootMainClass, false) : null;

        List<RepositorySpec> rootRepositories =
                withSettingsRepositories(mapRepositories(rootModel.model().getRepositories(), report), settings);
        Map<String, JkBuild> imports = WorkspaceRepositories.disambiguateRepositories(
                rootRepositories,
                SelfHostedFrameworks.strip(
                        memberBuilds(imported, reactorManaged, found.unbuilt()),
                        found.boms(),
                        rootProject.version(),
                        report),
                report);
        // A version a reactor parent manages is the workspace's: its members read it as
        // `x.workspace = true`, and a version a module writes itself stays that module's pin.
        Set<String> reactorCoordinates = new HashSet<>(found.unbuilt().keySet());
        for (JkBuild member : imports.values())
            reactorCoordinates.add(
                    member.project().group() + ":" + member.project().name());
        for (ReactorModules.Leaf bom : found.boms()) reactorCoordinates.add(bom.ga());
        ReactorVersions.Hoisted shared = ReactorVersions.hoist(imports, reactorSupplied, reactorCoordinates);
        Map<String, JkBuild> members = shared.members();
        SiblingNames.report(members, report);
        // The workspace root is a coordination point — no deps of its own — but it owns the one
        // repository list the workspace lock resolves against, so every member's `<repositories>`
        // is hoisted onto it.
        JkBuild rootJkBuild = JkBuild.builder(rootProject)
                .format(FormatPlugins.map(rootModel.model(), report).orElse(JkBuild.FormatConfig.EMPTY))
                .workspace(new Workspace(
                        leaves.stream().map(ReactorModules.Leaf::path).toList(), shared.dependencies()))
                .repositories(WorkspaceRepositories.hoistRepositories(rootRepositories, members.values()))
                .application(rootApplication)
                .build(BuildBlock.EMPTY)
                .build();
        // Rewrite inter-module Maven deps to workspace edges (and test-jar → kind=tests).
        Map<String, String> siblingByGa = SiblingEdges.siblingGaIndex(rootJkBuild, members.values());
        Set<String> sharedNames = SiblingNames.shared(members);
        Map<String, String> bomByGa = bomGaIndex(found.boms());
        // A reactor parent's managed pin on a reactor POM is the workspace's to supply.
        hoistedManaged.removeIf(d -> SiblingEdges.namesReactorPom(d.module(), siblingByGa, found.unbuilt(), bomByGa));
        if (!hoistedManaged.isEmpty()) {
            Map<Scope, List<Dependency>> rootDeps = new EnumMap<>(Scope.class);
            rootDeps.put(Scope.MANAGED, hoistedManaged);
            rootJkBuild = rootJkBuild.withDependencyScopes(rootDeps);
            ManagedRows.reportHoisted(hoistedManaged, report);
        }
        Set<String> importedBoms = new HashSet<>();
        Map<String, JkBuild> rewritten = new LinkedHashMap<>();
        for (var e : members.entrySet()) {
            String path = e.getKey();
            JkBuild edges = SiblingEdges.rewrite(
                    e.getValue(),
                    siblingByGa,
                    sharedNames,
                    bomByGa,
                    found.unbuilt(),
                    importedBoms,
                    reactorManaged,
                    path,
                    moduleRows);
            rewritten.put(
                    path, Versionless.leaveOut(edges, row -> moduleRows.add(path, ImportReport.Severity.ERROR, row)));
        }
        rootJkBuild = SiblingEdges.hoistManaged(rootJkBuild, rewritten);
        moduleRows.flush(report);
        for (String bom : bomByGa.values()) {
            if (importedBoms.contains(bom)) continue;
            report.warning(bom + " is a BOM no module imports; not a workspace module");
        }
        Map<String, List<String>> declared = new LinkedHashMap<>();
        imported.forEach((path, child) -> declared.put(path, child.declared()));
        FrontendImport.Relocated placed = frontends.place(
                rootModel.model(), Objects.requireNonNull(rootFile.getParent()), rootJkBuild, rewritten, report);
        return new WorkspaceImportResult(
                placed.root(),
                placed.members(),
                report.build(),
                found.pomFiles(),
                List.copyOf(machineCredentials),
                imported.values().stream()
                        .flatMap(i -> i.overrides().stream())
                        .distinct()
                        .toList(),
                declared);
    }

    /**
     * Each member's manifest with its platform-supplied versions written as the platform's, less
     * what a BOM of the reactor itself supplied: that BOM is no {@code [platform]} row under jk
     * ({@link SiblingEdges}), so nothing would supply the versions it manages, and the member keeps
     * those as the effective POM resolved them ({@link ReactorManaged}).
     */
    private static Map<String, JkBuild> memberBuilds(
            Map<String, Imported> imported,
            ReactorManaged reactorManaged,
            Map<String, ReactorModules.Unbuilt> unbuilt) {
        Map<String, JkBuild> builds = new LinkedHashMap<>();
        for (Map.Entry<String, Imported> e : imported.entrySet()) {
            Imported member = e.getValue();
            Set<String> supplied = new HashSet<>(member.platformSupplied());
            supplied.removeAll(member.bomSupplied());
            supplied.addAll(reactorManaged.keep(member.jkBuild(), member.bomSupplied(), unbuilt));
            builds.put(e.getKey(), member.platformManaged(supplied).jkBuild());
        }
        return builds;
    }

    /** {@code group:artifact} → root-relative path for every BOM leaf of the reactor. */
    private static Map<String, String> bomGaIndex(List<ReactorModules.Leaf> boms) {
        Map<String, String> ga = new LinkedHashMap<>();
        for (ReactorModules.Leaf bom : boms) ga.put(bom.ga(), bom.path());
        return ga;
    }

    /** A POM's effective model as built on the JDK the import judged it to run on, and that JDK. */
    private record Judged(EffectiveModel model, ImportJdk jdk) {}

    /**
     * A POM without modules read as on its JDK ({@link ImportJdk}): the declared runtime, else its
     * levels as read on the oldest LTS, built again on the JDK they pick when that is another.
     */
    private Judged singleModel(Path file, byte[] xml, MavenConfig.Options options) {
        Path dir = Objects.requireNonNull(file.getParent());
        ImportJdk named = ImportJdk.declaredRuntime(dir).orElse(null);
        int first = named != null ? named.feature() : ImportJdk.LTS_BASE;
        EffectiveModel probe = EffectiveModel.build(
                xml, file, resolver.newCopy(), null, options.profiles(), options.properties(), first);
        if (named != null) return new Judged(probe, named);
        ImportJdk.Levels levels = new ImportJdk.Levels();
        levels.add(probe.model(), "pom.xml");
        ImportJdk jdk = levels.decide();
        if (jdk.feature() == first) return new Judged(probe, jdk);
        return new Judged(
                EffectiveModel.build(
                        xml, file, resolver.newCopy(), null, options.profiles(), options.properties(), jdk.feature()),
                jdk);
    }

    /**
     * The JDK a reactor is read as built on ({@link ImportJdk}): the declared runtime, else the
     * levels every module declares when the reactor is walked on the oldest LTS.
     */
    private ImportJdk reactorJdk(Path rootFile, byte[] rootXml, Model rootRaw, MavenConfig.Options options)
            throws IOException {
        Optional<ImportJdk> named = ImportJdk.declaredRuntime(Objects.requireNonNull(rootFile.getParent()));
        if (named.isPresent()) return named.get();
        ImportJdk.Levels levels = new ImportJdk.Levels();
        ReactorModelResolver probe =
                new ReactorModelResolver(resolver, options.profiles(), options.properties(), ImportJdk.LTS_BASE);
        ReactorModules.collect(
                rootFile,
                rootXml,
                rootRaw,
                probe,
                ImportReport.builder(),
                (leaf, model) -> levels.add(model.model(), leaf.path()));
        levels.add(probe.effective(rootFile).model(), "pom.xml");
        return levels.decide();
    }

    /** {@code imported} with the line saying which JDK its POM was read as built on first in its report. */
    private static Imported withJdkLine(Imported imported, ImportJdk jdk, EffectiveModel em) {
        List<String> here = ImportJdk.activatedHere(em, new HashSet<>());
        ImportReport.Builder report = ImportReport.builder()
                .warning(jdk.reportLine(here.isEmpty() ? List.of() : List.of("pom.xml: " + String.join(", ", here))));
        for (ImportReport.Issue issue : imported.report().issues()) report.add(issue);
        return new Imported(
                imported.jkBuild(),
                report.build(),
                imported.platformSupplied(),
                imported.bomSupplied(),
                imported.reactorSupplied(),
                imported.overrides(),
                imported.declared());
    }

    /**
     * Modules listed only in profiles Maven would not activate here leave nothing to build: a Tier-3
     * row names the profiles and the {@code -P} that activates one, as Maven's does.
     */
    private static void reportInactiveModules(EffectiveModel root, ImportReport.Builder report) {
        List<String> inactive = new ArrayList<>();
        for (var profile : root.raw().getProfiles()) {
            if (!profile.getModules().isEmpty() && !root.isActive(profile)) inactive.add(profile.getId());
        }
        if (inactive.isEmpty()) return;
        report.error("<modules> only in inactive profiles (" + String.join(", ", inactive)
                + "); no module imported. Re-run jk import pom.xml -P " + inactive.getFirst());
    }

    /** A {@code -P} id no {@code <profile>} of the root POM declares is a row; a member's own profile still activates there. */
    private void reportUnknownProfiles(List<String> profiles, Model rootRaw, ImportReport.Builder report) {
        for (String asked : profiles) {
            String id = asked.startsWith("!") ? asked.substring(1) : asked;
            boolean declared = rootRaw.getProfiles().stream().anyMatch(p -> id.equals(p.getId()));
            if (!declared) {
                report.warning("-P " + asked + ": the root POM has no such profile; only members declaring it use it");
            }
        }
    }

    // --- project ------------------------------------------------------------

    /**
     * {@code java =} is the language level: the declared compiler level, raised to jk's floor when
     * older (with a row saying so), 25 when nothing declares one. {@code jdk =} is written only for
     * a toolchain the POM pins on purpose — a level alone never provisions a runtime.
     */
    private static Project mapProject(
            EffectiveModel em, ImportReport.Builder report, SourceTreePlugins.SourceTree sourceTree) {
        Model model = em.model();
        Parent parent = model.getParent();
        String group = model.getGroupId() != null ? model.getGroupId() : parent != null ? parent.getGroupId() : null;
        String version = model.getVersion() != null ? model.getVersion() : parent != null ? parent.getVersion() : null;
        if (group == null || group.isBlank()) {
            throw new PomParseException("POM has no <groupId> and no <parent><groupId>");
        }
        if (version == null || version.isBlank()) {
            throw new PomParseException("POM has no <version> and no <parent><version>");
        }
        if (model.getArtifactId() == null) {
            throw new PomParseException("POM missing required <artifactId>");
        }
        version = concreteVersion(version, model, report);
        int level = javaLevel(model, report);
        String description = description(em);
        VersionSelector kotlin = kotlinFrom(model, report);
        // A Kotlin module leaves `java` at 0; one whose main tree also carries Java sources is
        // mixed and declares both, so javac compiles those against kotlinc's output.
        int java = kotlin == null || javaMainBesideKotlin(model, kotlin, report) ? level : 0;
        return Project.builder(group, model.getArtifactId(), version)
                .jdk(toolchainPin(model, report))
                .java(java)
                .kotlin(kotlin)
                .groovy(LanguagePlugins.groovy(model, report))
                .scala(LanguagePlugins.scala(model, report))
                .sourcesMode(sourceTree.sources())
                .javadocMode(sourceTree.javadoc())
                .description(description)
                .build();
    }

    /**
     * The POM's own {@code <description>}, or one inherited from a parent in the same source tree;
     * a published parent's describes the framework, never this project, so it is dropped.
     */
    private static @Nullable String description(EffectiveModel em) {
        String description = em.model().getDescription();
        if (description == null || description.isBlank()) return null;
        if (em.raw().getDescription() != null) return description;
        boolean published = em.ancestors().stream()
                .filter(a -> a.raw().getDescription() != null)
                .findFirst()
                .map(EffectiveModel.Ancestor::published)
                .orElse(false);
        return published ? null : description;
    }

    /**
     * A CI-friendly version the effective model left uninterpolated names a property neither {@code
     * .mvn/maven.config} nor any POM in the chain defines (Maven takes it from {@code -D}); it is
     * filled from the model's own properties where it can be, and what is left is written as {@link
     * CiFriendlyVersions#FALLBACK} with a row naming the property.
     */
    private static String concreteVersion(String version, Model model, ImportReport.Builder report) {
        if (!CiFriendlyVersions.hasPlaceholder(version)) return version;
        String filled = CiFriendlyVersions.interpolate(version, model.getProperties()::getProperty);
        List<String> missing = CiFriendlyVersions.unresolved(filled);
        if (missing.isEmpty()) return filled;
        report.warning("<version>" + version + "</version>: " + String.join(", ", missing)
                + " is undefined (set -D" + missing.getFirst() + " in .mvn/maven.config); written as version = \""
                + CiFriendlyVersions.FALLBACK + "\"");
        return CiFriendlyVersions.FALLBACK;
    }

    /** The first {@code --release} that compiles a module descriptor. */
    private static final int MODULES = 9;

    private static int javaLevel(Model model, ImportReport.Builder report) {
        Optional<CompilerLevels.Level> declared = CompilerLevels.main(model);
        if (declared.isEmpty()) return 25;
        int release = declared.get().release();
        String apart = CompilerLevels.apart(model);
        if (apart != null) report.warning(apart + ": [java] version holds one level, " + release + " for both");
        if (release >= PluginFacts.JAVA_FLOOR) return release;
        if (release < MODULES && declaresModule(model) && !descriptorVersioned(model)) {
            // Maven compiles the classes at the level and module-info.java apart (an excluded
            // descriptor that ModiTect or a second compiler execution adds, gson's); jk compiles
            // the main tree in one javac, which needs 9 for the descriptor.
            report.warning(declared.get().origin() + " " + release + " written as [java] version = " + MODULES
                    + ": the main sources hold module-info.java, which compiles from --release " + MODULES);
            return MODULES;
        }
        if (release >= JavaRelease.OLDEST) {
            // Kept: the toolchain JDK cross-compiles with --release, as Maven's newer javac does; a
            // raise would change what compiles (an API overload added later is ambiguous at 17).
            report.warning(declared.get().origin() + " " + release + " kept as [java] version = " + release
                    + ", below JumpKick's minimum " + PluginFacts.JAVA_FLOOR + ": compiled with "
                    + (CompilerLevels.againstJdk(model)
                            ? "-source/-target " + release + " against the build JDK's API, as Maven does"
                                    + " ([java.javac] source-target)"
                            : "--release " + release));
            return release;
        }
        report.warning(declared.get().origin() + " " + release + " raised to [java] version = " + JavaRelease.OLDEST
                + ", the oldest --release a current javac has");
        return JavaRelease.OLDEST;
    }

    /** {@code build} with {@code [java.javac] source-target} when the POM's level is no {@code release}. */
    private static JkBuild withSourceTarget(JkBuild build, Model model, ImportReport.Builder report) {
        if (build.project().java() <= 0 || !CompilerLevels.againstJdk(model)) return build;
        // Below the floor javaLevel's row already says how the level compiles.
        if (build.project().java() >= PluginFacts.JAVA_FLOOR)
            report.warning(
                    "<source>/<target> without <release>: [java.javac] source-target = true, compiled with -source/-target"
                            + " against the build JDK's API as Maven does (--release would hide the JDK's newer and internal APIs)");
        return build.withBuild(build.build().withJavac(build.build().javac().withSourceTarget(true)));
    }

    /**
     * {@code [java.test] jdk} from Surefire's {@code <jdkToolchain>}: the tests' JDK apart from the
     * compile's {@code <toolchains>} one (the {@code jdk} table), as Maven runs them (guava: compiled
     * on 24, tested on the JDK Maven runs on). Not written when it is the toolchain's line, nor
     * without a toolchain when the tests' own level asks for that line anyway.
     */
    private static JkBuild withTestJdk(JkBuild build, Model model) {
        Optional<Integer> line = TestPlugins.jdkToolchain(model);
        if (line.isEmpty()) return build;
        String compile = build.project().jdk();
        int compileLine = compile == null ? 0 : ImportJdk.feature(compile);
        if (line.get() == compileLine) return build;
        int level = Math.max(build.build().javac().testRelease(build.project().java()), JavaRelease.FLOOR);
        if (compile == null && line.get() <= level) return build;
        return build.withBuild(build.build().withTestJdk(Integer.toString(line.get())));
    }

    /**
     * {@code build} with {@code [java.javac.test] release} when the POM compiles its tests above the
     * module's level ({@code maven.compiler.testRelease}: gson's library at 8, its tests at 11 or
     * 17), so a suite that uses a newer API than the library compiles as under Maven.
     */
    private static JkBuild withTestRelease(JkBuild build, Model model, ImportReport.Builder report) {
        int level = build.project().java();
        Optional<CompilerLevels.Level> test = CompilerLevels.tests(model);
        if (test.isEmpty() || level <= 0) return build;
        int main = CompilerLevels.main(model).map(CompilerLevels.Level::release).orElse(level);
        if (test.get().release() < main) {
            report.warning(test.get().origin() + " " + test.get().release() + " is below the module's " + main
                    + ": not imported; JumpKick compiles the tests at the module's level");
        }
        if (test.get().release() <= level) return build;
        JavacConfig javac = build.build().javac();
        JavacConfig tests = javac.forTests();
        JavacConfig withRelease = new JavacConfig(
                javac.plugins(),
                javac.args(),
                new JavacConfig(tests.plugins(), tests.args(), null, test.get().release()),
                null);
        return build.withBuild(build.build().withJavac(withRelease));
    }

    /**
     * {@code args} with the test compile's as a class path has them, when the module's descriptor is
     * the main sources' alone: Maven compiles such tests into the module, jk beside it.
     */
    private static PluginFacts.CompilerArgs onTheTestsPath(
            Model model, SourceTreePlugins.SourceTree sourceTree, PluginFacts.CompilerArgs args) {
        File dir = model.getProjectDirectory();
        if (dir == null || !declaresModule(model)) return args;
        List<String> roots = new ArrayList<>(sourceTree.testExtraSrc());
        String declared = PluginFacts.testSourceDirectory(model);
        roots.add(declared == null ? "src/test/java" : declared);
        for (String root : roots)
            if (Files.isRegularFile(dir.toPath().resolve(root).resolve(CompilerRuns.DESCRIPTOR))) return args;
        return new PluginFacts.CompilerArgs(args.main(), JavacOptions.onClassPath(args.test()), args.granted());
    }

    /**
     * {@code args} with javac's {@code exports} lint off when Maven's compile excluded the
     * {@code module-info.java} jk compiles with the classes (gson: the descriptor ModiTect adds at
     * package): under Maven the classes were no module, so {@code -Xlint:all} never ran the module
     * lints, and with gson's {@code -Werror} their warnings would fail a compile Maven's passes.
     */
    private static PluginFacts.CompilerArgs withoutModuleLints(
            Model model, PluginFacts.CompilerArgs args, ImportReport.Builder report) {
        boolean excluded = CompilerRuns.leavesDescriptorOut(model);
        boolean linted = args.main().stream().anyMatch(a -> a.startsWith("-Xlint") && !a.equals("-Xlint:none"));
        if (!excluded || !linted || !declaresModule(model) || descriptorVersioned(model)) return args;
        report.warning("module-info.java, which Maven's compile excluded, compiles with the classes: -Xlint:-exports"
                + " added, so the module lints Maven never ran stay off");
        List<String> main = new ArrayList<>(args.main());
        main.add("-Xlint:-exports");
        List<String> test = new ArrayList<>(args.test());
        if (test.stream().anyMatch(a -> a.startsWith("-Xlint") && !a.equals("-Xlint:none")))
            test.add("-Xlint:-exports");
        return new PluginFacts.CompilerArgs(main, test, args.granted());
    }

    /**
     * True when a multi-release execution compiles the main root's {@code module-info.java} (guava:
     * its {@code <includes>} take the descriptor alone, at 9, into {@code META-INF/versions/9}): the
     * main classes then compile without it, at the POM's level, and need neither 9 nor the module
     * lints off ({@code [java.multi-release]}, the pack's {@code MemberActions.versionedDescriptor}).
     */
    private static boolean descriptorVersioned(Model model) {
        String root =
                Path.of(PluginFacts.mainSourceDirectory(model)).normalize().toString();
        for (ReleaseSources e : MultiReleasePlugins.map(model, ImportReport.builder())) {
            boolean takes = e.include().isEmpty()
                    || e.include().stream()
                            .anyMatch(g -> FileSystems.getDefault()
                                    .getPathMatcher("glob:" + g)
                                    .matches(Path.of("module-info.java")));
            if (takes
                    && e.src().stream()
                            .anyMatch(s -> Path.of(s).normalize().toString().equals(root))) return true;
        }
        return false;
    }

    /** True when the module's main source root holds a {@code module-info.java}. */
    private static boolean declaresModule(Model model) {
        String dir = model.getBuild() == null ? null : model.getBuild().getSourceDirectory();
        Path root = dir != null
                ? Path.of(dir)
                : model.getProjectDirectory() == null
                        ? null
                        : model.getProjectDirectory().toPath().resolve("src/main/java");
        if (root != null && !root.isAbsolute() && model.getProjectDirectory() != null) {
            root = model.getProjectDirectory().toPath().resolve(root);
        }
        return root != null && Files.isRegularFile(root.resolve("module-info.java"));
    }

    private static @Nullable String toolchainPin(Model model, ImportReport.Builder report) {
        Optional<String> pin = PluginFacts.toolchainJdk(model);
        if (pin.isEmpty()) return null;
        String spec = pin.get();
        if (Project.majorOf(spec) < PluginFacts.JAVA_FLOOR) {
            report.warning("toolchain JDK " + spec + " is below JumpKick's minimum " + PluginFacts.JAVA_FLOOR
                    + "; no jdk written");
            return null;
        }
        report.warning("<toolchains> JDK " + spec + " written as " + JdkTable.fromRetired(spec)
                + ", a suggestion: the tests run on that JDK when it is installed, else on a newer one"
                + " (add required = true for that line exactly)");
        return spec;
    }

    /**
     * The Kotlin compiler version when {@code kotlin-maven-plugin} is declared anywhere in the
     * chain; a floating default (pinned by {@code jk lock}) when nothing pins it. {@code null} for
     * a Java project.
     */
    private static @Nullable VersionSelector kotlinFrom(Model model, ImportReport.Builder report) {
        Optional<PluginFacts.Kotlin> kotlin = PluginFacts.kotlin(model);
        if (kotlin.isEmpty()) return null;
        String version = kotlin.get().version();
        if (version == null) {
            report.warning("kotlin-maven-plugin: no version found; kotlin = latest, pinned by jk lock");
            return VersionSelector.parse("latest");
        }
        return ImportedKotlin.managed(VersionSelector.parse(version), LanguagePlugins.kotlinLibrary(model), report);
    }

    /**
     * Whether a module with the Kotlin plugin has Java main sources too ({@link
     * PluginFacts#javaMainSources}); a row says the module is mixed and what each key compiles.
     */
    private static boolean javaMainBesideKotlin(Model model, VersionSelector kotlin, ImportReport.Builder report) {
        if (!PluginFacts.javaMainSources(model)) return false;
        report.warning("kotlin-maven-plugin beside Java sources in " + PluginFacts.mainSourceDirectory(model)
                + ": mixed module; java sets javac, kotlin = \"" + kotlin.raw() + "\" sets kotlinc");
        return true;
    }

    // --- repositories -------------------------------------------------------

    /** The name a non-Central repository declared under Central's reserved id is written as. */
    static final String CENTRAL_MIRROR = RepositorySpec.CENTRAL + "-mirror";

    /**
     * Every repository the effective model declares or inherits, with its {@code <releases>} /
     * {@code <snapshots>} policy; Central is the implicit default, and one at another URL under
     * its id (a corporate redirect) is written as {@link #CENTRAL_MIRROR}, since the lock keeps
     * {@code central} for Central itself. A plaintext {@code http://} repository is written {@code
     * blocked}, as Maven 3.9 blocks it, and is a row; every other one {@code optional}, as Maven
     * falls through a repository that answers nothing.
     */
    static List<RepositorySpec> mapRepositories(List<Repository> repositories, ImportReport.Builder report) {
        Map<String, RepositorySpec> deduped = new LinkedHashMap<>();
        for (Repository repo : repositories) {
            String id = repo.getId();
            String url = repo.getUrl();
            if (url == null || url.isBlank()) {
                report.warning("repository " + id + ": no <url>; skipped");
                continue;
            }
            if (RepoModelResolver.isCentral(url)) continue;
            String name = (id == null || id.isBlank()) ? "repo" + (deduped.size() + 1) : id;
            if (name.equals(RepositorySpec.CENTRAL)) {
                name = CENTRAL_MIRROR;
                report.warning("repository central at " + SafeUri.forMessage(url.trim())
                        + " is not Maven Central; written as " + CENTRAL_MIRROR
                        + ". A machine-wide mirror belongs in ~/.jk/config.toml");
            }
            URI uri = RepositoryUrls.read(name, url, report);
            if (uri == null) continue;
            RepositorySpec spec = RepoModelResolver.spec(repo, name, uri);
            if (!spec.releases() && !spec.snapshots()) continue;
            if (spec.blocked()) {
                report.warning("repository " + name + " at "
                        + SafeUri.forMessage(spec.url().toString())
                        + " is plain http; written blocked = true." + " Use allow-insecure = true to query it");
            }
            deduped.put(name, spec);
        }
        return new ArrayList<>(deduped.values());
    }

    /**
     * {@code declared} followed by the repositories of the active {@code settings.xml} profiles the
     * POM does not itself name; Central stays implicit. A profile repository a project uses without
     * writing it into the POM is what the manifest's {@code [java.repositories]} has to carry for the
     * lock to reach it.
     */
    static List<RepositorySpec> withSettingsRepositories(List<RepositorySpec> declared, MavenSettings settings) {
        Map<String, RepositorySpec> byName = new LinkedHashMap<>();
        for (RepositorySpec spec : declared) byName.putIfAbsent(spec.name(), spec);
        for (RepositorySpec spec : settings.profileRepositories()) {
            if (spec.name().equals(RepositorySpec.CENTRAL)
                    || RepoModelResolver.isCentral(spec.url().toString())) continue;
            byName.putIfAbsent(spec.name(), spec);
        }
        return new ArrayList<>(byName.values());
    }

    // --- unsupported-section warnings ---------------------------------------

    private static void warnUnsupportedSections(
            EffectiveModel em,
            ImportReport.Builder report,
            boolean isWorkspaceRoot,
            @Nullable InheritedRows inherited) {
        if (!isWorkspaceRoot && inherited == null && !em.model().getModules().isEmpty()) {
            report.warning(
                    "<modules> ignored in single-POM mode; run jk import pom.xml from the root for a" + " workspace");
        }
        BuildExtensions.report(em, report, inherited, isWorkspaceRoot);
    }
}
