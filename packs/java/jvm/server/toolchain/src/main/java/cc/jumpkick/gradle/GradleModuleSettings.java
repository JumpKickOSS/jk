// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JavacOptions;
import cc.jumpkick.compat.PortablePaths;
import cc.jumpkick.compat.TestClassPatterns;
import cc.jumpkick.config.JavaRelease;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.TestJvm;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.mvn.NullnessImport;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * What a Gradle project's tasks and publications say about one module beyond its dependencies:
 * the artifact id it publishes under, its javac arguments (Error Prone and NullAway included), its
 * test JVM and its POM metadata.
 */
final class GradleModuleSettings {

    private GradleModuleSettings() {}

    /**
     * The artifact id the build publishes {@code p} under: its one {@code MavenPublication}'s
     * {@code artifactId}, else {@code base.archivesName}, else the project name. Several
     * publications are a row, and the project keeps its archives name.
     */
    static String artifactName(GradleModel.Project p, ImportReport.Builder report) {
        List<String> ids = p.publications().stream()
                .map(GradleModel.Publication::artifactId)
                .filter(id -> !id.isBlank())
                .distinct()
                .toList();
        if (ids.size() == 1) return ids.getFirst();
        if (ids.size() > 1) {
            report.warning(p.path() + " publishes " + ids.size() + " artifacts (" + String.join(", ", ids)
                    + "); kept only the one named after its archives");
        }
        String archives = p.archivesName();
        return archives == null || archives.isBlank() ? p.name() : archives;
    }

    /**
     * {@code compileJava}'s javac arguments as {@code [java.javac] args}, with a {@code [java.javac.test]}
     * table when {@code compileTestJava}'s differ; arguments jk sets itself are left out. An Error
     * Prone plugin argument brings the {@code errorprone} configuration onto the processor path, and
     * NullAway run alone through it becomes {@code [java.nullness]}, as a POM's does. An argument
     * naming a path of this machine or of the checkout is a row: javac runs outside the module's
     * directory, so no spelling of it holds elsewhere. {@code suites}: other source sets are suites
     * that compile with the tests.
     */
    static JkBuild compilerArgs(
            GradleModel.Project p, JkBuild build, boolean suites, PortablePaths paths, ImportReport.Builder local) {
        Set<String> dropped = new LinkedHashSet<>();
        Set<String> own = new LinkedHashSet<>();
        List<String> main = p.mainCompilerArgs() == null
                ? List.of()
                : withoutPaths(ownedByJk(p.mainCompilerArgs(), own), paths, dropped);
        List<String> test = p.testCompilerArgs() == null
                ? main
                : withoutPaths(ownedByJk(p.testCompilerArgs(), own), paths, dropped);
        if (!dropped.isEmpty()) {
            local.warning(
                    "javac arguments " + String.join(" ", dropped)
                            + " name a path on this machine and are not imported; add what the build needs to [java.javac] args");
        }
        if (!own.isEmpty()) {
            local.warning("javac arguments " + String.join(" ", own)
                    + ": not imported; JumpKick reads sources as UTF-8 and gives javac its paths itself");
        }
        if (suites && test.contains("-Werror")) {
            test = test.stream().filter(a -> !a.equals("-Werror")).toList();
            local.warning("compileTestJava's -Werror is not imported: jk compiles the other source sets' suites with"
                    + " the tests, and Gradle held only the tests to it");
        }
        main = unprocessed(main, build);
        test = unprocessed(test, build);
        if (main.isEmpty() && test.isEmpty()) return build;
        JavacConfig javac = main.equals(test)
                ? new JavacConfig(Map.of(), main)
                : new JavacConfig(Map.of(), main, new JavacConfig(Map.of(), test));
        build = build.withBuild(build.build().withJavac(javac));
        boolean errorProne = main.stream().anyMatch(a -> a.startsWith(ERROR_PRONE_PLUGIN))
                || test.stream().anyMatch(a -> a.startsWith(ERROR_PRONE_PLUGIN));
        if (!errorProne) return build;
        List<Dependency> tools = new ArrayList<>();
        for (GradleModel.Configuration c : p.configurations()) {
            if (!c.name().equals("errorprone")) continue;
            for (GradleModel.Dependency d : c.dependencies()) {
                if (!d.kind().equals("module") || d.effectiveVersion().isBlank()) continue;
                tools.add(Dependency.of(d.artifact(), d.module(), VersionSelector.parse(d.effectiveVersion())));
            }
        }
        if (!tools.isEmpty()) {
            EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
            build.dependencies().byScope().forEach(byScope::put);
            List<Dependency> processor = new ArrayList<>(byScope.getOrDefault(Scope.PROCESSOR, List.of()));
            for (Dependency tool : tools) {
                if (processor.stream().noneMatch(d -> d.module().equals(tool.module()))) processor.add(tool);
            }
            byScope.put(Scope.PROCESSOR, processor);
            build = build.withDependencyScopes(byScope);
        }
        return NullnessImport.map(build, local);
    }

