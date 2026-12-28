// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.EnvValues;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The account of every {@code <configuration>} element of the plugins jk maps ({@link
 * PluginFacts#MAPPED_PLUGINS}). An element is read by the plugin's mapping, or known to change
 * nothing jk builds, or it is a row that names it: what this table does not know is never dropped in
 * silence. A mapping that learns an element adds its name here.
 *
 * <p>The table is one line for each plugin, its elements after the colon. {@code a/b} is an element
 * within another, whose other children are looked at in turn; {@code a=v} is an element of which only
 * the value {@code v} changes nothing, a path as the module's own directory has it; {@code *} for a
 * name is any child, and alone it is a plugin whose own row says that nothing of it is
 * imported; an element ending in {@code $} has a mapping that says itself which placeholders it could
 * not fill.
 */
final class PluginElements {

    /** Elements that change nothing jk builds, whatever plugin has them, and the manifest every archiver shares. */
    private static final String EVERYWHERE = """
            verbose quiet outputTimestamp attach
            encoding=UTF-8 inputEncoding=UTF-8 outputEncoding=UTF-8 sourceEncoding=UTF-8
            archive/compress archive/forced archive/index=false archive/addMavenDescriptor
            archive/manifestEntries archive/manifest/mainClass archive/manifest/addDefaultEntries
            archive/manifest/addClasspath=false archive/manifest/addExtensions=false
            archive/manifest/addDefaultImplementationEntries=false
            archive/manifest/addDefaultSpecificationEntries=false
            archive/manifest/addBuildEnvironmentEntries=false
            """;

    private static final String TESTS = """
             groups excludedGroups includes excludes includesFile$ excludesFile$ test suiteXmlFiles
            additionalClasspathElements argLine$
            systemPropertyVariables$ systemProperties$ forkCount reuseForks testFailureIgnore skip skipTests properties
            trimStackTrace useFile printSummary redirectTestOutputToFile reportFormat reportsDirectory reportNameSuffix
            disableXmlReport useSystemClassLoader useManifestOnlyJar useModulePath tempDir childDelegation runOrder
            consoleOutputReporter statelessTestsetReporter statelessTestsetInfoReporter enableAssertions=true
            failIfNoTests=false failIfNoSpecifiedTests junitArtifactName testNGArtifactName threadCount
            perCoreThreadCount threadCountSuites threadCountClasses threadCountMethods parallel=none forkMode=once
            forkedProcessTimeoutInSeconds forkedProcessExitTimeoutInSeconds enableProcessChecker debugForkedProcess
            promoteUserPropertiesToSystemProperties rerunFailingTestsCount=0 skipAfterFailureCount=0
            testClassesDirectory""";

