// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.layout.InputTrees;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.layout.NodeShape;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;

/**
 * Pure source-set helpers shared by the build plan and the git-source builder, so embedders can
 * drive compilation inputs without depending on {@code :cli}.
 */
public final class CompileSupport {

    private CompileSupport() {}

    /** True if {@code projectDir} contains any Java, Kotlin, Groovy, or Scala source files. */
    public static boolean hasSources(Path projectDir) {
        return Files.isDirectory(projectDir.resolve("src/main/java"))
                || Files.isDirectory(projectDir.resolve("src/main/kotlin"))
                || Files.isDirectory(projectDir.resolve("src/main/groovy"))
                || Files.isDirectory(projectDir.resolve("src/main/scala"))
                || Languages.anySourceUnder(projectDir.resolve("src"), ".java")
                || Languages.anySourceUnder(projectDir.resolve("src"), ".kt")
                || Languages.anySourceUnder(projectDir.resolve("src"), ".groovy")
                || Languages.anySourceUnder(projectDir.resolve("src"), ".scala");
    }

    /**
     * A workspace root that carries no sources, or a dedicated node module: it compiles, tests and
     * packages nothing on the JVM itself.
     *
     * <p>One answer, because two planners ask it and a disagreement is a broken plan rather than a
     * wrong number. {@code coreBuilder} stops such a unit after its build logic, and {@code
     * appendDeclaredTails} must then not hang an assembly / native / sources tail off a {@code
     * package-jar} that is not there — the same reason it returns early for {@code jk compile}.
     */
    public static boolean coordinatorOnly(JkBuild project, Path projectDir) {
        return (project.isWorkspaceRoot() && !hasSources(projectDir))
                || NodeShape.isNodeModule(project.project(), projectDir);
    }

    /** All {@code .java} files under {@code root} (empty if it doesn't exist). */
    public static List<Path> collectJavaSources(Path root) throws IOException {
        return collectFilesWithExtension(root, ".java");
    }

    /**
     * {@code [java.build] extra-src} roots resolved against the module dir, extant dirs only — the
     * core per-variant source-dir mechanism (variant overlays append to {@code extra-src};
     * {@code VariantApply} folds them before this runs). Missing dirs are fine: a variant that
     * declares {@code src/demo/kotlin} doesn't force the dir to exist.
     */
    public static List<Path> extraSrcDirs(JkBuild project, Path projectDir) {
        List<Path> out = new ArrayList<>();
        for (String rel : project.build().extraSrc()) {
            Path dir = projectDir.resolve(rel);
            if (Files.isDirectory(dir)) out.add(dir);
        }
        return out;
    }

    /**
     * The {@code -jvm-target} kotlinc should use for a given Java release. Kotlin tops out at 21
     * today; targeting a newer JDK is fine because Java is bytecode-backward-compatible.
     */
    /** The newest {@code -jvm-target} the Kotlin compiler accepts. */
    public static final int KOTLIN_MAX_JVM_TARGET = 21;

    /**
     * The Kotlin {@code -jvm-target} for a project at {@code release}, where {@code 0} means the
     * manifest declares no level and the JDK the build runs on ({@code hostFeature}) is the level —
     * the same reading javac gives an absent {@code --release}.
     */
    public static int kotlinJvmTarget(int release, int hostFeature) {
        return Math.min(effectiveRelease(release, hostFeature), KOTLIN_MAX_JVM_TARGET);
    }

    /** {@code release} when the manifest declares one, else the build JDK's feature major. */
    public static int effectiveRelease(int release, int hostFeature) {
        return release > 0 ? release : hostFeature;
    }

    private static List<Path> collectFilesWithExtension(Path root, String extension) throws IOException {
        // Once per (root, extension) per request. The Groovy and Scala root sets deliberately
        // include the Java root — a stray.groovy under src/main/java must still compile —
        // and a plan runs the Java, Kotlin and Groovy collectors before it resolves which
        // languages the module actually uses. So src/main/java was walked four times per forecast
        // pass and src/test/java five, and the pass itself repeats across forecast, pricing, plan
        // assembly and the test lane.
        //
        // Request-scoped, so there is nothing to invalidate: a source tree is fixed for the length of
        // the build it was launched against, and a jk watch iteration is a new request with a new
        // scope.
        return InputTrees.of(root).withExtension(extension);
    }
}
