// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ImportedCompiler;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.stream.Stream;
import org.apache.maven.model.Dependency;
import org.apache.maven.model.DependencyManagement;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * The Groovy and Scala compilers a POM's plugins run, as {@code [java] groovy} and {@code scala}:
 * the version of the language's library among the module's dependencies, which is what those plugins
 * compile with, or the {@code <scalaVersion>} the Scala plugin is given.
 */
final class LanguagePlugins {

    private LanguagePlugins() {}

    static final String GMAVENPLUS = "gmavenplus-plugin";

    static final String SCALA = "scala-maven-plugin";

    /** {@link #SCALA} before 3.0. */
    static final String SCALA_OLD = "maven-scala-plugin";

    /** The goals of {@link #GMAVENPLUS} that compile; the others run scripts and shells. */
    private static final List<String> GROOVY_COMPILES = List.of("compile", "compileTests");

    /** The goals that set a compile up or clean up after it, which jk needs no key for. */
    private static final Set<String> AROUND_A_COMPILE = Set.of(
            "addSources", "addTestSources", "generateStubs", "generateTestStubs", "removeStubs", "removeTestStubs");

    private static final List<String> GROOVY_LIBRARIES = List.of(
            "org.apache.groovy:groovy",
            "org.codehaus.groovy:groovy",
            "org.apache.groovy:groovy-all",
            "org.codehaus.groovy:groovy-all",
            "org.apache.groovy:groovy-bom");

    private static final List<String> SCALA_LIBRARIES =
            List.of("org.scala-lang:scala3-library_3", "org.scala-lang:scala-library");

    /** The Groovy the module compiles with, null when no plugin compiles Groovy. */
    static @Nullable VersionSelector groovy(Model model, ImportReport.Builder report) {
        Optional<Plugin> plugin = PluginFacts.plugin(model, GMAVENPLUS);
        if (plugin.isEmpty()) return null;
        List<String> goals = plugin.get().getExecutions().stream()
                .flatMap(e -> e.getGoals().stream())
                .distinct()
                .toList();
        List<String> others = goals.stream()
                .filter(g -> !GROOVY_COMPILES.contains(g) && !AROUND_A_COMPILE.contains(g))
                .toList();
        if (!others.isEmpty()) {
            report.warning(GMAVENPLUS + " goals " + String.join(", ", others) + ": not imported");
        }
        if (goals.stream().noneMatch(GROOVY_COMPILES::contains)) return null;
        return written(LanguageCompiler.GROOVY, libraryVersion(model, GROOVY_LIBRARIES), report);
    }

    /** The Scala the module compiles with, null without a Scala plugin. */
    static @Nullable VersionSelector scala(Model model, ImportReport.Builder report) {
        Optional<Plugin> plugin = Stream.of(SCALA, SCALA_OLD)
                .flatMap(id -> PluginFacts.plugin(model, id).stream())
                .findFirst();
        if (plugin.isEmpty()) return null;
        String version = PluginFacts.configurations(plugin.get()).stream()
                .map(c -> c.getChild("scalaVersion"))
                .filter(Objects::nonNull)
                .map(Xpp3Dom::getValue)
                .map(PluginFacts::usable)
                .filter(Objects::nonNull)
                .findFirst()
                .orElseGet(() -> libraryVersion(model, SCALA_LIBRARIES));
        return written(LanguageCompiler.SCALA, version, report);
    }

    /** The Groovy and Scala libraries of {@code deps} older than the compilers written for {@code project} move with them. */
    static void raiseLibraries(
            Project project, Map<Scope, List<cc.jumpkick.model.Dependency>> deps, ImportReport.Builder report) {
        if (project.groovy() != null) {
            ImportedCompiler.raiseLibraries(LanguageCompiler.GROOVY, deps, project.groovy(), report);
        }
        if (project.scala() != null) {
            ImportedCompiler.raiseLibraries(LanguageCompiler.SCALA, deps, project.scala(), report);
        }
    }

    private static VersionSelector written(
            LanguageCompiler compiler, @Nullable String version, ImportReport.Builder report) {
        return version == null
                ? ImportedCompiler.unnamed(compiler, report)
                : ImportedCompiler.accepted(compiler, VersionSelector.parse(version), report);
    }

    /** The version of the first of {@code modules} the POM depends on or manages. */
    private static @Nullable String libraryVersion(Model model, List<String> modules) {
        DependencyManagement managed = model.getDependencyManagement();
        for (String module : modules) {
            Optional<String> version = Stream.concat(
                            model.getDependencies().stream(),
                            managed == null ? Stream.empty() : managed.getDependencies().stream())
                    .filter(d -> module.equals(d.getGroupId() + ":" + d.getArtifactId()))
                    .map(Dependency::getVersion)
                    .map(PluginFacts::usable)
                    .filter(Objects::nonNull)
                    .findFirst();
            if (version.isPresent()) return version.get();
        }
        return null;
    }
}
