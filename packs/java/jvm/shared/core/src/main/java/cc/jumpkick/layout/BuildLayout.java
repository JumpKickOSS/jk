// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import cc.jumpkick.config.SnapshotQualifier;
import cc.jumpkick.config.WorkspaceLocator;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.OutputDirs;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginModule;
import java.io.IOException;
import java.nio.file.Path;
import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * Pure path layout for module build outputs: Maven's. Every module, standalone or a workspace
 * member, writes to its own {@code <module>/target/}: {@code classes/} and {@code test-classes/}
 * (resources copied in), {@code generated-sources/} and {@code generated-test-sources/}, the
 * jars at the target root, {@code surefire-reports/} and {@code failsafe-reports/}, and {@code
 * site/} for javadoc and coverage. Directories Maven does not define ({@code kotlin/}, {@code
 * groovy/}, {@code incremental/}, {@code plugin/}, …) are jk's own working state.
 *
 * <p>Kotlinc and javac use separate dirs ({@code kotlin/} vs {@code classes/}) so Kotlin's
 * incremental prune cannot drop javac output; classes are merged into {@code classes/} after
 * compile.
 */
public final class BuildLayout {

    /**
     * The one directory name jk writes build output under, and the one name every "is this a build
     * output tree?" test compares against. Ignore sets, {@code jk clean}, the preflight memo and
     * the workspace file server all have to agree with {@link #moduleTargetDir}; when they spelled
     * it themselves, agreement was a coincidence that a rename would have quietly ended — a
     * scanner still walking {@code target/} while the builder wrote somewhere else.
     *
     * <p>Not every {@code "target"} in the tree is this one: a CLI parameter named {@code target},
     * javac's {@code -target}, a BSP request field and the {@code ${target}} interpolation variable
     * are separate vocabularies and must not borrow it.
     */
    public static final String TARGET = OutputDirs.TARGET;

    private final Path workspaceRoot;
    private final Path moduleRoot;
    private final String artifact;
    private final String version;
    /** True when the project declares a {@code main} class (i.e. it is an application). */
    private final boolean hasMain;
    /** True when on-disk plugin authoring files mark this module as a worker. */
    private final boolean pluginWorker;
    /** {@code [java.native].name} when set — the on-disk binary basename, not the Maven artifact id. */
    private final @Nullable String nativeName;

    private BuildLayout(
            Path workspaceRoot,
            Path moduleRoot,
            String artifact,
            String version,
            boolean hasMain,
            boolean pluginWorker,
            @Nullable String nativeName) {
        this.workspaceRoot = Objects.requireNonNull(workspaceRoot, "workspaceRoot");
        this.moduleRoot = Objects.requireNonNull(moduleRoot, "moduleRoot");
        this.artifact = Objects.requireNonNull(artifact, "artifact");
        // Every manifest view names the jar the build writes: as declared in a release, else -SNAPSHOT.
        this.version = SnapshotQualifier.version(Objects.requireNonNull(version, "version"));
        this.hasMain = hasMain;
        this.pluginWorker = pluginWorker;
        this.nativeName = nativeName;
    }

    public static BuildLayout of(Path projectDir, JkBuild project) {
        Objects.requireNonNull(projectDir, "projectDir");
        Objects.requireNonNull(project, "project");
        Path workspaceRoot = projectDir;
        if (!project.isWorkspaceRoot()) {
            try {
                workspaceRoot = WorkspaceLocator.findRoot(projectDir).orElse(projectDir);
            } catch (IOException ignored) {
            }
        }
        return new BuildLayout(
                workspaceRoot,
                projectDir,
                project.project().name(),
                project.project().version(),
                hasMain(project),
                PluginModule.isWorker(projectDir),
                nativeName(project));
    }

