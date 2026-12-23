// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.layout.ResourceFilter;
import cc.jumpkick.model.BuildBlock;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * Maven's source templating as {@code [java.resources] source-templates} ({@link
 * BuildBlock.SourceTemplate}), which the build runs as a generation step ahead of the main compile:
 *
 * <ul>
 *   <li>{@code templating-maven-plugin} {@code filter-sources} (gson's {@code GsonBuildConfig}): its
 *       {@code <sourceDirectory>}, by default {@code src/main/java-templates}, a directory template
 *       expanded as filtered resources are; every name its files reference is written into {@code
 *       [java.resources.properties]} with the effective POM's value, as {@link ResourcePlugins} does.
 *   <li>{@code replacer} writing one file before the compile (jackson's {@code PackageVersion.java}
 *       from a {@code .java.in}): {@code <file>} to {@code <outputFile>}, the {@code <replacements>}
 *       as literal tokens. The value keeps a {@code ${project.*}} reference as written in the
 *       POM when it is one, so it follows the manifest's version.
 * </ul>
 *
 * Every other form (a test template, a replacer over many files, a regular expression, an
 * execution bound after the compile) is a row, never a silent omission.
 */
final class SourceTemplatePlugins {

    static final String TEMPLATING = "templating-maven-plugin";

    /** The phases that run before the main compile: what a replacer bound there feeds it. */
    private static final Set<String> BEFORE_COMPILE = Set.of(
            "validate", "initialize", "generate-sources", "process-sources", "generate-resources", "process-resources");

    /** What the plugins add to {@code [java.resources]}, and which of them were read. */
    record Mapped(List<BuildBlock.SourceTemplate> templates, Map<String, String> properties, Set<String> consumed) {
        static final Mapped NONE = new Mapped(List.of(), Map.of(), Set.of());

        /** {@code resources} with these templates and properties. */
        BuildBlock.Resources onto(BuildBlock.Resources resources) {
            if (templates.isEmpty()) return resources;
            Map<String, String> props = new TreeMap<>(resources.properties());
            properties.forEach(props::putIfAbsent);
            return new BuildBlock.Resources(
                    resources.dirs(),
                    resources.filtered(),
                    resources.testDirs(),
                    resources.testFiltered(),
                    props,
                    resources.delimiters(),
                    templates);
        }
    }

    /** What jk sets itself when it expands; the import leaves them out of [java.resources.properties]. */
    private static final Set<String> COMPUTED = Set.of("project.groupId", "project.artifactId", "project.version");

    private SourceTemplatePlugins() {}

    /**
     * @param sourceRoots the module-relative roots the module compiles beyond its layout ({@code
     *     extra-src}): where a replacer's output file lies decides its path below the generated root
     * @param consumed the plugins another mapping read already (a replacer over a generator's output)
     */
    static Mapped map(
            Model model,
            @Nullable Path baseDir,
            List<String> sourceRoots,
            Set<String> consumed,
            List<String> delimiters,
            ImportReport.Builder report) {
        if (baseDir == null) return Mapped.NONE;
        List<BuildBlock.SourceTemplate> templates = new ArrayList<>();
        Set<String> read = new TreeSet<>();
        Set<String> named = new TreeSet<>();
        Set<String> reported = new TreeSet<>();
        ResourceFilter filter = ResourceFilter.of(delimiters);
        PluginFacts.plugin(model, TEMPLATING).ifPresent(plugin -> {
            read.add(TEMPLATING);
            templating(plugin, baseDir, templates, report);
            for (BuildBlock.SourceTemplate t : templates) {
                ResourcePlugins.referenced(baseDir.resolve(t.from()), filter, reported, named);
            }
        });
        if (!consumed.contains(ReplacerPlugin.ARTIFACT)) {
            PluginFacts.plugin(model, ReplacerPlugin.ARTIFACT).ifPresent(plugin -> {
                if (replacer(model, plugin, baseDir, sourceRoots, templates, report)) read.add(ReplacerPlugin.ARTIFACT);
            });
        }
        Map<String, String> properties = new TreeMap<>();
        Set<String> unknown = new TreeSet<>();
        for (String name : named) {
            if (COMPUTED.contains(name)) continue;
            String value = ResourcePlugins.resolve(model, name);
            if (value != null) {
                properties.put(name, value);
            } else if (reported.contains(name)) {
                unknown.add(name);
            }
        }
        if (!unknown.isEmpty()) {
            report.warning("source templates: " + String.join(", ", unknown)
                    + " undefined; set them in [java.resources.properties]");
        }
        return new Mapped(List.copyOf(templates), properties, read);
    }

    private static void templating(
            Plugin plugin, Path baseDir, List<BuildBlock.SourceTemplate> templates, ImportReport.Builder report) {
        for (PluginExecution execution : plugin.getExecutions()) {
            Xpp3Dom config = merged(execution, plugin);
            if (EnvValues.parseBool(PluginFacts.child(config, "skip")).orElse(false)) continue;
            String id = execution.getId() == null ? "default" : execution.getId();
            for (String goal : execution.getGoals()) {
                if ("filter-test-sources".equals(goal)) {
                    report.warning(
                            TEMPLATING + " execution " + id
                                    + " filter-test-sources not imported: [java.resources] source-templates feed the main compile only");
                    continue;
                }
                if (!"filter-sources".equals(goal)) continue;
                String declared = PluginFacts.child(config, "sourceDirectory");
                String from = declared == null
                        ? "src/main/java-templates"
                        : SourceTreePlugins.moduleRelative(declared.trim(), baseDir);
                if (from.isEmpty() || from.startsWith("/") || from.contains("..")) {
                    report.warning(TEMPLATING + " execution " + id + " <sourceDirectory> " + declared
                            + " is outside the module; not imported");
                    continue;
                }
                if (!Files.isDirectory(baseDir.resolve(from))) continue;
                templates.add(new BuildBlock.SourceTemplate(from, null, Map.of()));
            }
        }
    }

    /** True when an execution of the replacer became a template (or a row said why not). */
    private static boolean replacer(
            Model model,
            Plugin plugin,
            Path baseDir,
            List<String> sourceRoots,
            List<BuildBlock.SourceTemplate> templates,
            ImportReport.Builder report) {
        boolean read = false;
        for (PluginExecution execution : plugin.getExecutions()) {
            Xpp3Dom config = merged(execution, plugin);
            if (EnvValues.parseBool(PluginFacts.child(config, "skip")).orElse(false)) continue;
            String id = execution.getId() == null ? "default" : execution.getId();
            String file = PluginFacts.child(config, "file");
            String output = PluginFacts.child(config, "outputFile");
            if (file == null || output == null || !output.trim().endsWith(".java")) continue;
            read = true;
            String phase = execution.getPhase();
            if (phase == null || !BEFORE_COMPILE.contains(phase)) {
                // Without a phase the goal runs at its own (compile): after the sources it would feed.
                report.warning(ReplacerPlugin.ARTIFACT + " execution " + id + " runs at "
                        + (phase == null ? "its default phase" : phase) + ", not before the compile; not imported");
                continue;
            }
            String from = SourceTreePlugins.moduleRelative(file.trim(), baseDir);
            String out = SourceTreePlugins.moduleRelative(output.trim(), baseDir);
            String to = below(out, sourceRoots);
            if (from.startsWith("/")
                    || from.contains("..")
                    || !Files.isRegularFile(baseDir.resolve(from))
                    || to == null) {
                report.warning(ReplacerPlugin.ARTIFACT + " execution " + id + " writes " + out + " from " + from
                        + ", which is no module file into a source root; not imported");
                continue;
            }
            Map<String, String> replace = replacements(model, config, id, report);
            if (replace == null) continue;
            templates.add(new BuildBlock.SourceTemplate(from, to, replace));
        }
        return read;
    }

    /** {@code out}'s path below the longest source root holding it (an extra root, the layout's, Maven's generated root). */
    private static @Nullable String below(String out, List<String> sourceRoots) {
        List<String> roots = new ArrayList<>(sourceRoots);
        roots.add("src/main/java");
        roots.add("target/generated-sources");
        String best = null;
        for (String root : roots) {
            String r = root.endsWith("/") ? root.substring(0, root.length() - 1) : root;
            if (out.startsWith(r + "/") && (best == null || r.length() > best.length())) best = r;
        }
        return best == null ? null : out.substring(best.length() + 1);
    }

    /** The literal tokens and values, or null (with a row) for a form jk does not run. */
    private static @Nullable Map<String, String> replacements(
            Model model, Xpp3Dom config, String id, ImportReport.Builder report) {
        boolean regex = EnvValues.parseBool(PluginFacts.child(config, "regex")).orElse(true);
        Map<String, String> replace = new LinkedHashMap<>();
        List<Xpp3Dom> pairs = new ArrayList<>();
        Xpp3Dom replacements = config.getChild("replacements");
        if (replacements != null) pairs.addAll(List.of(replacements.getChildren()));
        if (config.getChild("token") != null) pairs.add(config);
        for (Xpp3Dom pair : pairs) {
            String token = PluginFacts.text(pair.getChild("token"));
            if (token == null || token.isEmpty()) continue;
            if (regex && hasRegexMeta(token)) {
                report.warning(ReplacerPlugin.ARTIFACT + " execution " + id + " token " + token
                        + " is a regular expression; not imported");
                return null;
            }
            String value = PluginFacts.text(pair.getChild("value"));
            replace.put(token, reference(model, value == null ? "" : value));
        }
        for (String form : List.of("tokenValueMap", "tokenFile", "valueFile", "xpath")) {
            if (config.getChild(form) != null) {
                report.warning(ReplacerPlugin.ARTIFACT + " execution " + id + " <" + form + "> not imported");
                return null;
            }
        }
        return replace;
    }

    /**
     * {@code value} (interpolated by the effective model) as the {@code ${project.*}} name it equals,
     * so the template follows the manifest's version, group and name; any other value as it is.
     */
    private static String reference(Model model, String value) {
        if (value.equals(model.getVersion())) return "${project.version}";
        if (value.equals(model.getGroupId())) return "${project.groupId}";
        if (value.equals(model.getArtifactId())) return "${project.artifactId}";
        return value;
    }

    private static boolean hasRegexMeta(String token) {
        for (char c : token.toCharArray()) {
            if ("\\^$.|?*+()[]{}".indexOf(c) >= 0) return true;
        }
        return false;
    }

    private static Xpp3Dom merged(PluginExecution execution, Plugin plugin) {
        Xpp3Dom own = plugin.getConfiguration() instanceof Xpp3Dom dom ? dom : null;
        Xpp3Dom exec = execution.getConfiguration() instanceof Xpp3Dom dom ? dom : null;
        if (exec == null) return own == null ? new Xpp3Dom("configuration") : own;
        if (own == null) return exec;
        Xpp3Dom merged = Xpp3Dom.mergeXpp3Dom(new Xpp3Dom(exec), own);
        return merged == null ? exec : merged;
    }
}
