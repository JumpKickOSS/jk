// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.UserConfigEditor;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.mvn.PomImporter;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * A Gradle build → jk manifests. A build with a {@code settings.gradle(.kts)} or a Gradle wrapper is read through
 * Gradle itself ({@link ModelSource}: the provisioned distribution evaluates the build in a fork
 * and writes its project model), so every project, configuration and registered task imports;
 * when Gradle cannot evaluate it nothing is imported. A lone build script, and one project of a
 * larger build, is read by the {@link GradleImporter} scanner, which knows the declarative idioms
 * of the one file.
 */
public final class GradleBuildImport {

    /**
     * The root manifest, the members keyed by root-relative path (empty for one project), the rows,
     * the {@code ~/.jk/config.toml} tables carrying the credentials the build reads from the
     * environment, and whether the pins are the versions Gradle resolved — true when Gradle read the
     * build, false for the scanner, whose pins are only what the script declares. {@code managed} is
     * what the dependency-management plugin gives a project beside the BOMs written, by the same path
     * ({@code ""} for the root).
     */
    public record Result(
            JkBuild root,
            Map<String, JkBuild> modules,
            ImportReport report,
            List<UserConfigEditor.CredentialTable> machineCredentials,
            boolean pinsResolved,
            Map<String, ManagedVersions> managed) {}

    /**
     * The versions Spring's dependency-management plugin gives what a project uses, a property of the build
     * ({@code ext['tomcat.version']}) read into them, and the {@code group:artifact:version} BOMs its manifest has.
     */
    public record ManagedVersions(List<String> boms, Map<String, String> versions) {}

    /** Reads the evaluated project model of the build rooted at {@code buildRoot}, as the init script's JSON. */
    public interface ModelSource {
        String read(Path buildRoot, List<String> pluginIds, ImportProgress progress) throws IOException;
    }

    /** The build-script names a Gradle project directory carries, Kotlin DSL first. */
    public static final List<String> BUILD_FILES = List.of("build.gradle.kts", "build.gradle");

    /** Every file name {@code jk import} takes as a Gradle source, the build script preferred to settings. */
    public static final List<String> SOURCE_FILES =
            List.of("build.gradle.kts", "build.gradle", "settings.gradle.kts", "settings.gradle");

    private final @Nullable ModelSource model;

    private GradleBuildImport(@Nullable ModelSource model) {
        this.model = model;
    }

    /** Reads every build through the scanner alone — offline tests and hosts without a fork. */
    public static GradleBuildImport scannerOnly() {
        return new GradleBuildImport(null);
    }

    /** Reads a build with a settings file or a wrapper through {@code model}, the rest through the scanner. */
    public static GradleBuildImport withModel(ModelSource model) {
        return new GradleBuildImport(Objects.requireNonNull(model, "model"));
    }

    /** Whether {@code filename} is a Gradle build or settings script. */
    public static boolean isGradleSource(String filename) {
        return SOURCE_FILES.contains(filename.toLowerCase(Locale.ROOT));
    }

    public static boolean isSettingsFile(String filename) {
        return GradleImporter.SETTINGS_FILES.contains(filename.toLowerCase(Locale.ROOT));
    }

    /** The settings file in {@code dir}, or {@code null}. */
    static @Nullable Path settingsIn(Path dir) {
        for (String name : GradleImporter.SETTINGS_FILES) {
            Path candidate = dir.resolve(name);
            if (Files.isRegularFile(candidate)) return candidate;
        }
        return null;
    }

    static @Nullable Path buildScriptIn(Path dir) {
        for (String name : BUILD_FILES) {
            Path candidate = dir.resolve(name);
            if (Files.isRegularFile(candidate)) return candidate;
        }
        return null;
    }

    /**
     * Import the build {@code source} belongs to. {@code progress} hears the model read: a milestone
     * per stage (provisioning, evaluating) and the projects Gradle has configured and described. A
     * build Gradle cannot evaluate fails the import: its scripts alone do not say what it builds, and a
     * manifest made from a guess builds green with half the project missing. A build Gradle applies an
     * Android plugin to, or one it cannot evaluate that declares the Android Gradle Plugin, is
     * refused ({@link GradleAndroid.Refused}): Android is not built by this release.
     */
    public Result importBuild(Path source, ImportProgress progress) throws IOException {
        Path dir = Objects.requireNonNull(source.toAbsolutePath().getParent(), "project dir");
        Path settings = settingsIn(dir);
        Path parent = dir.getParent();
        Path parentSettings = settings != null || parent == null ? null : settingsIn(parent);
        boolean ownBuild = settings != null || (parentSettings == null && hasWrapper(dir));
        if (ownBuild && model != null) return evaluated(model, dir, progress);
        Path script = isSettingsFile(source.getFileName().toString()) ? buildScriptIn(dir) : source;
        progress.detail("scanning " + (script == null ? source.getFileName() : script.getFileName()));
        if (script == null)
            throw new IOException(source.getFileName() + " has no build script beside it, so only Gradle can read it");
        GradleImporter.Result scanned = GradleImporter.importFrom(script);
        ImportReport.Builder report = ImportReport.builder();
        if (parentSettings != null) {
            report.warning(script.getFileName() + " is one project of " + parent + "; import "
                    + parentSettings.getFileName() + " there for every module");
        }
        for (ImportReport.Issue issue : scanned.report().issues()) {
            if (issue.severity() == ImportReport.Severity.ERROR) report.error(issue.message());
            else report.warning(issue.message());
        }
        return new Result(scanned.jkBuild(), Map.of(), report.build(), List.of(), false, Map.of());
    }

    /** The build in {@code dir} as Gradle evaluates it. */
    private static Result evaluated(ModelSource model, Path dir, ImportProgress progress) throws IOException {
        RefreshVersions refreshVersions = RefreshVersions.beside(dir);
        GradleModel parsed;
        try {
            parsed = GradleModel.parse(model.read(dir, GradleModelImporter.probedPluginIds(dir), progress));
        } catch (IOException e) {
            String why = e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage();
            if (why.startsWith(PomImporter.BUDGET_EXCEEDED)) throw e;
            // Gradle could not say what it builds: a build declaring Android is refused as that.
            List<String> android = GradleAndroid.mentioned(dir);
            if (!android.isEmpty()) throw new GradleAndroid.Refused(GradleAndroid.unevaluatedRefusal(why, android));
            throw new IOException("only Gradle can read this build, and it failed; nothing was imported: " + why, e);
        }
        // Android is not built by this release: the projects Gradle includes and applies it to.
        List<String> android = GradleAndroid.inModel(parsed);
        if (!android.isEmpty()) throw new GradleAndroid.Refused(GradleAndroid.modelRefusal(android));
        return GradleModelImporter.importModel(parsed, dir, refreshVersions);
    }

    /** Whether the project brings its own Gradle: a build someone runs, not a script in a directory. */
    private static boolean hasWrapper(Path dir) {
        return Files.isRegularFile(dir.resolve("gradle/wrapper/gradle-wrapper.properties"));
    }
}
