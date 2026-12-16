// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.compile.CompileRequest;
import cc.jumpkick.compile.CompileResult;
import cc.jumpkick.compile.JarPackager;
import cc.jumpkick.compile.JavacRunner;
import cc.jumpkick.compile.KotlincRequest;
import cc.jumpkick.compile.WorkerCompileDriver;
import cc.jumpkick.config.WorkspaceResolve;
import cc.jumpkick.engine.plugin.JvmOptions;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginModule;
import cc.jumpkick.publish.PublishablePom;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LockOrchestrator;
import cc.jumpkick.runtime.base.CompileSupport;
import cc.jumpkick.runtime.base.CompileToolchain;
import cc.jumpkick.runtime.base.KotlinPluginSetup;
import cc.jumpkick.task.KeyOwner;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * Builds a {@code jk.toml} project on disk into a jar + POM headlessly — composing the standalone
 * build primitives (resolve → classpath → kotlinc → javac → merge → jar → POM) without the CLI
 * plan/console machinery. The jk-project engine of source dependencies, invoked via {@link
 * SourceProjectBuilder} (which dispatches jk vs Gradle vs Maven targets) for both git and path deps.
 *
 * <p>Scope: Java + Kotlin sources, layout-aware (jk's flat {@code SIMPLE} layout and Maven-style
 * {@code TRADITIONAL}), plus the project's own (Maven) dependencies. Test execution, native image,
 * and signing are out — a source dependency only needs its main artifact + POM. The published
 * coordinate and version are supplied by the caller; the rendered POM is stamped to match.
 */
public final class LocalProjectBuilder {

    private LocalProjectBuilder() {}

    /**
     * The built artifact: its coordinate/version plus the on-disk jar path and POM text. The jar is
     * referenced by path (not bytes) so consumers copy/hash it streaming — a large jar never has to
     * fit in the heap.
     */
    record Built(
            @Nullable String group,
            @Nullable String artifact,
            @Nullable String version,
            Path jar,
            String pomXml) {
        String coordinate() {
            return group + ":" + artifact + ":" + version;
        }
    }

