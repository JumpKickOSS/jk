// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.ReleaseSources;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * A compiler-plugin execution with {@code <multiReleaseOutput>true</multiReleaseOutput>} compiles its
 * {@code <compileSourceRoots>} at its {@code <release>} into {@code META-INF/versions/<release>/}:
 * that is a {@code [java.multi-release]} entry. Executions of a profile Maven activates on this machine
 * (a JDK-range {@code multi-release} profile) are in the effective model and map the same way.
 *
 * <p>So does a further execution of {@code module-info.java} alone, at a level the classes are below
 * (guava's): jk has one main compile, so a descriptor compiled apart is the versioned one.
 */
final class MultiReleasePlugins {

    private MultiReleasePlugins() {}

    static List<ReleaseSources> map(Model model, ImportReport.Builder report) {
        Optional<Plugin> compiler = PluginFacts.lifecycleBoundPlugin(model, "maven-compiler-plugin");
        if (compiler.isEmpty()) return List.of();
        int mainLevel = PluginFacts.compilerLevel(model)
                .map(PluginFacts.CompilerLevel::release)
                .orElse(Integer.MAX_VALUE);
        Path baseDir = model.getProjectDirectory() == null
                ? null
                : model.getProjectDirectory().toPath();
        Map<Integer, Set<String>> byRelease = new TreeMap<>();
        Map<Integer, List<String>> includesByRelease = new TreeMap<>();
        for (PluginExecution execution : compiler.get().getExecutions()) {
            if (!(execution.getConfiguration() instanceof Xpp3Dom config)) continue;
            if (!CompilerRuns.runs(execution)) continue;
            boolean multiRelease = PluginFacts.multiReleaseOutput(config);
            if (!multiRelease && !PluginFacts.descriptorAlone(execution, config)) continue;
            String label = "maven-compiler-plugin execution " + execution.getId();
            Integer release = release(config);
            // Classes at 9 or later take the descriptor with them.
            if (!multiRelease
                    && (release == null || release < ReleaseSources.FLOOR || mainLevel >= ReleaseSources.FLOOR))
                continue;
            if (release == null) {
                report.warning(label + ": multi-release with no <release>; add a [java.multi-release] entry");
                continue;
            }
            if (release < ReleaseSources.FLOOR) {
                report.warning(label + ": multi-release Java " + release + " is below " + ReleaseSources.FLOOR
                        + "; not imported");
                continue;
            }
            List<String> roots = roots(config.getChild("compileSourceRoots"), baseDir);
            if (!multiRelease) {
                if (roots.isEmpty()) {
                    roots = List.of(SourceTreePlugins.moduleRelative(PluginFacts.mainSourceDirectory(model), baseDir));
                }
                report.warning(label + ": module-info.java compiles at " + release + " into META-INF/versions/"
                        + release + "; Maven writes it beside the classes");
            }
            if (roots.isEmpty()) {
                report.warning(label + ": Java " + release
                        + " sources share the main root; move them to their own [java.multi-release] directory");
                continue;
            }
            // <includes> narrow the roots to some of their sources (guava's module-info.java alone,
            // its root being the main one); <excludes> have no [java.multi-release] form.
            List<String> includes = new ArrayList<>();
            for (Xpp3Dom child : children(config.getChild("includes"))) {
                String v = PluginFacts.usable(PluginFacts.text(child));
                if (v != null && !v.isBlank()) includes.add(v.trim());
            }
            if (!children(config.getChild("excludes")).isEmpty()) {
                report.warning(label + ": <excludes> not imported; the Java " + release
                        + " entry compiles every source its roots and includes name");
            }
            if (byRelease.containsKey(release)
                    && !includesByRelease.getOrDefault(release, List.of()).equals(includes)) {
                report.warning(label + ": a second Java " + release
                        + " execution with other <includes>: its roots join the first's, under the first's includes");
            } else {
                includesByRelease.put(release, includes);
            }
            byRelease.computeIfAbsent(release, r -> new LinkedHashSet<>()).addAll(roots);
        }
        Integer descriptor = mainLevel < ReleaseSources.FLOOR ? CompilerRuns.descriptorLevel(model) : null;
        if (descriptor != null && descriptor >= ReleaseSources.FLOOR && byRelease.isEmpty()) {
            report.warning(
                    "maven-compiler-plugin: module-info.java compiles at " + descriptor + " into META-INF/versions/"
                            + descriptor + ", the classes at " + mainLevel + "; Maven writes it beside the classes");
            byRelease.put(
                    descriptor,
                    Set.of(SourceTreePlugins.moduleRelative(PluginFacts.mainSourceDirectory(model), baseDir)));
            includesByRelease.put(descriptor, List.of(CompilerRuns.DESCRIPTOR));
        }
        List<ReleaseSources> out = new ArrayList<>();
        byRelease.forEach((release, roots) -> out.add(
                new ReleaseSources(release, List.copyOf(roots), includesByRelease.getOrDefault(release, List.of()))));
        return out;
    }

    private static @Nullable Integer release(Xpp3Dom config) {
        return PluginFacts.configuredLevel(config).orElse(null);
    }

    private static List<Xpp3Dom> children(@Nullable Xpp3Dom list) {
        return list == null ? List.of() : List.of(list.getChildren());
    }

    private static List<String> roots(@Nullable Xpp3Dom list, @Nullable Path baseDir) {
        List<String> out = new ArrayList<>();
        if (list == null) return out;
        for (Xpp3Dom child : list.getChildren()) {
            String value = PluginFacts.usable(PluginFacts.text(child));
            if (value != null) out.add(SourceTreePlugins.moduleRelative(value.trim(), baseDir));
        }
        return out;
    }
}