    /**
     * {@code args}, with {@code -proc:none} where warnings are errors ({@code -Werror}) and the
     * build declares no processor. Gradle looks for none on the class path; jk does, as javac and
     * Maven do, and the lints of a processor found there (log4j-core's, in junit-pioneer's tests)
     * would fail a compile Gradle's passes.
     */
    private static List<String> unprocessed(List<String> args, JkBuild build) {
        if (!args.contains("-Werror") || args.stream().anyMatch(a -> a.startsWith("-proc:"))) return args;
        if (args.stream().anyMatch(a -> a.startsWith("-Xplugin:"))) return args;
        for (Scope scope : List.of(Scope.PROCESSOR, Scope.TEST_PROCESSOR)) {
            if (!build.dependencies().byScope().getOrDefault(scope, List.of()).isEmpty()) return args;
        }
        List<String> out = new ArrayList<>(args);
        out.add("-proc:none");
        return out;
    }

    private static final String ERROR_PRONE_PLUGIN = "-Xplugin:ErrorProne";

    /** Arguments that take the next one as their value, and that jk passes itself. */
    private static final Set<String> JK_OWNED_WITH_VALUE = Set.of(
            "--release",
            "-source",
            "--source",
            "-target",
            "--target",
            "-encoding",
            "-d",
            "-s",
            "-h",
            "-classpath",
            "-cp",
            "--class-path",
            "-processorpath",
            "--processor-path",
            "--module-path",
            "-p",
            "--processor-module-path",
            "-sourcepath",
            "--source-path");

    /** Of {@link #JK_OWNED_WITH_VALUE}, those that say something Gradle would not by itself. */
    private static final Set<String> SAYS_MORE = Set.of(
            "-encoding",
            "-processorpath",
            "--processor-path",
            "--processor-module-path",
            "-sourcepath",
            "--source-path");

    /**
     * {@code args} without what jk sets itself: the level, the encoding, the paths and output
     * directories. Those a build has a reason to write go to {@code dropped}.
     */
    static List<String> ownedByJk(List<String> args, Set<String> dropped) {
        List<String> out = new ArrayList<>();
        for (List<String> option : JavacOptions.options(args)) {
            String name = option.getFirst();
            if (JK_OWNED_WITH_VALUE.contains(name)) {
                if (SAYS_MORE.contains(name) && !"UTF-8".equalsIgnoreCase(option.getLast())) dropped.add(name);
            } else if (!name.startsWith("--release=")) {
                out.addAll(option);
            }
        }
        return out;
    }

    /** {@code args} without those that name a path of this machine, which go to {@code dropped}. */
    private static List<String> withoutPaths(List<String> args, PortablePaths paths, Set<String> dropped) {
        List<String> out = new ArrayList<>();
        for (int i = 0; i < args.size(); i++) {
            String arg = args.get(i);
            // An option and its value may be two arguments.
            boolean pair = arg.equals("--patch-module") && i + 1 < args.size();
            String said = pair ? arg + " " + args.get(++i) : arg;
            if (!said.equals(paths.portable(said))) dropped.add(said);
            else if (pair) out.addAll(List.of(arg, args.get(i)));
            else out.add(arg);
        }
        return out;
    }