    private static final Map<String, Set<String>> READ =
            Map.copyOf(parse("""
            maven-compiler-plugin: release source target testRelease testSource testTarget compilerArgs compilerArgument
            compilerArguments parameters enablePreview failOnWarning proc annotationProcessorPaths
            includes excludes testIncludes testExcludes skip skipMain multiReleaseOutput compileSourceRoots
            jdkToolchain outputDirectory fork meminitial maxmem compilerId=javac showWarnings showDeprecation
            showCompilationChanges useIncrementalCompilation staleMillis debug optimize forceJavacCompilerUse
            forceLegacyJavacApi createMissingPackageInfoClass annotationProcessorPathsUseDepMgmt
            generatedSourcesDirectory generatedTestSourcesDirectory compilerVersion debugFileName failOnError=true
            debuglevel=lines,vars,source compilerReuseStrategy useModulePath useModuleVersion
            kafka-schema-registry-maven-plugin: schemaRegistryUrls userInfoConfig$ outputDirectory subjectPatterns
            versions schemaExtension
            jsonschema2pojo-maven-plugin: sourceDirectory sourcePaths outputDirectory generateBuilders
            useJakartaValidation serializable useOptionalForGetters useLongIntegers useBigDecimals useTitleAsClassname
            includeAdditionalProperties targetPackage sourceType annotationStyle dateTimeType dateType timeType
            outputEncoding targetVersion addCompileSourceRoot
            scs-multiapi-maven-plugin: specFiles
            zenwave-sdk-maven-plugin: inputSpec generatorName configOptions/modelPackage addCompileSourceRoot
            spotless-maven-plugin: java/palantirJavaFormat java/googleJavaFormat/style
            kotlin/ktfmt/style upToDateChecking
            fmt-maven-plugin: style
            frontend-maven-plugin: workingDirectory installDirectory skip testFailureIgnore nodeVersion npmVersion
            yarnVersion pnpmVersion bunVersion corepackVersion arguments environmentVariables nodeDownloadRoot
            downloadRoot npmDownloadRoot yarnDownloadRoot pnpmDownloadRoot bunDownloadRoot corepackDownloadRoot
            npmRegistryURL serverId npmInheritsProxyConfigFromMaven yarnInheritsProxyConfigFromMaven
            bowerInheritsProxyConfigFromMaven triggerfiles srcdir outputdir
            os-maven-plugin: *
            maven-toolchains-plugin: toolchains/jdk/version toolchains/jdk/vendor
            maven-resources-plugin: useDefaultDelimiters delimiters resources outputDirectory propertiesEncoding
            addDefaultExcludes includeEmptyDirs overwrite
            build-helper-maven-plugin: sources resources
            openapi-generator-maven-plugin: inputSpec generatorName output apiPackage modelPackage invokerPackage
            packageName configOptions additionalProperties library modelNamePrefix modelNameSuffix importMappings
            typeMappings
            protobuf-maven-plugin: protocArtifact protoSourceRoot outputDirectory pluginId pluginArtifact
            pluginParameter excludes protocVersion protoc sourceDirectories binaryMavenPlugins
            protoTestSourceRoot attachDescriptorSet=false clearOutputDirectory checkStaleness
            useArgumentFile
            localizer-maven-plugin: fileMask outputEncoding keyPattern strictTypes accessModifierAnnotations
            outputDirectory
            antlr4-maven-plugin: sourceDirectory libDirectory outputDirectory listener visitor inputEncoding
            treatWarningsAsErrors options arguments includes excludes generateTestSources
            avro-maven-plugin: sourceDirectory outputDirectory stringType fieldVisibility createSetters
            createOptionalGetters enableDecimalLogicalType includes excludes testSourceDirectory testOutputDirectory
            jaxb2-maven-plugin: sources xjbSources outputDirectory packageName encoding extension
            noPackageLevelAnnotations arguments clearOutputDir addGeneratedAnnotation=false
            laxSchemaValidation=false
            maven-jaxb2-plugin: @jvnet
            jaxb-maven-plugin: @jvnet
            jooq-codegen-maven: generator/name generator/database/name generator/database/inputSchema
            generator/database/includes generator/database/excludes generator/database/properties
            generator/generate/records generator/generate/pojos generator/generate/daos
            generator/generate/fluentSetters generator/target jdbc/url jdbc/user jdbc/password$ jdbc/driver logging
            hibernate-enhance-maven-plugin: enableLazyInitialization enableDirtyTracking enableAssociationManagement
            enableExtendedEnhancement failOnError classesDirectory
            javafx-maven-plugin: options mainClass jlinkImageName launcher jlinkZipName stripDebug compress
            noHeaderFiles noManPages bindServices jlinkVerbose jlinkExecutable ignoreSigningInformation
            maven-checkstyle-plugin: skip configLocation$ suppressionsLocation$ headerLocation$ propertyExpansion$
            sourceDirectories includeTestSourceDirectory violationSeverity failsOnError failOnViolation includes
            excludes consoleOutput logViolationsToConsole linkXRef cacheFile outputFile outputFileFormat
            suppressionsFileExpression maxAllowedViolations=0 useFile
            maven-pmd-plugin: rulesets$ includeTests excludeFromFailureFile$ excludeRoots$ excludes failurePriority
            failOnViolation printFailingErrors linkXRef targetJdk analysisCache typeResolution format skip
            maxAllowedViolations=0 minimumTokens
            spotbugs-maven-plugin: effort threshold maxRank omitVisitors visitors includeTests plugins
            excludeFilterFile$ excludeFilterFiles$ failOnError skip xmlOutput spotbugsXmlOutput
            spotbugsXmlOutputDirectory xmlOutputDirectory htmlOutput sarifOutput outputDirectory fork maxHeap timeout
            debug trace
            flyway-maven-plugin: *
            liquibase-maven-plugin: *
            wire-maven-plugin: protoSourceDirectory generatedSourceDirectory includes excludes
            graphqlcodegen-maven-plugin: *
            graphql-codegen-maven-plugin: *
            maven-jar-plugin: excludes forceCreation skipIfEmpty addDefaultExcludes
            maven-source-plugin: forceCreation includes excludes includePom skipSource useDefaultExcludes useDefaultManifestFile
            maven-javadoc-plugin: failOnError failOnWarnings=false doclint additionalDependencies source release
            detectLinks detectOfflineLinks charset docencoding nohelp notimestamp
            detectJavaApiLink applyJavadocSecurityFix maxmemory minmemory linksource
            kotlin-maven-plugin: args compilerPlugins pluginOptions apiVersion languageVersion javaParameters
            moduleName jvmTarget nowarn sourceDirs/*=src/main/java sourceDirs/*=src/main/kotlin
            sourceDirs/*=src/test/java sourceDirs/*=src/test/kotlin
            gmavenplus-plugin: targetBytecode invokeDynamic stacktrace debug skipTests=false
            sources/*/directory=src/main/groovy sources/*/includes/*=**/*.groovy
            testSources/*/directory=src/test/groovy testSources/*/includes/*=**/*.groovy
            scala-maven-plugin: @scala
            maven-scala-plugin: @scala
            maven-surefire-plugin: classpathDependencyExcludes environmentVariables$ jdkToolchain
            workingDirectory""" + TESTS + """

            maven-failsafe-plugin: classesDirectory summaryFile skipITs=false""" + TESTS + """

            jacoco-maven-plugin: *
            maven-shade-plugin: relocations filters transformers minimizeJar artifactSet shadedArtifactAttached
            shadedClassifierName createDependencyReducedPom dependencyReducedPomLocation
            keepDependenciesWithProvidedScope promoteTransitiveDependencies createSourcesJar shadeSourcesContent
            useBaseVersion generateUniqueDependencyReducedPom outputDirectory
            maven-assembly-plugin: descriptorRefs descriptors descriptor appendAssemblyId tarLongFileMode
            outputDirectory
            spring-boot-maven-plugin: excludes image skip mainClass additionalProperties excludeInfoProperties
            excludeDevtools=true addResources outputDirectory classesDirectory
            git-commit-id-maven-plugin: @git
            git-commit-id-plugin: @git
            dokka-maven-plugin: outputDir
            helidon-services-plugin: mode
            quarkus-maven-plugin: extensions
            native-maven-plugin: mainClass imageName buildArgs fallback=false useArgFile
            metadataRepository/enabled=true outputDirectory classesDirectory
            jib-maven-plugin: from/image to/image container/mainClass
            docker-maven-plugin: from baseImage to/image imageName name images/image/name
            maven-war-plugin: warName warSourceDirectory failOnMissingWebXml recompressZippedFiles
            includeEmptyDirectories useJvmChmod workDirectory webappDirectory cacheFile outputDirectory
            archiveClasses=false attachClasses=false filteringDeploymentDescriptors=false
            """, Map.of("@jvnet", """
            schemaDirectory generateDirectory generatePackage bindingDirectory plugins extension encoding args
            removeOldOutput forceRegenerate schemaLanguage=XMLSCHEMA
            """, "@scala", """
            scalaVersion scalaCompatVersion recompileMode charset checkMultipleScalaVersions
            failOnMultipleScalaVersions jvmArgs displayCmd sourceDir=src/main/scala
            testSourceDir=src/test/scala notifyCompilation sendJavaToScalac useZincServer
            """, "@git", """
            format dateFormat generateGitPropertiesFilename generateGitPropertiesFile failOnNoGitDirectory
            failOnUnableToExtractRepoInfo dotGitDirectory prefix=git useNativeGit offline skipPoms
            runOnlyOnce injectAllReactorProjects
            """)));

