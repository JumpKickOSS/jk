// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ProjectFolders;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JavadocMode;
import cc.jumpkick.model.SourcesMode;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.stream.Stream;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The plugins that shape the source tree rather than the classpath. {@code build-helper-maven-plugin}
 * {@code add-source} / {@code add-test-source} become {@code [java.build] extra-src} / {@code [test]
 * extra-src}; {@code maven-source-plugin} is {@code sources = "always"}, the sources jar Maven built
 * on every package; {@code maven-javadoc-plugin} is satisfied by the javadoc jar a library ships by
 * default, and becomes {@code javadoc = "strict"} when its configuration keeps doclint on and fails
 * on error — {@code <doclint>none</doclint>} turns doclint off, so that plugin stays lenient. An
 * {@code add-source} root inside a generator's output directory is that generator's contribution,
 * not an extra root. {@code <resources>} / {@code <testResources>} are {@code [java.resources]}
 * ({@link ResourcePlugins}), Maven's source templates its {@code source-templates} ({@link
 * SourceTemplatePlugins}). Everything else under
 * {@code <build><plugins>} gets the generic row.
 */
final class SourceTreePlugins {

    /** The source-tree settings a POM's plugins add to the module. */
    record SourceTree(
            List<String> extraSrc,
            List<String> testExtraSrc,
            SourcesMode sources,
            JavadocMode javadoc,
            BuildBlock.Resources resources) {}

    private SourceTreePlugins() {}

    /**
     * {@code generatorOutputs} are the module-relative directories the module's generators fill,
     * each with what an {@code add-source} root inside it is. In a workspace ({@code inherited}
     * set) the generic row for a plugin the POM inherits is counted onto the declaring POM's row
     * rather than said at every module; the root's own go there too.
     */
    static SourceTree map(
            EffectiveModel em,
            Map<String, String> generatorOutputs,
            Set<String> consumedPlugins,
            ImportReport.Builder report,
            @Nullable InheritedRows inherited,
            boolean isRoot) {
        Model model = em.model();
        List<String> extraSrc = new ArrayList<>();
        List<String> testExtraSrc = new ArrayList<>();
        Path baseDir = model.getProjectDirectory() == null
                ? null
                : model.getProjectDirectory().toPath();
        PluginFacts.plugin(model, "build-helper-maven-plugin")
                .ifPresent(helper -> addSourceRoots(helper, baseDir, generatorOutputs, extraSrc, testExtraSrc, report));
        SourceRoots.main(model, baseDir, generatorOutputs, extraSrc, report);
        SourceRoots.tests(model, baseDir, generatorOutputs, testExtraSrc, report);
        BuildBlock.Resources resources = ResourcePlugins.map(model, report);
        Optional<Plugin> sourcesJar = PluginFacts.plugin(model, "maven-source-plugin");
        sourcesJar.ifPresent(plugin -> reportSourcesFilter(plugin, report));
        SourcesMode sources = sourcesJar.isPresent() ? SourcesMode.ALWAYS : SourcesMode.DISABLED;
        JavadocMode javadoc = PluginFacts.plugin(model, "maven-javadoc-plugin")
                .filter(SourceTreePlugins::documentsEveryBuild)
                .map(p -> failsOnDoclint(p) ? strictUnlessItNeedsMore(p, report) : JavadocMode.LENIENT)
                .orElse(JavadocMode.PUBLISH);
        SourceTemplatePlugins.Mapped templates =
                SourceTemplatePlugins.map(model, baseDir, extraSrc, consumedPlugins, resources.delimiters(), report);
        resources = templates.onto(resources);
        Set<String> consumed = new HashSet<>(consumedPlugins);
        consumed.addAll(templates.consumed());
        reportUnmappedPlugins(em, consumed, report, inherited, isRoot);
        return new SourceTree(extraSrc, testExtraSrc, sources, javadoc, resources);
    }

