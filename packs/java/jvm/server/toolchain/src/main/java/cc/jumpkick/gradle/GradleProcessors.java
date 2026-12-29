// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.ImportedJavac;
import cc.jumpkick.compat.ImportedKotlin;
import cc.jumpkick.layout.Languages;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.BiConsumer;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * The annotation processors of one Gradle project. Gradle runs what the {@code annotationProcessor}
 * path of a source set holds and nothing else: the tests' path is not the main sources', and a
 * processor on the class path alone is left where it is. jk's tests run the main compile's processors
 * unless told otherwise, and a compile whose table names none has javac search its class path, as
 * Maven's does. What differs is written: {@code inherit = false} for the tests, {@code -proc:none}
 * where Gradle runs none and the class path holds one.
 */
final class GradleProcessors {

    private final GradleModel.Project project;
    private final List<GradleModel.SourceSet> suites;
    /** What each compile runs, by the dependency's {@link #key}; null where Gradle does not say. */
    private final @Nullable Map<String, GradleModel.Dependency> main;

    private final @Nullable Map<String, GradleModel.Dependency> tests;
    private final boolean holdsTests;

    /** {@code suites} are the source sets jk compiles with the tests; {@code holdsTests}: there is a source to compile. */
    GradleProcessors(GradleModel.Project project, List<GradleModel.SourceSet> suites, boolean holdsTests) {
        this.project = project;
        this.suites = suites;
        this.holdsTests = holdsTests;
        this.main = of(project, "main");
        Map<String, GradleModel.Dependency> own = of(project, "test");
        if (own != null) {
            own = new LinkedHashMap<>(own);
            for (GradleModel.SourceSet s : suites) {
                Map<String, GradleModel.Dependency> its = of(project, s.name());
                if (its != null) its.forEach(own::putIfAbsent);
            }
        }
        this.tests = own;
    }

    /** Whether {@code c} gives dependencies to a processor path and to no class path. */
    static boolean only(GradleModel.Project p, GradleModel.Configuration c) {
        if (c.feeds() != null || c.dependencies().isEmpty()) return false;
        Set<String> run = new LinkedHashSet<>();
        for (String set : List.of("main", "test")) {
            Map<String, GradleModel.Dependency> of = of(p, set);
            if (of != null) run.addAll(of.keySet());
        }
        return c.dependencies().stream().allMatch(d -> run.contains(key(d)));
    }

    /** Whether jk's tests run the main compile's processors too, as Gradle's do. */
    boolean testsInherit() {
        if (main == null || tests == null || main.isEmpty() || !holdsTests) return true;
        return tests.keySet().containsAll(main.keySet());
    }

    /**
     * Maps, with {@code map}, what the compiles run and the processor tables of {@code deps} have not:
     * what a configuration of the build's own or a plugin gives the path. {@code names} are the
     * modules by Gradle project path.
     */
    void declare(
            Map<Scope, List<Dependency>> deps,
            Map<String, String> names,
            BiConsumer<Scope, GradleModel.Dependency> map) {
        if (main == null || tests == null) return;
        main.values().forEach(d -> {
            if (lacks(deps, Scope.PROCESSOR, names, d)) map.accept(Scope.PROCESSOR, d);
        });
        if (!holdsTests) return;
        boolean inherit = testsInherit();
        tests.forEach((key, d) -> {
            if (inherit && main.containsKey(key)) return;
            if (lacks(deps, Scope.TEST_PROCESSOR, names, d)) map.accept(Scope.TEST_PROCESSOR, d);
        });
    }