    public static BuildLayout of(Path workspaceRoot, Path moduleRoot, JkBuild project) {
        Objects.requireNonNull(project, "project");
        return new BuildLayout(
                workspaceRoot,
                moduleRoot,
                project.project().name(),
                project.project().version(),
                hasMain(project),
                PluginModule.isWorker(moduleRoot),
                nativeName(project));
    }

    private static @Nullable String nativeName(JkBuild project) {
        return project.nativeConfigOpt().map(JkBuild.NativeConfig::name).orElse(null);
    }

    private static boolean hasMain(JkBuild project) {
        return project.mainClass() != null;
    }

    // ---- Roots --------------------------------------------------------

    public Path workspaceRoot() {
        return workspaceRoot;
    }

    public Path moduleRoot() {
        return moduleRoot;
    }

    public String artifact() {
        return artifact;
    }

    /** True when this project declares {@code main} — i.e. it is an application. */
    public boolean hasMain() {
        return hasMain;
    }

    // ---- Per-module output -------------------------------------------------

    /** Root of this module's output tree: {@code <module>/target/}. */
    public Path moduleTargetDir() {
        return moduleTargetDir(moduleRoot);
    }

    /** Where the module's plugin steps and commands keep their scratch: {@code <target>/plugin/}. */
    public Path pluginDir() {
        return moduleTargetDir().resolve("plugin");
    }

    /** {@code <module>/target/} — the one rule, for callers that hold only the module directory. */
    public static Path moduleTargetDir(Path moduleRoot) {
        return moduleRoot.toAbsolutePath().normalize().resolve(TARGET);
    }

    /** Root of all per-module build intermediates (same as {@link #moduleTargetDir()}). */
    public Path buildDir() {
        return moduleTargetDir();
    }

    /**
     * {@code target/classes/} — final assembled main classes, main resources copied in.
     *
     * <p>Both javac output and (after assembly) kotlinc output land here. This is the directory the
     * JAR packager reads from, so it contains all compiled classes regardless of which compiler
     * produced them. The Kotlin incremental compiler writes to {@link #kotlinClassesDir} first,
     * then jk merges the result here.
     */
    public Path classesDir() {
        return classesDir(moduleRoot);
    }

    /** {@link #classesDir()} of the module at {@code moduleRoot}. */
    public static Path classesDir(Path moduleRoot) {
        return moduleTargetDir(moduleRoot).resolve(CLASSES);
    }

    /** {@code target/test-classes/} — final assembled test classes, test resources copied in. */
    public Path testClassesDir() {
        return buildDir().resolve(TEST_CLASSES);
    }

    private static final String CLASSES = "classes";
    private static final String TEST_CLASSES = "test-classes";

    /**
     * {@code target/test-fixtures/classes/} — fixtures compile output. A directory, never a jar, so
     * it cannot leak into a POM.
     */
    public Path testFixturesClassesDir() {
        return moduleTargetDir().resolve("test-fixtures").resolve("classes");
    }

    /**
     * {@code target/jdt/classes/main/} — main class output for an external IDE language server
     * (Eclipse JDT-LS, used by VS Code's redhat.java). Kept separate from {@link #classesDir} so an
     * IDE's continuous autobuild never collides with jk's incremental compiler, which deletes and
     * re-hashes every {@code .class} under its own output dir.
     */
    public Path jdtClassesDir() {
        return moduleTargetDir().resolve("jdt").resolve("classes").resolve("main");
    }

    /** {@code target/jdt/classes/test/} — test class output for an external IDE language server. */
    public Path jdtTestClassesDir() {
        return moduleTargetDir().resolve("jdt").resolve("classes").resolve("test");
    }

    /**
     * {@code target/kotlin/main/} — kotlinc incremental workspace for main sources.
     *
     * <p>The Kotlin BTA incremental compiler owns this directory and prunes any {@code .class} file
     * it did not produce. It must never share a dir with javac's output. After kotlinc finishes, jk
     * merges the output into {@link #classesDir}.
     */
    public Path kotlinClassesDir() {
        return buildDir().resolve("kotlin").resolve("main");
    }