    /** The files maven-source-plugin is told to put in the sources jar or leave out: jk's holds every one. */
    private static void reportSourcesFilter(Plugin plugin, ImportReport.Builder report) {
        for (String filter : List.of("includes", "excludes")) {
            Set<String> patterns = new LinkedHashSet<>();
            for (Xpp3Dom config : PluginFacts.configurations(plugin)) {
                Xpp3Dom declared = config.getChild(filter);
                if (declared == null) continue;
                for (Xpp3Dom pattern : declared.getChildren()) {
                    if (pattern.getValue() != null && !pattern.getValue().isBlank())
                        patterns.add(pattern.getValue().trim());
                }
            }
            if (patterns.isEmpty()) continue;
            report.warning("maven-source-plugin <" + filter + "> " + String.join(", ", patterns)
                    + ": not imported; the sources jar jk makes holds every source file");
        }
    }

    /** The javadoc plugin's goals that write docs when an execution binds them to the build. */
    private static final Set<String> DOC_GOALS =
            Set.of("jar", "javadoc", "aggregate", "aggregate-jar", "javadoc-no-fork", "aggregate-no-fork");

    /** Those of them that bind themselves to {@code package} when their execution names no phase. */
    private static final Set<String> PACKAGED_DOC_GOALS = Set.of("jar", "aggregate-jar");

    /** The phases of {@code mvn package}: what a {@code jk build} answers to. */
    private static final Set<String> PACKAGE_PHASES = Set.of(
            "validate",
            "initialize",
            "generate-sources",
            "process-sources",
            "generate-resources",
            "process-resources",
            "compile",
            "process-classes",
            "generate-test-sources",
            "process-test-sources",
            "generate-test-resources",
            "process-test-resources",
            "test-compile",
            "process-test-classes",
            "test",
            "prepare-package",
            "package");

    /**
     * Whether {@code mvn package} documents this module: an execution of the plugin, outside any
     * profile, binds a goal that writes docs to one of its phases. A plugin that is only configured
     * (for {@code mvn javadoc:javadoc} or a release profile), or bound to a later phase ({@code
     * deploy}), documents on demand, which is jk's default: {@code jk publish} and {@code jk
     * javadoc} write the jar and {@code jk build} does not.
     */
    private static boolean documentsEveryBuild(Plugin javadoc) {
        for (PluginExecution execution : javadoc.getExecutions()) {
            String phase = PluginFacts.usable(execution.getPhase());
            if (phase != null && !PACKAGE_PHASES.contains(phase)) continue;
            Set<String> goals = phase == null ? PACKAGED_DOC_GOALS : DOC_GOALS;
            if (execution.getGoals().stream().anyMatch(goals::contains)) return true;
        }
        return false;
    }

    /**
     * Whether the plugin was told to fail the build on a malformed comment: {@code <doclint>} set to
     * anything but {@code none}, or {@code <failOnError>true</failOnError>}. An explicit
     * {@code <failOnError>false</failOnError>} is lenient whatever doclint says, and
     * {@code <doclint>none</doclint>} is the plugin turning doclint off, which is jk's default.
     */
    private static boolean failsOnDoclint(Plugin javadoc) {
        boolean strict = false;
        for (Xpp3Dom config : PluginFacts.configurations(javadoc)) {
            String failOnError = PluginFacts.usable(text(config.getChild("failOnError")));
            if (failOnError != null && !EnvValues.parseBool(failOnError).orElse(true)) return false;
            if (failOnError != null && EnvValues.parseBool(failOnError).orElse(false)) strict = true;
            String doclint = PluginFacts.usable(text(config.getChild("doclint")));
            if (doclint != null && !"none".equalsIgnoreCase(doclint.trim())) strict = true;
        }
        return strict;
    }