    /**
     * Build {@code project} (rooted at {@code projectDir}) into the jar + POM for coordinate {@code
     * group:artifact:version}. Resolves the project's own dependencies through {@code repos} (no
     * network when it declares none) and compiles with {@code javaHome}. The jar is written to {@link
     * BuildLayout#mainJar()} so callers can reuse it on disk.
     */
    @KeyOwner(
            step = {},
            unpaired = "a headless build of a project outside any plan: nothing forecasts it")
    static Built build(
            Path projectDir,
            JkBuild project,
            String group,
            String artifact,
            String version,
            Path javaHome,
            Cas cas,
            RepoGroup repos,
            String jkVersion)
            throws IOException, InterruptedException {

        // 1. Resolve the project's own dependencies and the compile classpath.
        Lockfile lock = new LockOrchestrator(repos)
                .withProjectDir(projectDir)
                .withJvmEnvironment(PluginContributions.jvmEnvironment(project, projectDir))
                .withPlatformPolicy(project.build().platformPolicy())
                .withUnmappedPolicy(project.build().unmappedPolicy())
                .withPomRepositories(project.build().pomRepositories())
                .withLockPlatforms(project.build().lockPlatforms())
                .lock(project, jkVersion);
        List<Path> classpath = new ArrayList<>(new ClasspathResolver(cas)
                .classpathFor(lock, ClasspathResolver.COMPILE_MAIN, false, project, projectDir));

        BuildLayout layout = BuildLayout.of(projectDir, project);
        Path classes = layout.classesDir();
        Files.createDirectories(classes);

        boolean simple = CompileSupport.isSimpleLayout(project.project(), projectDir);
        Languages langs = CompileSupport.resolveLanguages(project.project(), projectDir);
        Path javaRoot = simple ? projectDir.resolve("src") : projectDir.resolve("src/main/java");

        // 2a. Kotlin first — a mixed module's Kotlin reads Java *declarations*
        //     from source; the Kotlin compiler never emits Java bytecode.
        List<Path> javacCp = new ArrayList<>(classpath);
        if (langs.kotlin()) {
            List<Path> ktSources = PlannerCompile.mainKotlinSources(project, projectDir, simple);
            if (!ktSources.isEmpty()) {
                Path ktOut = layout.kotlinClassesDir();
                Files.createDirectories(ktOut);
                KotlinPluginSetup.Prepared kt =
                        KotlinPluginSetup.prepare(repos, cas, CompileToolchain.kotlinVersionFor(lock, project));
                List<Path> ktCp = new ArrayList<>(classpath);
                ktCp.add(kt.stdlib()); // -no-stdlib: pair the version-matched stdlib
                List<String> ktArgs = new ArrayList<>();
                ktArgs.add("-no-stdlib");
                if (langs.java() && Files.isDirectory(javaRoot)) {
                    ktArgs.add("-Xjava-source-roots=" + javaRoot.toAbsolutePath());
                }
                KotlincRequest req = KotlincRequest.builder()
                        .sources(ktSources)
                        .classpath(ktCp)
                        .outputDir(ktOut)
                        .jvmTarget(CompileSupport.kotlinJvmTarget(
                                project.project().javaRelease(), JvmOptions.hostFeature(javaHome)))
                        .workerClasspath(kt.workerClasspath())
                        .javaHome(javaHome)
                        .workingDir(layout.buildDir().resolve("kotlin-work"))
                        .extraArgs(ktArgs)
                        .build();
                CompileResult r = WorkerCompileDriver.compile(req, WorkerEnv.strict());
                if (!r.success()) {
                    throw new IOException("kotlin build failed for " + group + ":" + artifact + ": " + r.output());
                }
                javacCp.add(ktOut); // javac resolves Kotlin declarations from output
            }
        }

        // 2b. Java.
        if (langs.java()) {
            List<Path> sources = CompileSupport.collectJavaSources(javaRoot);
            if (!sources.isEmpty()) {
                CompileRequest request = CompileRequest.builder()
                        .sources(sources)
                        .classpath(javacCp)
                        .outputDir(classes)
                        .release(project.project().javaRelease())
                        .extraOptions(List.of())
                        .javaHome(javaHome)
                        .build();
                CompileResult result = new JavacRunner().compile(request);
                if (!result.success()) {
                    String msgs = result.diagnostics().stream()
                            .map(CompileResult.Diagnostic::render)
                            .collect(Collectors.joining("; "));
                    throw new IOException("java build failed for " + group + ":" + artifact + ": " + msgs);
                }
            }
        }

        // 2c. Merge Kotlin output into the assembled classes dir, then resources.
        copyTree(layout.kotlinClassesDir(), classes);
        copyTree(simple ? projectDir.resolve("resources") : projectDir.resolve("src/main/resources"), classes);

        // 3. Package the jar (epoch 0 → deterministic; identity isn't lock-pinned).
        Path jarOut = layout.mainJar();
        Files.createDirectories(jarOut.getParent());
        new JarPackager()
                .packageJar(new JarPackager.JarRequest(
                        classes, jarOut, PluginModule.mainClass(projectDir, project), 0L, Map.of()));

        // 4. Render the POM, stamped with the published coordinate + version.
        String pomXml = PublishablePom.render(
                        withCoordinate(project, group, artifact, version),
                        null,
                        WorkspaceResolve.siblingCoordinates(projectDir))
                .xml();

        return new Built(group, artifact, version, jarOut, pomXml);
    }

    /** A copy of {@code project} whose project coordinate/version are replaced. */
    private static JkBuild withCoordinate(JkBuild project, String group, String artifact, String version) {
        Project p = project.project();
        Project overridden = new Project(
                group,
                artifact,
                version,
                p.jdk(),
                p.java(),
                p.kotlin(),
                p.groovy(),
                p.scala(),
                p.sourcesMode(),
                p.javadocMode(),
                p.description(),
                p.m2integration(),
                p.installDestination(),
                p.layout(),
                Set.of(),
                p.jdkSpec(),
                p.nodeSpec());
        return JkBuild.builder(overridden)
                .dependencies(project.dependencies())
                .repositories(project.repositories())
                .profiles(project.profiles())
                .features(project.features())
                .workspace(project.workspace())
                .manifest(project.manifest())
                .application(project.applicationOpt().orElse(null))
                .nativeConfig(project.nativeConfigOpt().orElse(null))
                .build();
    }

    /** Copy a source tree into {@code dest}; no-op if absent. */
    private static void copyTree(Path src, Path dest) throws IOException {
        PathUtil.copyTree(src, dest);
    }
}
