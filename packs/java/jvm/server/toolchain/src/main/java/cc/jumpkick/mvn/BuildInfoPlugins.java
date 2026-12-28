// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.run.TaskNames;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Optional;
import java.util.Set;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * Git build info is the {@code [java.build-info]} table, and Dokka is the {@code [java.dokka]} table: both git-commit-id plugin ids write {@code
 * git.properties} the way the table does, and Boot's {@code build-info} goal writes the {@code
 * build-info.properties} the table adds to a Boot module. A properties file placed under the output
 * directory keeps its name inside the jar; what jk does not reproduce — JSON output, another date
 * format, a file written outside the output directory — is a row.
 */
public final class BuildInfoPlugins {

    static final String GIT_COMMIT_ID = "git-commit-id-maven-plugin";
    static final String GIT_COMMIT_ID_LEGACY = "git-commit-id-plugin";
    private static final String SPRING_BOOT = "spring-boot-maven-plugin";
    /** Boot's goal shares the table's name, which is what the step is called too. */
    private static final String BOOT_GOAL = TaskNames.BUILD_INFO;

    /** The plugin's own default; jk spells its timestamps the same way. */
    private static final String DEFAULT_DATE_FORMAT = "yyyy-MM-dd'T'HH:mm:ssZ";

    private static final String OUTPUT_DIR = "${project.build.outputDirectory}";

    private BuildInfoPlugins() {}

    private static final String DOKKA = "dokka-maven-plugin";

    /**
     * {@code dokka-maven-plugin} is the {@code [java.dokka]} table at the plugin's version; a plugin
     * bound only to its {@code dokka} goal (HTML, no javadoc jar) keeps that format. Without a
     * usable version the table is jk's default Dokka, which the report says.
     */
    static Optional<BuildBlock.Dokka> mapDokka(EffectiveModel em, ImportReport.Builder report) {
        Optional<Plugin> dokka = PluginFacts.plugin(em.model(), DOKKA);
        if (dokka.isEmpty()) return Optional.empty();
        Set<String> goals = new LinkedHashSet<>();
        for (PluginExecution execution : dokka.get().getExecutions()) goals.addAll(execution.getGoals());
        BuildBlock.Dokka.Format format =
                goals.equals(Set.of("dokka")) ? BuildBlock.Dokka.Format.HTML : BuildBlock.Dokka.Format.JAVADOC;
        String version = PluginFacts.usable(dokka.get().getVersion());
        if (version == null) {
            report.warning(DOKKA + ": no version; using Dokka " + BuildBlock.Dokka.DEFAULT_VERSION
                    + ", set [java.dokka] version to change it");
            return Optional.of(new BuildBlock.Dokka(BuildBlock.Dokka.DEFAULT.version(), format));
        }
        return Optional.of(new BuildBlock.Dokka(VersionSelector.parse(version), format));
    }

    static Optional<BuildBlock.BuildInfo> map(EffectiveModel em, ImportReport.Builder report) {
        Optional<Plugin> git = PluginFacts.plugin(em.model(), GIT_COMMIT_ID)
                .or(() -> PluginFacts.plugin(em.model(), GIT_COMMIT_ID_LEGACY));
        if (git.isPresent()) return Optional.of(mapGitCommitId(git.get(), outputDirectory(em.model()), report));
        Optional<Plugin> boot = PluginFacts.plugin(em.model(), SPRING_BOOT);
        List<PluginExecution> bound = boot.stream()
                .flatMap(plugin -> plugin.getExecutions().stream())
                .filter(e -> e.getGoals().contains(BOOT_GOAL))
                .toList();
        if (bound.isEmpty()) return Optional.empty();
        reportBoot(report);
        List<Object> configs = new ArrayList<>();
        configs.add(boot.get().getConfiguration());
        for (PluginExecution execution : bound) configs.add(execution.getConfiguration());
        for (String key : List.of("additionalProperties", "excludeInfoProperties")) {
            if (configs.stream().anyMatch(c -> c instanceof Xpp3Dom dom && dom.getChild(key) != null))
                report.warning(SPRING_BOOT + " build-info <" + key + ">: not imported; [java.build-info] has no key");
        }
        return Optional.of(BuildBlock.BuildInfo.DEFAULT);
    }

