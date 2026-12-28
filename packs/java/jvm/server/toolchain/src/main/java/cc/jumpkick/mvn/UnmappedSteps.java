// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.UnmappedGenerators;
import java.util.LinkedHashSet;
import java.util.Set;
import java.util.function.Predicate;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.jspecify.annotations.Nullable;

/**
 * The Maven plugins that no import rule maps and that a build may not do without: those that
 * generate Java sources before the compile, and those that change the classes after it. A plugin's
 * default phase is in its own jar, which an import does not fetch, so the common ones are named here;
 * the plugins that run anything ({@code exec}, {@code antrun}) are taken by the phase the POM binds
 * them to.
 */
final class UnmappedSteps {

    private static final Set<String> GENERATORS = Set.of(
            "javacc-maven-plugin",
            "ph-javacc-maven-plugin",
            "parser-generator-cc-maven-plugin",
            "jflex-maven-plugin",
            "maven-jflex-plugin",
            "cup-maven-plugin",
            "sablecc-maven-plugin",
            "antlr3-maven-plugin",
            "antlr-maven-plugin",
            "modello-maven-plugin",
            "jaxws-maven-plugin",
            "cxf-codegen-plugin",
            "axis2-wsdl2code-maven-plugin",
            "xmlbeans-maven-plugin",
            "maven-thrift-plugin",
            "thrift-maven-plugin",
            "swagger-codegen-maven-plugin",
            "apt-maven-plugin",
            "xtend-maven-plugin",
            "fmpp-maven-plugin");

    private static final Set<String> RUNNERS =
            Set.of("exec-maven-plugin", "maven-antrun-plugin", "groovy-maven-plugin");

    /** Plugins that rewrite compiled classes. */
    private static final Set<String> WEAVERS = Set.of(
            "aspectj-maven-plugin", "byte-buddy-maven-plugin", "openjpa-maven-plugin", "datanucleus-maven-plugin");

    private static final Set<String> SOURCE_PHASES = Set.of("generate-sources", "generate-test-sources");
    private static final Set<String> CLASS_PHASES =
            Set.of("compile", "process-classes", "test-compile", "process-test-classes");

    private UnmappedSteps() {}

    /** The row for {@code plugin} when its executions are such steps, its goals named; null when none is. */
    static ImportReport.@Nullable Issue row(Plugin plugin) {
        String artifact = plugin.getArtifactId();
        if (GENERATORS.contains(artifact)) {
            Bound all = bound(plugin, phase -> true);
            return all == null
                    ? null
                    : new ImportReport.Issue(
                            ImportReport.Severity.ERROR, UnmappedGenerators.row(all.who(), false, all.tests(), null));
        }
        if (RUNNERS.contains(artifact)) {
            Bound sources = bound(plugin, SOURCE_PHASES::contains);
            if (sources != null)
                return warning(sources.who() + " runs where Maven generates sources, and jk does not import it: if "
                        + (sources.tests() ? "the tests compile" : "the main classes compile")
                        + " with what it writes, name its command-line tool in a [java.generate.<name>] table"
                        + " (docs/user/java/plugins.md) or keep the generated sources in the tree");
        }
        Bound classes = WEAVERS.contains(artifact)
                ? bound(plugin, phase -> true)
                : RUNNERS.contains(artifact) ? bound(plugin, CLASS_PHASES::contains) : null;
        if (classes == null) return null;
        return warning(classes.who() + " runs after the compile, and jk does not import it: the "
                + (classes.tests() ? "tests" : "tests and the jar")
                + " get the classes as the compiler wrote them. If it changes or adds classes, they fail without it:"
                + " name its command-line tool in a [java.transform.<name>] table (docs/user/java/plugins.md) or"
                + " build with jk mvn");
    }

    private static ImportReport.Issue warning(String message) {
        return new ImportReport.Issue(ImportReport.Severity.WARNING, message);
    }

    /** A plugin and its goals, and whether all of them are the tests'. */
    private record Bound(String who, boolean tests) {}

    /** What {@code plugin} runs in the phases {@code in} holds, a goal's default phase being the empty one. */
    private static @Nullable Bound bound(Plugin plugin, Predicate<String> in) {
        Set<String> goals = new LinkedHashSet<>();
        boolean tests = true;
        for (PluginExecution execution : plugin.getExecutions()) {
            String phase = execution.getPhase() == null ? "" : execution.getPhase();
            if (execution.getGoals().isEmpty() || phase.equals("none") || !in.test(phase)) continue;
            goals.addAll(execution.getGoals());
            tests &= phase.contains("test")
                    || execution.getGoals().stream().allMatch(g -> g.startsWith("test") || g.endsWith("-test"));
        }
        return goals.isEmpty()
                ? null
                : new Bound(plugin.getArtifactId() + " (" + String.join(", ", goals) + ")", tests);
    }
}
