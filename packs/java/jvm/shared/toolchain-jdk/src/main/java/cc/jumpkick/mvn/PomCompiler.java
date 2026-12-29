// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static cc.jumpkick.compat.ExportTarget.MAVEN;
import static cc.jumpkick.mvn.PomExporter.element;

import cc.jumpkick.compat.ExportProcessors;
import cc.jumpkick.compat.ExportProcessors.Runs;
import cc.jumpkick.compat.ExportTarget;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.pom.PomXml;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The compiler plugin of an exported POM, at a pinned version that reads {@code <release>}, and what
 * its two compiles run of annotation processors.
 *
 * <p>{@code [java.processor-dependencies]} are the plugin's own {@code <annotationProcessorPaths>},
 * which reach both compiles. The tests' compile has an execution of its own where it differs: its
 * paths replace the plugin's with the shared list and its own, or with its own alone under {@code
 * inherit = false}. An empty list leaves it to its class path, as jk's does then.
 *
 * <p>With no paths javac searches the class path, as jk does, below JDK 23; from there on it is asked
 * to by {@code <proc>full</proc>}, which an older javac refuses. So that is a property: of the POM
 * when it names a JDK of 23 or later, and of a profile for such a JDK when it names none.
 */
final class PomCompiler {

    private static final String PLUGIN = "3.16.0"; // org.apache.maven.plugins:maven-compiler-plugin
    private static final String PROC = "maven.compiler.proc";
    private static final String OVERRIDE = " combine.self=\"override\"";

    private final JkBuild jk;
    private final ExportProcessors processors;
    private final Map<String, String> locked;
    private final ImportReport.Builder report;
    private final JavacConfig main;
    private final JavacConfig tests;

    PomCompiler(JkBuild jk, ExportProcessors processors, Map<String, String> locked, ImportReport.Builder report) {
        this.jk = jk;
        this.processors = processors;
        this.locked = locked;
        this.report = report;
        this.main = jk.build().javac();
        this.tests = main.forTests();
    }

    /** Whether a compile searches its class path, which JDK 23's javac does when asked to. */
    private boolean searches() {
        return !jk.isWorkspaceRoot() && (mainSearches() || processors.tests() == Runs.CLASS_PATH);
    }

    /**
     * A module that registers a processor of its own has the registration among its classes, where
     * javac would look for the class it is about to compile: its paths are written.
     */
    private boolean mainSearches() {
        return processors.main() == Runs.CLASS_PATH && !processors.own();
    }

    /** The JDK the POM names, 0 for none. */
    private int jdk() {
        Project p = jk.project();
        if (p.jdk() == null || p.jdk().isBlank()) return 0;
        return p.jdkMajor() > 0 ? p.jdkMajor() : p.javaRelease();
    }

    /** The property that has a JDK of 23 or later search, when the POM names such a JDK. */
    void appendProperty(StringBuilder sb) {
        if (searches() && jdk() >= ExportProcessors.ASKS) element(sb, "    ", PROC, "full");
    }

    /** That property for whichever JDK runs Maven, when the POM names none. */
    void appendProfile(StringBuilder sb) {
        if (!searches() || jdk() != 0) return;
        sb.append("\n  <profiles>\n");
        sb.append("    <!-- From JDK 23 on javac runs the processors of the class path only when it is told to. -->\n");
        sb.append("    <profile>\n      <id>class-path-processors</id>\n");
        sb.append("      <activation><jdk>[").append(ExportProcessors.ASKS).append(",)</jdk></activation>\n");
        sb.append("      <properties>\n");
        element(sb, "        ", PROC, "full");
        sb.append("      </properties>\n    </profile>\n  </profiles>\n");
    }

    void appendPlugin(StringBuilder sb) {
        Project p = jk.project();
        boolean sourceTarget = ExportTarget.sourceTarget(jk);
        String mainProc = proc(main, processors.main() == Runs.NOTHING && processors.own());
        String testProc = proc(tests, false);
        sb.append("      <plugin>\n");
        element(sb, "        ", "groupId", "org.apache.maven.plugins");
        element(sb, "        ", "artifactId", "maven-compiler-plugin");
        element(sb, "        ", "version", PLUGIN);
        sb.append("        <configuration>\n");
        PomExporter.appendLevel(sb, "          ", "", sourceTarget, p.javaRelease());
        if (!main.args().isEmpty()) appendArgs(sb, "          ", "", main.args());
        if (mainProc.equals(testProc) && !mainProc.isEmpty()) element(sb, "          ", "proc", mainProc);
        List<Dependency> shared = mainPaths();
        if (!shared.isEmpty()) appendPaths(sb, shared, "          ", "");
        if (!shared.isEmpty() || !ExportProcessors.testPath(jk).isEmpty()) {
            // What a processor brings is at the managed version too, as on the class path.
            element(sb, "          ", "annotationProcessorPathsUseDepMgmt", "true");
        }
        sb.append("        </configuration>\n");
        StringBuilder executions = new StringBuilder();
        if (!mainProc.equals(testProc) && !mainProc.isEmpty()) {
            StringBuilder own = new StringBuilder();
            element(own, "              ", "proc", mainProc);
            appendExecution(executions, "compile", own);
        }
        appendExecution(executions, "testCompile", testConfiguration(sourceTarget, shared, mainProc, testProc));
        if (!executions.isEmpty()) {
            sb.append("        <executions>\n").append(executions).append("        </executions>\n");
        }
        sb.append("      </plugin>\n");
    }