    /** JVM options whose value is files the JVM loads. */
    private static final List<String> LOADS_FILES = List.of(
            "-javaagent:",
            "-agentpath:",
            "-Xbootclasspath",
            "--patch-module",
            "--module-path",
            "--upgrade-module-path",
            "@");

    /** Whether the JVM loads {@code arg}'s file from {@code buildDir}, where only Gradle's own build puts one. */
    private static boolean loadsGradleOutput(String arg, String buildDir) {
        return LOADS_FILES.stream().anyMatch(arg::startsWith)
                && Pattern.compile("(?:^@?|[=:;])" + Pattern.quote(buildDir) + "(?:[/\\\\]|[=:;]|$)")
                        .matcher(arg)
                        .find();
    }

    /**
     * {@code applicationDefaultJvmArgs} as {@code [java.application] jvm-args}: a path in the checkout from the
     * module's directory, with a row, for the program starts in the caller's; and a row for one with any other
     * path of this machine.
     */
    static List<String> applicationJvmArgs(GradleModel.Project p, PortablePaths paths, ImportReport.Builder report) {
        List<String> args = new ArrayList<>();
        List<String> machine = new ArrayList<>();
        List<String> relative = new ArrayList<>();
        for (String arg : p.jvmArgs()) {
            String portable = paths.portable(arg);
            if (portable == null) machine.add(arg);
            else args.add(portable);
            if (portable != null && !portable.equals(arg)) relative.add(portable);
        }
        if (!machine.isEmpty()) {
            report.warning("applicationDefaultJvmArgs " + String.join(" ", machine)
                    + " name a path on this machine and are not imported; add what the program needs to"
                    + " [java.application] jvm-args");
        }
        if (!relative.isEmpty()) {
            report.warning("applicationDefaultJvmArgs " + String.join(" ", relative)
                    + ": written from the module's directory; start the program there, for its paths are read from"
                    + " where jk run is called");
        }
        return args;
    }

    /**
     * The {@code test} task's JVM arguments, system properties and {@code forkEvery} as {@code
     * [java.test] jvm-args}, {@code system-properties} and {@code classes-per-jvm} (as Surefire's {@code
     * reuseForks = false} maps). Gradle has evaluated them, so a path in the checkout is absolute: it
     * is written from the module's directory, and a value with any other path of this machine is a
     * row, as is an option that loads what Gradle's build wrote. The JaCoCo agent is jk's own to add.
     */
    static JkBuild testJvm(GradleModel.Project p, JkBuild build, PortablePaths paths, ImportReport.Builder report) {
        GradleModel.TestTask test = p.test();
        if (test == null) return build;
        Map<String, String> properties = new TreeMap<>();
        new TreeMap<>(test.systemProperties()).forEach((name, value) -> {
            String portable = paths.portable(value);
            if (portable != null) properties.put(name, portable);
            else
                report.warning("the test task's system property " + name + " names a path on this machine and is not"
                        + " imported; set it in [java.test] system-properties if the tests need it");
        });
        List<String> args = new ArrayList<>();
        List<String> machine = new ArrayList<>();
        List<String> output = new ArrayList<>();
        for (List<String> given : List.of(test.jvmArgs(), test.machineJvmArgs())) {
            for (String arg : given) {
                if (arg.startsWith("-javaagent:") && arg.contains("jacoco")) continue;
                String portable = paths.portable(arg);
                // What an argument provider names outside the checkout is a file Gradle fetched or made.
                if (portable == null || given == test.machineJvmArgs() && portable.equals(arg)) machine.add(arg);
                else if (loadsGradleOutput(portable, p.buildDir())) output.add(portable);
                else args.add(portable);
            }
        }
        if (!machine.isEmpty()) {
            report.warning("the test task's JVM arguments " + String.join(" ", machine)
                    + " name a path on this machine and are not imported; add what the tests need to"
                    + " [java.test] jvm-args");
        }
        if (!output.isEmpty()) {
            report.warning("the test task's JVM arguments " + String.join(" ", output)
                    + " load what Gradle's build wrote and are not imported; jk puts the module's own classes on the"
                    + " test JVM");
        }
        if (args.isEmpty() && properties.isEmpty() && test.forkEvery() == 0) return build;
        TestJvm jvm = new TestJvm(args, properties).withClassesPerJvm(test.forkEvery());
        return build.withBuild(build.build().withTestJvm(jvm));
    }