    /** Plugins whose mapping calls {@link #report} itself, once it knows that the module has what they work on. */
    private static final Set<String> REPORTED_WHERE_MAPPED =
            Set.of("openapi-generator-maven-plugin", ProtobufPlugin.ARTIFACT);

    /** The plugins a lifecycle binds whether or not the POM lists them: a managed configuration is the run's. */
    private static final Set<String> LIFECYCLE = Set.of(
            "maven-compiler-plugin",
            "maven-surefire-plugin",
            "maven-resources-plugin",
            "maven-jar-plugin",
            "maven-war-plugin");

    /** The packagings that run a packaging plugin; a parent's declaration reaches modules of every other. */
    private static final Map<String, Set<String>> PACKAGED = Map.of(
            "maven-jar-plugin", Set.of("jar", "maven-plugin", "ejb"),
            "maven-war-plugin", Set.of("war"));

    private PluginElements() {}

    private static Map<String, Set<String>> parse(String table, Map<String, String> shared) {
        Map<String, Set<String>> out = new HashMap<>();
        Set<String> current = new LinkedHashSet<>();
        for (String token : table.trim().split("\\s+")) {
            if (token.endsWith(":")) {
                current = new LinkedHashSet<>(Arrays.asList(EVERYWHERE.trim().split("\\s+")));
                out.put(token.substring(0, token.length() - 1), current);
            } else if (token.startsWith("@")) {
                current.addAll(
                        Arrays.asList(shared.getOrDefault(token, "").trim().split("\\s+")));
            } else {
                current.add(token);
            }
        }
        return out;
    }