    /** What the tests' compile has other than the plugin's configuration; empty when that is all of it. */
    private StringBuilder testConfiguration(
            boolean sourceTarget, List<Dependency> shared, String mainProc, String testProc) {
        String indent = "              ";
        StringBuilder own = new StringBuilder();
        int release = main.testRelease(jk.project().javaRelease());
        if (release != jk.project().javaRelease()) {
            String level = ExportTarget.level(release);
            if (!sourceTarget) {
                element(own, indent, "testRelease", String.valueOf(release));
            } else {
                element(own, indent, "testSource", level);
                element(own, indent, "testTarget", level);
            }
        }
        if (!ExportProcessors.withoutProc(tests.args()).equals(ExportProcessors.withoutProc(main.args()))) {
            appendArgs(own, indent, OVERRIDE, tests.args());
        }
        if (!mainProc.equals(testProc) && !testProc.isEmpty()) element(own, indent, "proc", testProc);
        List<Dependency> paths = ExportProcessors.testPath(jk);
        if (!paths.equals(shared)) appendPaths(own, paths, indent, OVERRIDE);
        return own;
    }

    private static void appendExecution(StringBuilder sb, String goal, StringBuilder configuration) {
        if (configuration.isEmpty()) return;
        sb.append("          <execution>\n");
        sb.append("            <id>default-").append(goal).append("</id>\n");
        sb.append("            <goals><goal>").append(goal).append("</goal></goals>\n");
        sb.append("            <configuration>\n").append(configuration).append("            </configuration>\n");
        sb.append("          </execution>\n");
    }

    /** The {@code <proc>} of a compile: its arguments' own, or none where it must not look for one. */
    private static String proc(JavacConfig javac, boolean none) {
        String said = ExportProcessors.proc(javac.args());
        return said.isEmpty() && none ? "none" : said;
    }

    /** {@code args} less {@code -proc:}, which {@code <proc>} says: javac takes the two together for a mistake. */
    private static void appendArgs(StringBuilder sb, String indent, String attribute, List<String> args) {
        List<String> written = ExportProcessors.withoutProc(args);
        if (written.isEmpty() && attribute.isEmpty()) return;
        sb.append(indent).append("<compilerArgs").append(attribute).append(">\n");
        for (String arg : written) element(sb, indent + "  ", "arg", arg);
        sb.append(indent).append("</compilerArgs>\n");
    }

    private List<Dependency> mainPaths() {
        JkBuild.Dependencies deps = jk.dependencies();
        if (processors.main() != Runs.CLASS_PATH || !processors.own()) return deps.of(Scope.PROCESSOR);
        List<Dependency> compile = new ArrayList<>();
        for (Scope s : List.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED)) compile.addAll(deps.of(s));
        return compile;
    }

    /** One {@code <path>} per processor; {@code attribute} may have the list replace the plugin's own. */
    private void appendPaths(StringBuilder sb, List<Dependency> paths, String indent, String attribute) {
        sb.append(indent).append("<annotationProcessorPaths").append(attribute).append(">\n");
        String in = indent + "    ";
        for (Dependency d : paths) {
            if (MAVEN.dropped(d, report)) continue;
            sb.append(indent).append("  <path>\n");
            element(sb, in, "groupId", d.group());
            element(sb, in, "artifactId", d.name());
            element(sb, in, "version", MAVEN.version(d, locked, report));
            String classifier = classifier(d);
            if (classifier != null) element(sb, in, "classifier", classifier);
            PomXml.appendExclusions(sb, d.exclusions(), in);
            sb.append(indent).append("  </path>\n");
        }
        sb.append(indent).append("</annotationProcessorPaths>\n");
    }

    private static @Nullable String classifier(Dependency d) {
        if (d.isTestsKind()) return PackageId.TESTS_CLASSIFIER;
        String classifier = d.classifier();
        return classifier == null || classifier.isBlank() ? null : classifier;
    }
}