    /**
     * The {@code test} task's class selection and classpath: its {@code include} patterns as {@code
     * [java.test] include-classes}, its {@code exclude} patterns as {@code exclude-classes} (beside what
     * the build already excludes), and a classpath holding the project's jar in place of its classes
     * ({@code java-test-fixtures}) as {@code on-jar}. A pattern jk's class syntax cannot spell is a
     * row; an include it cannot spell leaves every class runnable. Gradle reads every
     * class file, so a static nested class with tests runs as a class of its own: {@code
     * nested-classes}, in every module with test sources.
     */
    static JkBuild testScan(GradleModel.Project p, boolean tests, JkBuild build, ImportReport.Builder report) {
        GradleModel.TestTask test = p.test();
        if (test != null && !test.filters().isEmpty()) {
            report.warning("test filter " + String.join(", ", test.filters())
                    + ": not imported; select classes with [java.test] include-classes and exclude-classes");
        }
        if (test == null
                || !tests && test.includes().isEmpty() && test.excludes().isEmpty() && !test.readsJar()) {
            return build;
        }
        List<String> include = new ArrayList<>();
        List<String> unmapped = new ArrayList<>();
        boolean every = false;
        for (String pattern : test.includes()) {
            String mapped = TestClassPatterns.ant(pattern);
            if (mapped == null) unmapped.add(pattern);
            else if (mapped.equals("*")) every = true;
            else if (!include.contains(mapped)) include.add(mapped);
        }
        if (!unmapped.isEmpty()) {
            report.warning("test include " + String.join(", ", unmapped)
                    + ": not imported; JumpKick runs every test class. Filter with [java.test] include-classes");
        }
        if (every || !unmapped.isEmpty()) include.clear();
        List<String> exclude = new ArrayList<>(build.build().testExcludeClasses());
        List<String> unmappedExcludes = new ArrayList<>();
        for (String pattern : test.excludes()) {
            String mapped = TestClassPatterns.ant(pattern);
            if (mapped == null) unmappedExcludes.add(pattern);
            else if (!exclude.contains(mapped)) exclude.add(mapped);
        }
        if (!unmappedExcludes.isEmpty()) {
            report.warning("test exclude " + String.join(", ", unmappedExcludes)
                    + ": not imported; add the classes to [java.test] exclude-classes");
        }
        BuildBlock block = build.build()
                .withTestScan(new BuildBlock.TestScan(include, tests, test.readsJar()))
                .withTestExcludeClasses(exclude);
        return build.withBuild(block);
    }

    /**
     * The {@code main} and {@code test} source sets' Java {@code include}/{@code exclude} patterns as
     * {@code [java.build] include-src}/{@code exclude-src} and {@code [java.test] include-src}/{@code
     * exclude-src}: which sources compile, over a file's path under its root, as Gradle filters them.
     */
    static JkBuild sourceGlobs(GradleModel.Project p, JkBuild build) {
        List<String> include = List.of();
        List<String> exclude = List.of();
        List<String> testInclude = List.of();
        List<String> testExclude = List.of();
        for (GradleModel.SourceSet s : p.sourceSets()) {
            if ("main".equals(s.name())) {
                include = s.includes();
                exclude = s.excludes();
            } else if ("test".equals(s.name())) {
                testInclude = s.includes();
                testExclude = s.excludes();
            }
        }
        if (include.isEmpty() && exclude.isEmpty() && testInclude.isEmpty() && testExclude.isEmpty()) return build;
        BuildBlock block = build.build().withSourceGlobs(new BuildBlock.SourceGlobs(include, exclude, testInclude));
        if (!testExclude.isEmpty()) block = block.withTestExcludeSrc(testExclude);
        return build.withBuild(block);
    }