    /** The plugins the table has a line for. */
    static Set<String> plugins() {
        return READ.keySet();
    }

    /**
     * A row for each mapped plugin that runs in the module with elements nothing here read. {@code
     * libDir} says that the jar's {@code Class-Path} became {@code lib-dir}.
     */
    static void report(EffectiveModel em, boolean libDir, ImportReport.Builder report) {
        Model model = em.model();
        Path dir = model.getProjectDirectory() == null
                ? null
                : model.getProjectDirectory().toPath();
        for (String artifact : PluginFacts.MAPPED_PLUGINS.stream().sorted().toList()) {
            if (REPORTED_WHERE_MAPPED.contains(artifact)) continue;
            if (PACKAGED.containsKey(artifact) && !PACKAGED.get(artifact).contains(model.getPackaging())) continue;
            Optional<Plugin> plugin = LIFECYCLE.contains(artifact)
                    ? PluginFacts.lifecycleBoundPlugin(model, artifact)
                    : PluginFacts.plugin(model, artifact);
            if (plugin.isEmpty()
                    || PluginFacts.boundOnlyInProfile(em, plugin.get()).isPresent()) continue;
            List<Xpp3Dom> configs = configurations(plugin.get());
            if (artifact.equals("spring-boot-maven-plugin") && configs.stream().anyMatch(PluginElements::skipped))
                continue;
            report(artifact, configs, libDir ? Set.of("archive/manifest") : Set.of(), dir, report);
        }
        sourceEncoding(model, report);
        finalName(model, report);
    }

    /** {@code project.build.sourceEncoding}, which the compiler reads when its own configuration names no encoding. */
    private static void sourceEncoding(Model model, ImportReport.Builder report) {
        String encoding = PluginFacts.usable(model.getProperties().getProperty("project.build.sourceEncoding"));
        if (encoding == null || encoding.equalsIgnoreCase("UTF-8")) return;
        report.warning("project.build.sourceEncoding " + encoding
                + ": not imported; JumpKick reads sources as UTF-8, so convert the files that are not");
    }

    /** {@code <build><finalName>}: a war's is its name ({@link PackagingPlugins#mapWar}), and jk names a jar itself. */
    private static void finalName(Model model, ImportReport.Builder report) {
        String name = model.getBuild() == null
                ? null
                : PluginFacts.usable(model.getBuild().getFinalName());
        String version = model.getVersion() == null && model.getParent() != null
                ? model.getParent().getVersion()
                : model.getVersion();
        String own = model.getArtifactId() + "-" + version;
        if (name == null || name.equals(own) || !"jar".equals(model.getPackaging())) return;
        report.warning("<build><finalName> " + name
                + ": not imported; JumpKick names the jar after the module and its version");
    }