    /** What {@code [java.build-info]} writes otherwise than Boot's {@code build-info}. */
    public static void reportBoot(ImportReport.Builder report) {
        report.warning("Spring Boot build-info: build.time is the commit's, not the clock's, so one commit's builds"
                + " are the same; git.properties is written too");
    }

    /** What {@code [java.build-info]} leaves out of the {@code git.properties} plugin {@code id} writes. */
    public static void reportGit(String id, ImportReport.Builder report) {
        report.warning(id + ": [java.build-info] writes the branch, commit, version and nearest tag, and"
                + " the commit's time as the build's; git.dirty and the other keys are not written");
    }

    /** The effective model's output directory: interpolated to an absolute path when the POM had a file. */
    private static @Nullable String outputDirectory(Model model) {
        return model.getBuild() == null
                ? null
                : PluginFacts.usable(model.getBuild().getOutputDirectory());
    }

    private static BuildBlock.BuildInfo mapGitCommitId(
            Plugin plugin, @Nullable String outputDirectory, ImportReport.Builder report) {
        String id = plugin.getArtifactId();
        reportGit(id, report);
        String file = null;
        for (Xpp3Dom config : PluginFacts.configurations(plugin)) {
            String format = PluginFacts.usable(PluginFacts.child(config, "format"));
            if (format != null && !"properties".equalsIgnoreCase(format)) {
                report.warning(id + " <format> " + format + ": not imported; [java.build-info] writes git.properties");
            }
            String dateFormat = PluginFacts.usable(PluginFacts.child(config, "dateFormat"));
            if (dateFormat != null && !DEFAULT_DATE_FORMAT.equals(dateFormat)) {
                report.warning(
                        id + " <dateFormat> " + dateFormat + ": not imported; timestamps use " + DEFAULT_DATE_FORMAT);
            }
            String filename = PluginFacts.usable(PluginFacts.child(config, "generateGitPropertiesFilename"));
            if (filename != null) file = fileInsideJar(filename, outputDirectory, id, report);
        }
        return file == null ? BuildBlock.BuildInfo.DEFAULT : new BuildBlock.BuildInfo(file);
    }

    /**
     * The jar-relative name of the file the plugin writes: its path under the output directory, or
     * its bare name with a row when it was written elsewhere (a source tree, the base directory).
     */
    private static @Nullable String fileInsideJar(
            String filename, @Nullable String outputDirectory, String id, ImportReport.Builder report) {
        String normalized = filename.replace('\\', '/');
        for (String prefix : outputPrefixes(outputDirectory)) {
            int at = normalized.indexOf(prefix);
            if (at < 0) continue;
            String rel = stripSlashes(normalized.substring(at + prefix.length()));
            return rel.isEmpty() ? null : rel;
        }
        String name = normalized.substring(normalized.lastIndexOf('/') + 1);
        if (name.isEmpty()) return null;
        report.warning(id + " <generateGitPropertiesFilename> " + filename + ": now " + name
                + " at the jar root; no source-tree copy");
        return name;
    }

    /** The spellings of the output directory a filename may start with: the property, its value, the default. */
    private static List<String> outputPrefixes(@Nullable String outputDirectory) {
        List<String> prefixes = new ArrayList<>(List.of(OUTPUT_DIR, "target/classes"));
        if (outputDirectory != null) prefixes.add(outputDirectory.replace('\\', '/'));
        return prefixes;
    }

    private static String stripSlashes(String path) {
        int start = 0;
        while (start < path.length() && path.charAt(start) == '/') start++;
        return path.substring(start);
    }
}