    /**
     * Strict, unless the plugin documents against {@code <additionalDependencies>}: jars on the
     * javadoc classpath alone (commons-lang's links to commons-io and commons-text), for which jk
     * has no key. Strict without them fails every build on a {@code {@link}} to their classes, where
     * Maven's passes; lenient prints those findings and builds, and the report says so.
     */
    private static JavadocMode strictUnlessItNeedsMore(Plugin javadoc, ImportReport.Builder report) {
        List<String> extra = new ArrayList<>();
        for (Xpp3Dom config : PluginFacts.configurations(javadoc)) {
            Xpp3Dom deps = config.getChild("additionalDependencies");
            if (deps == null) continue;
            for (Xpp3Dom dep : deps.getChildren()) {
                String artifact = text(dep.getChild("artifactId"));
                if (artifact != null && !extra.contains(artifact.trim())) extra.add(artifact.trim());
            }
        }
        if (extra.isEmpty()) return JavadocMode.STRICT;
        report.warning("maven-javadoc-plugin <additionalDependencies> (" + String.join(", ", extra)
                + ") not imported: jk has no javadoc-only classpath, so javadoc = true (lenient) instead of"
                + " \"strict\": a {@link} to their classes is printed, not a build failure");
        return JavadocMode.LENIENT;
    }

    private static @Nullable String text(@Nullable Xpp3Dom node) {
        return node == null ? null : node.getValue();
    }

    /**
     * Each {@code add-source} / {@code add-test-source} execution's {@code <sources>}; other goals are
     * a row. A root under a generator's output is the generator's own contribution and is not written.
     */
    private static void addSourceRoots(
            Plugin helper,
            @Nullable Path baseDir,
            Map<String, String> generatorOutputs,
            List<String> extraSrc,
            List<String> testExtraSrc,
            ImportReport.Builder report) {
        for (PluginExecution execution : helper.getExecutions()) {
            // An execution without its own <sources> has the plugin's.
            Xpp3Dom config = Stream.of(execution.getConfiguration(), helper.getConfiguration())
                    .filter(c -> c instanceof Xpp3Dom dom && dom.getChild("sources") != null)
                    .map(Xpp3Dom.class::cast)
                    .findFirst()
                    .orElse(null);
            for (String goal : execution.getGoals()) {
                switch (goal) {
                    case "add-source" ->
                        extraSrc.addAll(ownRoots(sourceDirs(config, baseDir), generatorOutputs, report));
                    case "add-test-source" ->
                        testExtraSrc.addAll(ownRoots(sourceDirs(config, baseDir), generatorOutputs, report));
                    default ->
                        report.warning("build-helper-maven-plugin goal " + goal
                                + " not imported; only add-source and add-test-source map");
                }
            }
        }
    }

    /** {@code dirs} without the ones inside a generator's output, each of those being a row. */
    private static List<String> ownRoots(
            List<String> dirs, Map<String, String> generatorOutputs, ImportReport.Builder report) {
        List<String> own = new ArrayList<>();
        for (String dir : dirs) {
            String output = generatorOutputs.keySet().stream()
                    .filter(root -> dir.equals(root) || dir.startsWith(root + "/"))
                    .findFirst()
                    .orElse(null);
            if (output == null) {
                own.add(dir);
                continue;
            }
            report.warning("build-helper-maven-plugin adds " + dir + ", " + generatorOutputs.get(output));
        }
        return own;
    }

    private static List<String> sourceDirs(@Nullable Xpp3Dom config, @Nullable Path baseDir) {
        List<String> dirs = new ArrayList<>();
        Xpp3Dom sources = config == null ? null : config.getChild("sources");
        if (sources == null) return dirs;
        for (Xpp3Dom source : sources.getChildren()) {
            String value = source.getValue();
            if (value == null || value.isBlank()) continue;
            dirs.add(moduleRelative(value.trim(), baseDir));
        }
        return dirs;
    }