    /** The rows for what jk's one processor path of the tests, and its lack of kapt, cannot keep. */
    void report(ImportReport.Builder report) {
        Set<String> kapt = new LinkedHashSet<>();
        for (GradleModel.Configuration c : project.configurations()) {
            if (!c.name().equals("kapt") && !c.name().equals("kaptTest")) continue;
            for (GradleModel.Dependency d : c.dependencies()) if (!d.isPlatform()) kapt.add(key(d));
        }
        if (!kapt.isEmpty()) report.warning(ImportedKotlin.kapt("kapt", kapt));
        if (main == null || tests == null) return;
        // Alone it is found on the tests' class path, which holds the module's classes.
        if (tests.containsKey(project.path()) && main.size() + tests.size() > 1) {
            report.warning("the tests run the module's own annotation processor in Gradle, and not in JumpKick, whose"
                    + " tables name the processors of other modules alone; tests that need it will fail");
        }
        Map<String, GradleModel.Dependency> own = of(project, "test");
        for (GradleModel.SourceSet s : suites) {
            Map<String, GradleModel.Dependency> its = of(project, s.name());
            if (its == null
                    || its.keySet().equals(tests.keySet())
                            && own != null
                            && own.keySet().equals(its.keySet())) continue;
            report.warning("source set " + s.name() + " runs "
                    + (its.isEmpty() ? "no annotation processor" : String.join(", ", its.keySet()))
                    + " in Gradle; JumpKick compiles it with the tests, which run "
                    + (tests.isEmpty() ? "none" : String.join(", ", tests.keySet())));
        }
    }

    /**
     * {@code build} with {@code -proc:none} for a compile that Gradle gives no processor and whose class
     * path has one, which jk, like javac and Maven, would run: those of a library (log4j-core) or of
     * a starter. {@code dir} is where the project is.
     */
    JkBuild unsearched(JkBuild build, Path dir, ImportReport.Builder report) {
        if (main == null || tests == null) return build;
        Set<String> held = new LinkedHashSet<>();
        boolean mainOff = main.isEmpty() && holds(compile(project, "main"), held) && compiles(dir);
        boolean testOff = main.isEmpty() && tests.isEmpty() && holdsTests;
        if (testOff) {
            holds(compile(project, "test"), held);
            for (GradleModel.SourceSet s : suites) holds(s.compile(), held);
        }
        testOff &= !held.isEmpty();
        if (!mainOff && !testOff) return build;
        JkBuild written = ImportedJavac.withoutProcessors(build, mainOff, testOff || mainOff && !holdsTests);
        if (written.equals(build)) return build;
        report.warning("Gradle leaves the annotation processors on the class path (" + String.join(", ", held)
                + ") alone, and JumpKick runs them unless told not to: wrote -proc:none to "
                + (!mainOff ? "[java.javac.test]" : "[java.javac]") + " args");
        return written;
    }

    private static boolean holds(GradleModel.@Nullable Compile compile, Set<String> held) {
        if (compile == null) return false;
        held.addAll(compile.registers());
        return !compile.registers().isEmpty();
    }

    /** Whether the main sources hold what processors run over: Java, or Groovy, whose compiler runs them too. */
    private boolean compiles(Path dir) {
        return project.sourceSets().stream()
                .filter(s -> s.name().equals("main"))
                .flatMap(s -> Stream.concat(s.java().stream(), s.groovy().stream()))
                .distinct()
                .map(dir::resolve)
                .anyMatch(root -> Languages.anySourceUnder(root, ".java") || Languages.anySourceUnder(root, ".groovy"));
    }

    private static boolean lacks(
            Map<Scope, List<Dependency>> deps, Scope scope, Map<String, String> names, GradleModel.Dependency d) {
        String sibling = names.get(d.projectPath());
        return deps.getOrDefault(scope, List.of()).stream()
                .noneMatch(e -> d.kind().equals("project")
                        ? e.isWorkspace() && sibling != null && sibling.equals(e.workspaceName())
                        : !e.isWorkspace() && e.module().equals(d.module()));
    }

    private static GradleModel.@Nullable Compile compile(GradleModel.Project p, String set) {
        return p.sourceSets().stream()
                .filter(s -> s.name().equals(set))
                .flatMap(s -> Stream.ofNullable(s.compile()))
                .findFirst()
                .orElse(null);
    }

    private static @Nullable Map<String, GradleModel.Dependency> of(GradleModel.Project p, String set) {
        GradleModel.Compile compile = compile(p, set);
        List<GradleModel.Dependency> processors = compile == null ? null : compile.processors();
        if (processors == null) return null;
        Map<String, GradleModel.Dependency> out = new LinkedHashMap<>();
        for (GradleModel.Dependency d : processors) out.putIfAbsent(key(d), d);
        return out;
    }

    /** What a row calls {@code d}: its coordinate, or the path of a project of the build. */
    private static String key(GradleModel.Dependency d) {
        if (d.kind().equals("project")) return String.valueOf(d.projectPath());
        return d.kind().equals("module") ? d.module() : d.kind() + String.join(",", d.files());
    }
}
