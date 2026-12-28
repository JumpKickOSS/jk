// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.UnmappedGenerators;
import java.util.LinkedHashSet;
import java.util.Set;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.jspecify.annotations.Nullable;

/**
 * The Maven plugins that generate Java sources before the compile and that no import rule maps. A
 * plugin's default phase is in its own jar, which an import does not fetch, so the common
 * generators are named here; the plugins that run anything ({@code exec}, {@code antrun}) are
 * generators where the POM binds them to a phase that generates sources.
 */
final class SourceGenerators {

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

    private SourceGenerators() {}

    /** The row for {@code plugin} when it generates sources, its goals named; null when it does not. */
    static ImportReport.@Nullable Issue row(Plugin plugin) {
        String artifact = plugin.getArtifactId();
        boolean generator = GENERATORS.contains(artifact);
        if (!generator && !RUNNERS.contains(artifact)) return null;
        Set<String> goals = new LinkedHashSet<>();
        boolean tests = true;
        for (PluginExecution execution : plugin.getExecutions()) {
            String phase = execution.getPhase() == null ? "" : execution.getPhase();
            if (execution.getGoals().isEmpty() || phase.equals("none")) continue;
            boolean bound = phase.equals("generate-sources") || phase.equals("generate-test-sources");
            if (!generator && !bound) continue;
            goals.addAll(execution.getGoals());
            tests &= phase.contains("test")
                    || execution.getGoals().stream().allMatch(g -> g.startsWith("test") || g.endsWith("-test"));
        }
        if (goals.isEmpty()) return null;
        String who = artifact + " (" + String.join(", ", goals) + ")";
        if (generator)
            return new ImportReport.Issue(ImportReport.Severity.ERROR, UnmappedGenerators.row(who, false, tests, null));
        return new ImportReport.Issue(
                ImportReport.Severity.WARNING,
                who + " runs where Maven generates sources, and jk does not import it: if "
                        + (tests ? "the tests compile" : "the main classes compile")
                        + " with what it writes, name its command-line tool in a [java.generate.<name>] table"
                        + " (docs/user/java/plugins.md) or keep the generated sources in the tree");
    }
}