    /**
     * A source directory as the manifest wants it: module-relative. {@code ${project.basedir}/x} and
     * {@code ${basedir}/x} lose their prefix; an absolute path under the POM's directory is
     * relativized to it, and one elsewhere in the project is the way there ({@code ../x}). Maven may already interpolate {@code ${basedir}} before the importer sees
     * the value — including globs such as {@code …/db/*.sql}, which Windows rejects in
     * {@link Path#of}, so those are stripped by string prefix instead.
     */
    static String moduleRelative(String dir, @Nullable Path baseDir) {
        String d = dir.replace('\\', '/');
        if (d.startsWith("http://") || d.startsWith("https://")) return d;
        for (String prefix : new String[] {"${project.basedir}/", "${basedir}/", "${project.basedir}", "${basedir}"}) {
            if (d.startsWith(prefix)) return stripLeadingSlashes(d.substring(prefix.length()));
        }
        if (baseDir != null) {
            String base = baseDir.toAbsolutePath().normalize().toString().replace('\\', '/');
            if (!base.endsWith("/")) base = base + "/";
            try {
                Path path = Path.of(d);
                if (path.isAbsolute()
                        && path.startsWith(baseDir.toAbsolutePath().normalize())) {
                    return baseDir.toAbsolutePath()
                            .normalize()
                            .relativize(path.normalize())
                            .toString()
                            .replace('\\', '/');
                }
                String outside = path.isAbsolute() ? ProjectFolders.outside(baseDir, path) : null;
                if (outside != null) return outside;
            } catch (InvalidPathException ignored) {
                // Interpolated basedir + glob (*.sql): strip the absolute prefix by string.
                if (d.length() >= base.length() && d.regionMatches(true, 0, base, 0, base.length())) {
                    return stripLeadingSlashes(d.substring(base.length()));
                }
            }
        }
        return d;
    }

    /**
     * {@link #moduleRelative}, and when the module holds no such file but an ancestor module of the
     * same reactor does — a root POM's {@code style/checks.xml} inherited by every module — the
     * path from the module to that file ({@code ../style/checks.xml}), the way Maven's resource
     * lookup finds it past the module's own directory.
     */
    static String moduleRelativeFile(String file, @Nullable Path baseDir) {
        String relative = moduleRelative(file, baseDir);
        if (baseDir == null || relative.startsWith("http://") || relative.startsWith("https://")) {
            return relative;
        }
        Path relativePath;
        try {
            relativePath = Path.of(relative);
        } catch (InvalidPathException e) {
            return relative;
        }
        if (relativePath.isAbsolute() || Files.exists(baseDir.resolve(relativePath))) {
            return relative;
        }
        Path module = baseDir.toAbsolutePath().normalize();
        for (Path dir = module.getParent();
                dir != null && Files.isRegularFile(dir.resolve("pom.xml"));
                dir = dir.getParent()) {
            if (Files.exists(dir.resolve(relativePath))) {
                return module.relativize(dir.resolve(relativePath)).toString().replace('\\', '/');
            }
        }
        return relative;
    }

    private static String stripLeadingSlashes(String s) {
        int i = 0;
        while (i < s.length() && s.charAt(i) == '/') i++;
        return s.substring(i);
    }

    /**
     * Every declared plugin the import has no mapping for and no other mapping consumed.
     */
    private static void reportUnmappedPlugins(
            EffectiveModel em,
            Set<String> consumedPlugins,
            ImportReport.Builder report,
            @Nullable InheritedRows inherited,
            boolean isRoot) {
        for (Plugin plugin : PluginFacts.plugins(em.model())) {
            String artifactId = plugin.getArtifactId();
            if (artifactId == null
                    || PluginFacts.MAPPED_PLUGINS.contains(artifactId)
                    || consumedPlugins.contains(artifactId)) continue;
            ImportReport.Issue generator = UnmappedSteps.row(plugin);
            String message = generator != null ? generator.message() : artifactId + " not imported";
            ImportReport.Severity severity = generator != null ? generator.severity() : ImportReport.Severity.WARNING;
            boolean own = InheritedRows.declaresPlugin(em.raw(), artifactId, em.activeProfiles());
            if (inherited == null || (!isRoot && own)) {
                if (severity == ImportReport.Severity.ERROR) report.error(message);
                else report.warning(message);
            } else if (isRoot) {
                inherited.declaredByRoot(severity, message);
            } else {
                inherited.inherited(
                        inherited.declaredBy(em, raw -> InheritedRows.declaresPlugin(raw, artifactId)),
                        severity,
                        message);
            }
        }
    }
}