    /** The {@code jar} task's excludes as {@code [java.jar] exclude}. */
    static JkBuild jarExcludes(GradleModel.Project p, JkBuild build) {
        if (p.jarExcludes().isEmpty()) return build;
        return build.withBuild(build.build().withJarExclude(p.jarExcludes()));
    }

    /** The one publication's POM description; null with none or several. */
    static @Nullable String pomDescription(GradleModel.Project p) {
        return p.publications().size() == 1 ? p.publications().getFirst().pomDescription() : null;
    }

    /** The one publication's POM name and url as {@code [publish]}. */
    static JkBuild publication(GradleModel.Project p, JkBuild build) {
        if (p.publications().size() != 1) return build;
        GradleModel.Publication pub = p.publications().getFirst();
        if (pub.pomName() == null && pub.pomUrl() == null) return build;
        return build.withPublish(new PomMetadata(
                pub.pomName(),
                null,
                pub.pomUrl(),
                List.of(),
                List.of(),
                null,
                null,
                true,
                null,
                false,
                true,
                true,
                false));
    }

    /**
     * A row when the module declares JSpecify and marks a package {@code @NullMarked} but runs no
     * null checker: {@code [java.nullness] include = []} checks exactly the marked code.
     */
    static void suggestNullness(GradleModel.Project p, Path dir, JkBuild build, ImportReport.Builder local) {
        if (build.build().nullness() != null) return;
        boolean jspecify = build.dependencies().byScope().values().stream()
                .flatMap(List::stream)
                .anyMatch(d -> "org.jspecify:jspecify".equals(d.module()));
        if (!jspecify || !marksNullMarked(p, dir)) return;
        local.warning("@NullMarked code but no null checker; add [java.nullness] include = [] to check it");
    }

    /** Whether a {@code package-info.java} under the project's main Java roots says {@code @NullMarked}. */
    private static boolean marksNullMarked(GradleModel.Project p, Path dir) {
        List<Path> roots = new ArrayList<>();
        for (GradleModel.SourceSet s : p.sourceSets()) {
            if (s.name().equals("main")) s.java().forEach(r -> roots.add(dir.resolve(r)));
        }
        if (roots.isEmpty()) roots.add(dir.resolve("src/main/java"));
        for (Path root : roots) {
            if (!Files.isDirectory(root)) continue;
            try {
                if (PathUtil.anyRegularFile(
                        root,
                        d -> false,
                        f -> f.getFileName().toString().equals("package-info.java") && saysNullMarked(f))) {
                    return true;
                }
            } catch (IOException e) {
                return false;
            }
        }
        return false;
    }

    private static boolean saysNullMarked(Path packageInfo) {
        try {
            return Files.readString(packageInfo).contains("@NullMarked");
        } catch (IOException e) {
            return false;
        }
    }

    /**
     * A row for a {@code java.toolchain} below jk's floor: Gradle runs the tests on it, jk on 17 or
     * later, where the JDK's internals are closed to reflection (hoplite's kotest {@code
     * withEnvironment} relied on JDK 11's permissive access).
     */
    static void reportOldToolchain(GradleModel.Project p, ImportReport.Builder local) {
        if (p.java() == null || p.java().toolchain() <= 0 || p.java().toolchain() >= JavaRelease.FLOOR) return;
        local.warning("java toolchain " + p.java().toolchain() + " runs Gradle's tests; jk runs them on JDK "
                + JavaRelease.FLOOR + " or later, where reflection into the JDK needs --add-opens in"
                + " [java.test] jvm-args");
    }
}
