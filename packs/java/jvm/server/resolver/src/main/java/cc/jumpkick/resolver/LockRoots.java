// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.MemberPaths;
import cc.jumpkick.model.Scope;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * Turn a {@link JkBuild} plus a feature selection into the three deduped, group-partitioned root
 * lists the scope solves start from, plus the file dependencies that never reach a solver. Main,
 * test and processor are solved as separate graphs (test isolation); a package key roots once per
 * graph, so a main jar and a test-jar of the same GA can both root.
 */
final class LockRoots {

    /** Every declared scope, in partition order. {@link Scope#PLATFORM} is BOM input, not a root. */
    static final List<Scope> MAIN_SCOPES = List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.DEV);

    static final List<Scope> TEST_SCOPES = List.of(Scope.TEST, Scope.TEST_DEV);

    static final List<Scope> PROCESSOR_SCOPES = List.of(Scope.PROCESSOR, Scope.TEST_PROCESSOR);

    static final List<Scope> SCOPES = List.of(
            Scope.EXPORT,
            Scope.MAIN,
            Scope.RUNTIME,
            Scope.PROVIDED,
            Scope.TEST,
            Scope.PROCESSOR,
            Scope.TEST_PROCESSOR,
            Scope.DEV,
            Scope.TEST_DEV);

    /** The three solver graphs. */
    enum GraphGroup {
        MAIN,
        TEST,
        PROCESSOR
    }

    private LockRoots() {}

    /**
     * Declared roots per graph, still keyed by package key so later phases can add to them (the
     * language-runtime inject roots the compiler runtime into {@code main}).
     */
    record Declared(
            LinkedHashMap<String, Dependency> main,
            LinkedHashMap<String, Dependency> test,
            LinkedHashMap<String, Dependency> processor) {

        /** Split file dependencies out of every graph; the rest are the roots the solvers see. */
        Roots split() {
            List<Dependency> fileDeps = new ArrayList<>();
            List<Dependency> mainDeclared = splitFile(main, fileDeps);
            List<Dependency> testDeclared = splitFile(test, fileDeps);
            List<Dependency> processorDeclared = splitFile(processor, fileDeps);
            return new Roots(mainDeclared, testDeclared, processorDeclared, fileDeps);
        }
    }

    /** The three solver root lists and the file dependencies, in declaration order. */
    record Roots(List<Dependency> main, List<Dependency> test, List<Dependency> processor, List<Dependency> fileDeps) {

        /** This graph's roots. */
        List<Dependency> of(GraphGroup graph) {
            return switch (graph) {
                case MAIN -> main;
                case TEST -> test;
                case PROCESSOR -> processor;
            };
        }

        /** These roots with the test graph's replaced by {@code test}. */
        Roots withTest(List<Dependency> test) {
            return new Roots(main, test, processor, fileDeps);
        }

        /** Every root plus every file dependency — the progress budget's seed. */
        int declaredCount() {
            return main.size() + test.size() + processor.size() + fileDeps.size();
        }
    }

    /**
     * Partition {@code project}'s declared dependencies. An optional dependency a feature names enters
     * only when a requested feature activates it; one no feature names is the module's own root, as
     * a POM's {@code <optional>} dependency is under Maven. A feature that names a dependency
     * declared without {@code optional = true} is refused — the forgotten flag; a name the manifest
     * declares nowhere is a workspace edge the merge dropped before the solve (a sibling has no lock
     * row) and is left out. The JUnit Platform launcher always rides the test graph, JUnit
     * Jupiter joins it only when the user declared no test dependencies at all, and a declared
     * framework's Platform engine joins it when the framework has none ({@link
     * TestEngines#seedRoots}); the solved test graph then settles their versions and whether the
     * Jupiter engine joins too ({@link TestEngines#injectedRoots(JkBuild,
     * java.util.function.Function, java.util.function.Function)}). Cross-package
     * features on {@code path=} libraries are expanded by the engine before the path dep is rewritten
     * to a coordinate, so they arrive here as ordinary main roots.
     */
    static Declared partition(JkBuild project, Collection<String> featuresRequested, boolean withDefaults) {
        Set<String> activated = project.features().activate(new LinkedHashSet<>(featuresRequested), withDefaults);

        // Partition declared deps into main / test / processor (R5 + test isolation).
        LinkedHashMap<String, Dependency> mainDeduped = new LinkedHashMap<>();
        LinkedHashMap<String, Dependency> testDeduped = new LinkedHashMap<>();
        LinkedHashMap<String, Dependency> processorDeduped = new LinkedHashMap<>();
        LinkedHashMap<String, Dependency> optionalByLib = new LinkedHashMap<>();
        Map<String, Scope> optionalScopeByLib = new HashMap<>();
        Set<String> declaredHandles = new HashSet<>();
        for (Scope scope : SCOPES) {
            if (scope == Scope.PLATFORM) continue;
            for (Dependency dep : project.dependencies().of(scope)) {
                declaredHandles.add(dep.library());
                if (dep.optional() && project.features().names(dep.library())) {
                    optionalByLib.putIfAbsent(dep.library(), dep);
                    optionalScopeByLib.putIfAbsent(dep.library(), scope);
                } else {
                    // packageKey so main jar and test-jar of the same GA can both root.
                    switch (graphGroup(scope)) {
                        case PROCESSOR -> root(processorDeduped, dep);
                        case TEST -> root(testDeduped, dep);
                        case MAIN -> root(mainDeduped, dep);
                    }
                }
            }
        }
        for (String depName : project.features().requestedDepNames(activated)) {
            Dependency opt = optionalByLib.get(depName);
            if (opt == null && !declaredHandles.contains(depName)) continue;
            if (opt == null) {
                throw new IllegalArgumentException("feature dependency '"
                        + depName
                        + "' is not optional; add `optional = true` to it in [java.dependencies]");
            }
            Scope optScope = optionalScopeByLib.getOrDefault(depName, Scope.MAIN);
            switch (graphGroup(optScope)) {
                case PROCESSOR -> root(processorDeduped, opt);
                case TEST -> root(testDeduped, opt);
                case MAIN -> root(mainDeduped, opt);
            }
        }
        // junit infrastructure rides the test graph only; the solved graph settles it (ScopeSolves).
        for (Dependency d : TestEngines.seedRoots(project)) testDeduped.putIfAbsent(d.packageKey(), d);
        return new Declared(mainDeduped, testDeduped, processorDeduped);
    }

    /**
     * Adds {@code dep} to a graph's roots. A package two of its tables declare is the first's, and below
     * it is out what both leave out; which table keeps what is the class path's to say ({@link ScopeTags}).
     */
    private static void root(Map<String, Dependency> roots, Dependency dep) {
        roots.merge(
                dep.packageKey(),
                dep,
                (first, more) -> first.withExclusions(MemberPaths.meet(first.exclusions(), more.exclusions())));
    }

    /** The graph a scope's roots are solved in: processor (with test-processor), test (with test-dev), else main. */
    static GraphGroup graphGroup(Scope scope) {
        return switch (scope) {
            case PROCESSOR, TEST_PROCESSOR -> GraphGroup.PROCESSOR;
            case TEST, TEST_DEV -> GraphGroup.TEST;
            default -> GraphGroup.MAIN;
        };
    }

    private static List<Dependency> splitFile(LinkedHashMap<String, Dependency> deduped, List<Dependency> fileDeps) {
        List<Dependency> out = new ArrayList<>();
        for (Dependency d : deduped.values()) {
            if (d.isFile()) {
                if (fileDeps.stream().noneMatch(f -> f.module().equals(d.module()))) fileDeps.add(d);
            } else {
                out.add(d);
            }
        }
        return out;
    }
}
