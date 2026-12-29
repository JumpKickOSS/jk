// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static cc.jumpkick.gradle.GradleExporter.kEsc;
import static cc.jumpkick.gradle.GradleExporter.listOf;

import cc.jumpkick.compat.ExportProcessors;
import cc.jumpkick.compat.ExportProcessors.Runs;
import cc.jumpkick.compat.ExportTarget;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.List;

/** The Java compiles of an exported Gradle project: their level, their arguments, and the processors they run. */
final class GradleCompiles {

    /** The plugin that runs KSP's processors ahead of the Kotlin compile. */
    static final String KSP = "com.google.devtools.ksp";

    private GradleCompiles() {}

    /**
     * The Java level, when the toolchain is a newer JDK, and {@code [java.javac] args}, for each
     * compiler of Java; the tests' own of both when {@code [java.javac.test]} says so.
     */
    static void appendCompile(StringBuilder sb, JkBuild jk, boolean older) {
        Project p = jk.project();
        JavacConfig main = jk.build().javac();
        JavacConfig tests = main.forTests();
        int testRelease = main.testRelease(p.javaRelease());
        boolean apart = !tests.args().equals(main.args()) || testRelease != p.javaRelease();
        if (!apart) {
            appendCompile(sb, jk, "tasks.withType<%s>().configureEach", main.args(), older, p.javaRelease());
            return;
        }
        appendCompile(sb, jk, "tasks.named<%s>(\"compile%s\")", main.args(), older, p.javaRelease());
        appendCompile(
                sb,
                jk,
                "tasks.named<%s>(\"compileTest%s\")",
                tests.args(),
                older || testRelease != p.javaRelease(),
                testRelease);
    }

    private static void appendCompile(
            StringBuilder sb, JkBuild jk, String tasks, List<String> args, boolean older, int release) {
        if (!older && args.isEmpty()) return;
        List<String> languages = new ArrayList<>(List.of("Java"));
        if (jk.project().isGroovy()) languages.add("Groovy");
        if (jk.project().isScala()) languages.add("Scala");
        for (String language : languages) {
            sb.append('\n')
                    .append(tasks.formatted(language + "Compile", language))
                    .append(" {\n");
            if (older && language.equals("Java") && !ExportTarget.sourceTarget(jk)) {
                sb.append("    options.release = ").append(release).append('\n');
            } else if (older) {
                String level = ExportTarget.level(release);
                sb.append("    sourceCompatibility = \"").append(level).append("\"\n");
                sb.append("    targetCompatibility = \"").append(level).append("\"\n");
            }
            if (!args.isEmpty()) {
                sb.append("    options.compilerArgs.addAll(")
                        .append(listOf(args))
                        .append(")\n");
            }
            if (language.equals("Groovy") && args.contains("-parameters")) {
                sb.append("    groovyOptions.isParameters = true\n");
            }
            sb.append("}\n");
        }
    }

    /**
     * The compiles that run what their class path registers, told to: Gradle runs what is on a
     * processor path alone. A processor reads its helpers from the class path too, so the path is
     * all of it, as jars, for a project's classes folder has no registration in it.
     */
    static void appendProcessorSearch(StringBuilder sb, ExportProcessors processors) {
        boolean main = processors.main() == Runs.CLASS_PATH;
        boolean tests = processors.tests() == Runs.CLASS_PATH;
        if (!main && !tests) return;
        sb.append("\n// The annotation processors the class path brings run, as javac ran them before JDK 23.\n");
        sb.append("fun jarsOf(classpath: Configuration) = classpath.incoming.artifactView {\n");
        sb.append("    attributes.attribute(LibraryElements.LIBRARY_ELEMENTS_ATTRIBUTE, ");
        sb.append("objects.named(LibraryElements.JAR))\n}.files\n");
        if (main) {
            sb.append("sourceSets.main { annotationProcessorPath = jarsOf(configurations.compileClasspath.get()) }\n");
        }
        if (tests) {
            sb.append("sourceSets.test {\n    annotationProcessorPath =\n");
            sb.append("        jarsOf(configurations.testCompileClasspath.get()) + sourceSets.main.get().output\n}\n");
        }
    }

    /** Whether the project applies KSP's plugin. */
    static boolean ksp(JkBuild jk, ExportProcessors processors) {
        return processors.ksp(jk, jk.dependencies().of(Scope.PROCESSOR))
                || processors.ksp(jk, ExportProcessors.testPath(jk));
    }

    /**
     * The configurations a declared processor of {@code configuration} goes to. KSP is given every
     * one of a path that holds one of its own, and javac those KSP does not run.
     */
    static List<String> processorConfigurations(
            String configuration, Dependency d, JkBuild jk, ExportProcessors processors) {
        boolean tests = configuration.startsWith("test");
        List<Dependency> path =
                tests ? ExportProcessors.testPath(jk) : jk.dependencies().of(Scope.PROCESSOR);
        List<String> out = new ArrayList<>();
        if (!processors.ksp(jk, d)) out.add(configuration);
        if (processors.ksp(jk, path)) out.add(tests ? "kspTest" : "ksp");
        return out;
    }

    /** {@code [java.build] ksp-options}, each {@code key=value}. */
    static void appendKspOptions(StringBuilder sb, List<String> options) {
        if (options.isEmpty()) return;
        sb.append("\nksp {\n");
        for (String option : options) {
            int eq = option.indexOf('=');
            String key = eq < 0 ? option : option.substring(0, eq);
            sb.append("    arg(\"").append(kEsc(key)).append("\", \"");
            sb.append(kEsc(eq < 0 ? "" : option.substring(eq + 1))).append("\")\n");
        }
        sb.append("}\n");
    }
}
