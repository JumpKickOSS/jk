// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import cc.jumpkick.host.Platform;
import java.util.List;
import java.util.Map;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * The components of a {@link BuildBlock}, mutable for the length of one {@link #with}: the one
 * spelling of the copy every {@code BuildBlock.with*} shares, so a new component is added here and in
 * the record once.
 */
final class BuildFields {

    /** {@code b} with {@code change} applied to a mutable copy of its components. */
    static BuildBlock with(BuildBlock b, Consumer<BuildFields> change) {
        BuildFields f = new BuildFields(b);
        change.accept(f);
        return f.build();
    }

    List<String> orderAfter;
    List<String> testPluginJars;
    boolean lint;
    DebugInfo debug;
    List<BuildBlock.KotlinPluginDecl> kotlinPlugins;
    List<String> kspOptions;

    @Nullable
    String kspVersion;

    JavacConfig javac;
    KotlincConfig kotlinc;
    List<String> extraSrc;
    List<String> generatedSrc;
    List<String> testExtraSrc;

    @Nullable
    String fixtures;

    @Nullable
    Integer testWorkers;

    List<String> testSerialTags;
    List<String> testExcludeClasses, testExcludeSrc, testExcludeDependencies;
    Map<String, DeclaredSuite> testSuites;
    boolean testAssertions;
    boolean testFailureSnapshot;
    boolean testCoverage;
    boolean testNetworkAllowed;
    TestFailureMode testFailures;
    long testFastMethodBudgetMs;
    long testIdleTimeoutMs;
    TestCache testCache;
    PlatformPolicy platformPolicy;
    UnmappedPolicy unmappedPolicy;
    PomRepositoriesPolicy pomRepositories;
    List<Platform> lockPlatforms;
    List<EnvDecl> testEnv;
    List<String> testTools;
    TestJvm testJvm;
    List<Sidecar> devSidecars;

    @Nullable
    DevReady devReady;

    @Nullable
    String runLog;

    List<BuildBlock.AuditIgnore> auditIgnores;
    EnvConfig env;

    BuildBlock.@Nullable BuildInfo buildInfo;
    BuildBlock.Dokka dokka;
    List<ReleaseSources> multiRelease;

    BuildBlock.@Nullable War war;

    @Nullable
    NodeTable node;

    BuildBlock.Resources resources;

    @Nullable
    NullnessConfig nullness;

    @Nullable
    Jlink jlink;

    boolean moduleServices;
    boolean cacheHeavyOutputs;
    BuildBlock.TestScan testScan;
    List<String> jarExclude;
    String testJdk;
    BuildBlock.SourceGlobs sourceGlobs;

    private BuildFields(BuildBlock b) {
        orderAfter = b.orderAfter();
        testPluginJars = b.testPluginJars();
        lint = b.lint();
        debug = b.debug();
        kotlinPlugins = b.kotlinPlugins();
        kspOptions = b.kspOptions();
        kspVersion = b.kspVersion();
        javac = b.javac();
        kotlinc = b.kotlinc();
        extraSrc = b.extraSrc();
        generatedSrc = b.generatedSrc();
        testExtraSrc = b.testExtraSrc();
        fixtures = b.fixtures();
        testWorkers = b.testWorkers();
        testSerialTags = b.testSerialTags();
        testExcludeClasses = b.testExcludeClasses();
        testExcludeSrc = b.testExcludeSrc();
        testExcludeDependencies = b.testExcludeDependencies();
        testSuites = b.testSuites();
        testAssertions = b.testAssertions();
        testFailureSnapshot = b.testFailureSnapshot();
        testCoverage = b.testCoverage();
        testNetworkAllowed = b.testNetworkAllowed();
        testFailures = b.testFailures();
        testFastMethodBudgetMs = b.testFastMethodBudgetMs();
        testIdleTimeoutMs = b.testIdleTimeoutMs();
        testCache = b.testCache();
        platformPolicy = b.platformPolicy();
        unmappedPolicy = b.unmappedPolicy();
        pomRepositories = b.pomRepositories();
        lockPlatforms = b.lockPlatforms();
        testEnv = b.testEnv();
        testTools = b.testTools();
        testJvm = b.testJvm();
        devSidecars = b.devSidecars();
        devReady = b.devReady();
        runLog = b.runLog();
        auditIgnores = b.auditIgnores();
        env = b.env();
        buildInfo = b.buildInfo();
        dokka = b.dokka();
        multiRelease = b.multiRelease();
        war = b.war();
        node = b.node();
        resources = b.resources();
        nullness = b.nullness();
        jlink = b.jlink();
        moduleServices = b.moduleServices();
        cacheHeavyOutputs = b.cacheHeavyOutputs();
        testScan = b.testScan();
        jarExclude = b.jarExclude();
        sourceGlobs = b.sourceGlobs();
        testJdk = b.testJdk();
    }

    BuildBlock build() {
        return new BuildBlock(
                orderAfter,
                testPluginJars,
                lint,
                debug,
                kotlinPlugins,
                kspOptions,
                kspVersion,
                javac,
                kotlinc,
                extraSrc,
                generatedSrc,
                testExtraSrc,
                fixtures,
                testWorkers,
                testSerialTags,
                testExcludeClasses,
                testExcludeSrc,
                testExcludeDependencies,
                testSuites,
                testAssertions,
                testFailureSnapshot,
                testCoverage,
                testNetworkAllowed,
                testFailures,
                testFastMethodBudgetMs,
                testIdleTimeoutMs,
                testCache,
                platformPolicy,
                unmappedPolicy,
                pomRepositories,
                lockPlatforms,
                testEnv,
                testTools,
                testJvm,
                devSidecars,
                devReady,
                runLog,
                auditIgnores,
                env,
                buildInfo,
                dokka,
                multiRelease,
                war,
                node,
                resources,
                nullness,
                jlink,
                moduleServices,
                cacheHeavyOutputs,
                testScan,
                jarExclude,
                sourceGlobs,
                testJdk);
    }
}
