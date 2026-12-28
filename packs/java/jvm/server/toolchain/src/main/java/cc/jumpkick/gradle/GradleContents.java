// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.ResourceFilter;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * What {@code processResources}, {@code processTestResources}, {@code jar} and {@code war} do beside copying the
 * source sets' own files. An {@code expand} is {@code [java.resources] filtered} where jk's filter gives every
 * file of the root the bytes Gradle gave it; all else is a row, for the jar would hold something else.
 */
final class GradleContents {

    private GradleContents() {}

    /** The delimiter Groovy's templates and jk's filter share. */
    private static final List<String> DELIMITERS = List.of("${*}");

    /** What of a Groovy template is not a {@code ${name}}: another reference, a scriptlet, an escape. */
    private static final Pattern MORE_THAN_NAMES = Pattern.compile("\\$(?!\\{[A-Za-z_]\\w*})|<%|\\\\");

    /** The manifest attributes bnd takes for patterns to work with rather than text to copy. */
    private static final Set<String> BND_INSTRUCTIONS =
            Set.of("Export-Package", "Import-Package", "Private-Package", "Include-Resource", "Bundle-ClassPath");

    static JkBuild apply(GradleModel.Project p, Path dir, JkBuild build, ImportReport.Builder report) {
        for (GradleModel.Contents c : p.contents()) {
            boolean war = c.task().equals("war");
            boolean jar = war || c.task().equals("jar");
            if (!c.adds().isEmpty()) {
                report.warning(c.task() + " adds " + String.join(", ", c.adds()) + ": not imported, so "
                        + (jar ? "the " + c.task() + " is" : "the classes directory is")
                        + " without it; put what it must hold under "
                        + (war ? "the web application's directory" : "src/" + c.sourceSet() + "/resources"));
            }
            List<String> lost = new ArrayList<>(c.other());
            if (!c.expanded().isEmpty()) {
                JkBuild carried = lost.isEmpty() && !jar ? expanded(p, c, dir, build) : null;
                if (carried != null) build = carried;
                else lost.add("expands " + String.join(", ", c.expanded()));
            }
            if (!lost.isEmpty()) {
                report.warning(c.task() + " " + String.join("; ", lost)
                        + ": not imported; jk copies the files as they are. [java.resources] filtered expands ${name}");
            }
        }
        return build;
    }

    /**
     * Takes bnd's instructions out of {@code manifest}: its Gradle plugin reads them there and writes the
     * headers it computes, so {@code Export-Package: a.*} or {@code -removeheaders} is never in Gradle's jar.
     */
    static void leaveOutBnd(GradleModel.Project p, Map<String, String> manifest, ImportReport.Builder report) {
        if (p.plugins().stream().noneMatch(id -> id.startsWith("biz.aQute.bnd"))
                && p.pluginClasses().stream().noneMatch(c -> c.startsWith("aQute.bnd."))) return;
        List<String> instructions = manifest.keySet().stream()
                .filter(name -> name.startsWith("-") || BND_INSTRUCTIONS.contains(name))
                .toList();
        instructions.forEach(manifest::remove);
        if (!instructions.isEmpty()) {
            report.warning("bnd instructions " + String.join(", ", instructions)
                    + ": not imported; the jar is without the OSGi headers and the classes and files bnd adds to it");
        }
    }

    /** {@code build} filtering {@code c}'s resource root, or null when that would not give Gradle's files. */
    private static @Nullable JkBuild expanded(GradleModel.Project p, GradleModel.Contents c, Path dir, JkBuild build) {
        BuildBlock.Resources now = build.build().resources();
        String root = "src/" + c.sourceSet() + "/resources";
        for (String file : c.expanded()) if (!file.startsWith(root + "/")) return null;
        Map<String, String> properties = new TreeMap<>(now.properties());
        for (Map.Entry<String, String> e : c.expand().entrySet()) {
            if (e.getValue().contains("${")) return null; // a manifest value is no template of others
            // The version stays the project's, whatever it is set to next.
            String value = e.getValue().equals(build.project().version()) ? "${project.version}" : e.getValue();
            if (!value.equals(properties.getOrDefault(e.getKey(), value))) return null;
            properties.put(e.getKey(), value);
        }
        boolean main = c.sourceSet().equals("main");
        BuildBlock.Resources next = new BuildBlock.Resources(
                now.dirs(),
                main ? List.of(root) : now.filtered(),
                now.testDirs(),
                main ? now.testFiltered() : List.of(root),
                properties,
                DELIMITERS,
                now.sourceTemplates(),
                now.fromClasses());
        Map<String, String> values = new TreeMap<>(properties);
        values.replaceAll((k, v) -> c.expand().getOrDefault(k, v));
        Set<String> expanded = new HashSet<>(c.expanded());
        try {
            List<Path> changed = new ArrayList<>();
            PathUtil.forEachRegularFile(dir.resolve(root), (file, attrs) -> {
                if (!same(file, expanded.contains(PathUtil.slashedUnder(dir, file)), values)) changed.add(file);
            });
            if (!changed.isEmpty()) return null;
        } catch (IOException unread) {
            return null;
        }
        return build.withBuild(build.build().withResources(next));
    }

    /** Whether jk's filter over {@code values} gives {@code file} what Gradle does, which expands it or not. */
    private static boolean same(Path file, boolean expanded, Map<String, String> values) throws IOException {
        byte[] bytes = Files.readAllBytes(file);
        String text = ResourceFilter.utf8(bytes);
        if (expanded) {
            if (text == null || !ResourceFilter.filters(file.getFileName().toString())) return false;
            return !MORE_THAN_NAMES.matcher(text).find()
                    && values.keySet().containsAll(ResourceFilter.of(DELIMITERS).references(text));
        }
        return text == null
                || ResourceFilter.of(DELIMITERS).expand(text, values).text().equals(text);
    }
}