    /** The plugin's configuration and those of the executions a build runs. */
    private static List<Xpp3Dom> configurations(Plugin plugin) {
        List<Xpp3Dom> out = new ArrayList<>();
        if (plugin.getConfiguration() instanceof Xpp3Dom dom) out.add(dom);
        for (PluginExecution execution : plugin.getExecutions()) {
            if (CompilerRuns.runs(execution) && execution.getConfiguration() instanceof Xpp3Dom dom) out.add(dom);
        }
        return out;
    }

    private static boolean skipped(Xpp3Dom config) {
        return EnvValues.parseBool(PluginFacts.child(config, "skip")).orElse(false);
    }

    /** One row naming the elements of {@code configs} that {@code artifact}'s mapping does not read. */
    static void report(String artifact, List<Xpp3Dom> configs, ImportReport.Builder report) {
        report(artifact, configs, Set.of(), null, report);
    }

    private static void report(
            String artifact, List<Xpp3Dom> configs, Set<String> also, @Nullable Path dir, ImportReport.Builder report) {
        Set<String> read = new LinkedHashSet<>(READ.getOrDefault(artifact, Set.of()));
        read.addAll(also);
        if (read.contains("*")) return;
        Set<String> unread = new LinkedHashSet<>();
        Set<String> open = new LinkedHashSet<>();
        for (Xpp3Dom config : configs) account(config, "", "", read, dir, unread, open);
        if (!unread.isEmpty())
            report.warning(artifact + " " + String.join(", ", unread) + ": not imported; the import does not read "
                    + (unread.size() == 1 ? "it" : "them") + ", so see what the build needs of "
                    + (unread.size() == 1 ? "it" : "them"));
        if (!open.isEmpty())
            report.warning(artifact + " " + String.join(", ", open)
                    + ": holds a Maven placeholder no POM gives a value; not imported");
    }

    /** {@code known} is {@code within} as the table spells it, a list's items under {@code *}. */
    private static void account(
            Xpp3Dom node,
            String within,
            String known,
            Set<String> read,
            @Nullable Path dir,
            Set<String> unread,
            Set<String> open) {
        for (Xpp3Dom child : node.getChildren()) {
            String path = within + child.getName();
            String name = known + child.getName();
            if (!listed(read, name) && listed(read, known + "*")) name = known + "*";
            if (read.contains(name + "$")) continue;
            if (read.contains(name)) {
                placeholders(child, path, open);
                continue;
            }
            if (child.getChildCount() > 0) {
                String prefix = name + "/";
                if (read.stream().anyMatch(e -> e.startsWith(prefix)))
                    account(child, path + "/", prefix, read, dir, unread, open);
                else unread.add(shown(path));
                continue;
            }
            String value = PluginFacts.text(child);
            if (value == null || value.isBlank()) continue;
            String as = name + "=" + SourceTreePlugins.moduleRelative(value.trim(), dir);
            if (read.stream().anyMatch(as::equalsIgnoreCase)) continue;
            boolean off = !EnvValues.parseBool(value).orElse(true);
            if (off && child.getName().startsWith("skip")) continue;
            unread.add(shown(path));
        }
    }

    /** Whether the table has {@code name}, whole, for one value, or for something in it. */
    private static boolean listed(Set<String> read, String name) {
        return read.stream()
                .anyMatch(e -> e.startsWith(name)
                        && (e.length() == name.length() || "/=$".indexOf(e.charAt(name.length())) >= 0));
    }

    /** Each element at or under {@code node} whose value the effective model could not fill, which a mapping reads as none. */
    private static void placeholders(Xpp3Dom node, String path, Set<String> open) {
        String value = PluginFacts.text(node);
        if (value != null && value.contains("${")) open.add(shown(path));
        for (Xpp3Dom child : node.getChildren()) placeholders(child, path + "/" + child.getName(), open);
    }

    private static String shown(String path) {
        return "<" + path.replace("/", "><") + ">";
    }
}