    /** {@code target/generated-sources/<processor>/} — annotation-processor output for main sources. */
    public Path generatedSourcesDir(String processor) {
        return generatedSourcesDir(processor, "main");
    }

    /**
     * Annotation-processor output for a source set, as Maven lays it out: {@code
     * target/generated-sources/<processor>/} for {@code main}, {@code
     * target/generated-test-sources/test-<processor>/} for {@code test}, and {@code
     * target/generated-sources/<processor>-<sourceSet>/} for jk's other sets (fixtures, guard,
     * multi-release). Each set has its own directory, so one set's generated files never clobber
     * another's.
     */
    public Path generatedSourcesDir(String processor, String sourceSet) {
        Objects.requireNonNull(processor, "processor");
        Objects.requireNonNull(sourceSet, "sourceSet");
        return switch (sourceSet) {
            case "main" -> buildDir().resolve("generated-sources").resolve(processor);
            case "test" -> buildDir().resolve("generated-test-sources").resolve("test-" + processor);
            default -> buildDir().resolve("generated-sources").resolve(processor + "-" + sourceSet);
        };
    }

    /** {@code target/site/} — generated documentation and report sites. */
    public Path siteDir() {
        return buildDir().resolve("site");
    }

    /** {@code target/jacoco.exec} — the JaCoCo agent's execution data. */
    public Path jacocoExec() {
        return buildDir().resolve("jacoco.exec");
    }

    /** {@code target/site/jacoco/} — the JaCoCo report: {@code index.html}, {@code jacoco.xml}. */
    public Path jacocoReportDir() {
        return siteDir().resolve("jacoco");
    }

    // Note: target/jk-results.md deliberately has no helper here. The real contract is
    // INVOCATION-root, not workspace-root — the engine writes it at the build request's dir
    // (JournalWriter.latestPath) and the CLI reads it at its own projectDir — and this class
    // only knows the workspace root, so a helper here would encode the wrong anchor.

    // ---- Final artifacts -------------------------------------------------------

    /** Root of all build output for this module (alias of {@link #moduleTargetDir}). */
    public Path targetDir() {
        return moduleTargetDir();
    }

    /**
     * Destination directory for deliverable artifacts (jars, binaries, OCI images): the module's
     * {@code target/}, as Maven's.
     */
    public Path artifactDir() {
        return targetDir();
    }

    /** {@code <artifactDir>/<artifact>-<version>.jar} — the main jar. */
    public Path mainJar() {
        return artifactDir().resolve(artifact + "-" + version + ".jar");
    }

    /** {@code <artifactDir>/<artifact>-jri/}: the {@code [java.jlink]} runtime image. */
    public Path jlinkImage() {
        return artifactDir().resolve(artifact + "-jri");
    }

    /**
     * On-disk GraalVM native executable. {@code [java.native].name} overrides the artifact id (the
     * binary may be {@code jk} while the module is {@code jk-cli}). Windows native-image writes
     * {@code .exe}; this path includes that suffix so cache store/restore and presence probes
     * look at the file that actually lands on disk.
     */
    public Path nativeBinary() {
        return artifactDir().resolve(nativeExecutableFileName(nativeName != null ? nativeName : artifact));
    }

    /**
     * On-disk native executable name for an {@code -o} basename. {@code jk} and {@code jk.exe}
     * are the same name; Windows gets {@code .exe}, other OS do not.
     */
    public static String nativeExecutableFileName(String base) {
        String name = JkBuild.NativeConfig.executableBasename(base);
        if (name == null || name.isEmpty()) return base;
        return Os.isWindows() ? name + ".exe" : name;
    }

    /** {@code <artifactDir>/<artifact>.oci.tar} — default Jib OCI tarball. */
    public Path ociImageTar() {
        return artifactDir().resolve(artifact + ".oci.tar");
    }
}
