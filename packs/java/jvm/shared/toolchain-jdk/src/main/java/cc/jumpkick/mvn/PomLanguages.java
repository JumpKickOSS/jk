// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static cc.jumpkick.compat.ExportTarget.MAVEN;
import static cc.jumpkick.mvn.PomExporter.element;

import cc.jumpkick.compat.ExportKotlin;
import cc.jumpkick.compat.ExportTarget;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.pom.PomXml;
import java.util.List;
import java.util.Objects;

/** The compilers beside javac in an exported POM: a plugin each for Kotlin, Groovy and Scala. */
final class PomLanguages {

    private static final String GMAVENPLUS_PLUGIN = "5.1.0"; // org.codehaus.gmavenplus:gmavenplus-plugin
    private static final String SCALA_PLUGIN = "4.10.3"; // net.alchim31.maven:scala-maven-plugin

    private PomLanguages() {}

    /** The plugin of each language {@code jk} names. */
    static void append(StringBuilder sb, JkBuild jk, boolean simple, ImportReport.Builder report) {
        Project p = jk.project();
        if (p.kotlin() != null) kotlin(sb, p, ExportKotlin.of(jk), simple, report);
        if (p.isGroovy()) groovy(sb, p, jk.build().javac().args().contains("-parameters"), simple);
        VersionSelector scala = p.scala();
        if (scala != null) scala(sb, MAVEN.version(scala, "scala", report));
    }

    /**
     * Groovy around javac: stubs of its classes for the Java sources, then the classes themselves,
     * by the Groovy among the module's dependencies.
     */
    private static void groovy(StringBuilder sb, Project p, boolean parameters, boolean simple) {
        open(sb, "org.codehaus.gmavenplus", "gmavenplus-plugin", GMAVENPLUS_PLUGIN);
        sb.append("        <executions>\n          <execution>\n            <goals>\n");
        for (String goal : List.of(
                "addSources",
                "addTestSources",
                "generateStubs",
                "compile",
                "generateTestStubs",
                "compileTests",
                "removeStubs",
                "removeTestStubs")) {
            element(sb, "              ", "goal", goal);
        }
        sb.append("            </goals>\n          </execution>\n        </executions>\n");
        sb.append("        <configuration>\n");
        element(sb, "          ", "targetBytecode", ExportTarget.level(p.javaRelease()));
        if (parameters) element(sb, "          ", "parameters", "true");
        if (simple) {
            groovySources(sb, "sources", "source", "src");
            groovySources(sb, "testSources", "testSource", "test/src");
        }
        sb.append("        </configuration>\n      </plugin>\n");
    }

    private static void groovySources(StringBuilder sb, String list, String item, String dir) {
        sb.append("          <")
                .append(list)
                .append(">\n            <")
                .append(item)
                .append(">\n");
        element(sb, "              ", "directory", dir);
        sb.append("              <includes><include>**/*.groovy</include></includes>\n");
        sb.append("            </")
                .append(item)
                .append(">\n          </")
                .append(list)
                .append(">\n");
    }

    /** The Scala compiler ahead of javac, reading the Java sources beside its own. */
    private static void scala(StringBuilder sb, String version) {
        open(sb, "net.alchim31.maven", "scala-maven-plugin", SCALA_PLUGIN);
        sb.append("        <executions>\n");
        scalaExecution(sb, "compile", "process-resources");
        scalaExecution(sb, "testCompile", "process-test-resources");
        sb.append("        </executions>\n        <configuration>\n");
        element(sb, "          ", "scalaVersion", version);
        sb.append("        </configuration>\n      </plugin>\n");
    }

    private static void scalaExecution(StringBuilder sb, String goal, String phase) {
        sb.append("          <execution>\n");
        element(sb, "            ", "id", "scala-" + goal);
        element(sb, "            ", "phase", phase);
        sb.append("            <goals><goal>").append(goal).append("</goal></goals>\n");
        sb.append("          </execution>\n");
    }

    private static void open(StringBuilder sb, String group, String artifact, String version) {
        sb.append("      <plugin>\n");
        element(sb, "        ", "groupId", group);
        element(sb, "        ", "artifactId", artifact);
        element(sb, "        ", "version", version);
    }

    /**
     * The Kotlin compiler ahead of javac (its phases come before {@code compile} and {@code
     * test-compile}), reading the Java sources beside its own, for the module's Java level.
     */
    private static void kotlin(
            StringBuilder sb, Project p, ExportKotlin kotlinc, boolean simple, ImportReport.Builder report) {
        String ver = MAVEN.version(Objects.requireNonNull(p.kotlin()), "kotlin", report);
        sb.append("      <plugin>\n");
        sb.append("        <groupId>org.jetbrains.kotlin</groupId>\n");
        sb.append("        <artifactId>kotlin-maven-plugin</artifactId>\n");
        sb.append("        <version>").append(PomXml.escape(ver)).append("</version>\n");
        sb.append("        <executions>\n");
        kotlinExecution(sb, "compile", "process-sources", simple ? List.of("src") : dirs("main"));
        kotlinExecution(sb, "test-compile", "process-test-sources", simple ? List.of("test/src") : dirs("test"));
        sb.append("        </executions>\n");
        sb.append("        <configuration>\n");
        element(sb, "          ", "jvmTarget", ExportTarget.level(p.javaRelease()));
        if (kotlinc.javaParameters()) element(sb, "          ", "javaParameters", "true");
        if (!kotlinc.args().isEmpty()) {
            sb.append("          <args>\n");
            for (String arg : kotlinc.args()) element(sb, "            ", "arg", arg);
            sb.append("          </args>\n");
        }
        if (!kotlinc.plugins().isEmpty()) {
            sb.append("          <compilerPlugins>\n");
            for (ExportKotlin.Plugin plugin : kotlinc.plugins()) element(sb, "            ", "plugin", plugin.maven());
            sb.append("          </compilerPlugins>\n");
        }
        sb.append("        </configuration>\n");
        if (!kotlinc.plugins().isEmpty()) {
            sb.append("        <dependencies>\n");
            for (ExportKotlin.Plugin plugin : kotlinc.plugins()) {
                sb.append("          <dependency>\n");
                element(sb, "            ", "groupId", "org.jetbrains.kotlin");
                element(sb, "            ", "artifactId", plugin.mavenArtifact());
                element(sb, "            ", "version", ver);
                sb.append("          </dependency>\n");
            }
            sb.append("        </dependencies>\n");
        }
        sb.append("      </plugin>\n");
    }

    private static List<String> dirs(String set) {
        return List.of("src/" + set + "/kotlin", "src/" + set + "/java");
    }

    private static void kotlinExecution(StringBuilder sb, String goal, String phase, List<String> dirs) {
        sb.append("          <execution>\n            <id>").append(goal).append("</id>\n");
        sb.append("            <phase>").append(phase).append("</phase>\n");
        sb.append("            <goals><goal>").append(goal).append("</goal></goals>\n");
        sb.append("            <configuration>\n              <sourceDirs>\n");
        for (String dir : dirs) {
            sb.append("                <sourceDir>").append(dir).append("</sourceDir>\n");
        }
        sb.append("              </sourceDirs>\n            </configuration>\n");
        sb.append("          </execution>\n");
    }
}
