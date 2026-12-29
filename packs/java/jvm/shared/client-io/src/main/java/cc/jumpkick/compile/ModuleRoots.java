// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import cc.jumpkick.config.PathTargets;
import cc.jumpkick.config.WorkspaceClasspath;
import cc.jumpkick.layout.LanguageRuntimes;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.MemberPaths;
import cc.jumpkick.model.PathSource;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.RepoArtifactResolver;
import cc.jumpkick.resolver.CrossPackageFeatures;
import cc.jumpkick.resolver.TestEngines;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Path;
import java.util.Collections;
import java.util.EnumSet;
import java.util.HashSet;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * The roots a module's classpath grows from through the lock graph: what the module declares in
 * the classpath's scopes plus what {@code jk lock} adds for it ({@link #own}), and what the
 * workspace siblings it depends on pass on ({@link #inherited}). A workspace lock holds every
 * member's rows; these roots are what keeps one member's classpath to the rows it reaches.
 */
final class ModuleRoots {

    private static final Set<Scope> TEST_SCOPES = Collections.unmodifiableSet(EnumSet.of(Scope.TEST, Scope.TEST_DEV));

    private ModuleRoots() {}

    /**
     * The module's own roots on a class path of {@code shape}, as lock row names in declaration order:
     * every entry it takes but a workspace edge ({@link #addDeclared}), the optional dependencies its path
     * dependencies' feature selections activate, then its language runtime when the scopes hold
     * {@code main}, then the test platform jk adds when they hold {@code test}. {@code lock} is the
     * lock the roots are looked up in.
     */
    static Set<String> own(JkBuild module, @Nullable Path moduleDir, MemberPaths.Shape shape, Lockfile lock) {
        Set<String> roots = new LinkedHashSet<>();
        Set<Scope> scopes = shape.scopes();
        for (Scope scope : scopes) {
            for (Dependency dep : module.dependencies().of(scope)) {
                if (shape.takes(scope, dep)) addDeclared(roots, dep, moduleDir, lock);
            }
        }
        if (scopes.contains(Scope.MAIN)) {
            addFeatureExtras(roots, module.dependencies().of(Scope.MAIN), moduleDir, lock);
            roots.addAll(LanguageRuntimes.of(module, moduleDir).modules());
        }
        if (scopes.contains(Scope.TEST)) roots.addAll(testPlatform(module, moduleDir, lock));
        return roots;
    }

    /**
     * The roots {@code jk lock} added to the module's test graph, by the rule the lock applied to
     * its solve ({@link TestEngines#injectedKeys}): the walk that asks whether the module reaches a
     * Jupiter API runs over the lock's test-classpath rows ({@link ClasspathResolver#TEST}) from what
     * the module's test declarations and its main and provided ones stand for, as Surefire reads a
     * Jupiter off the whole test classpath.
     */
    static List<String> testPlatform(JkBuild module, @Nullable Path moduleDir, Lockfile lock) {
        Set<String> declared = new LinkedHashSet<>();
        for (Scope scope : TEST_SCOPES) {
            for (Dependency dep : module.dependencies().of(scope)) addDeclared(declared, dep, moduleDir, lock);
        }
        Set<String> classpath = new LinkedHashSet<>();
        for (Scope scope : TestEngines.CLASSPATH_SCOPES) {
            for (Dependency dep : module.dependencies().of(scope)) addDeclared(classpath, dep, moduleDir, lock);
        }
        LockView testRows = lock.on(ClasspathResolver.TEST);
        Supplier<Set<String>> siblings = () -> inherited(module, moduleDir, ClasspathResolver.TEST, lock);
        return TestEngines.injectedKeys(module, declared, classpath, siblings, keys -> {
            Set<String> reached = new HashSet<>();
            for (Lockfile.Artifact row : testRows.reachable(keys)) {
                reached.add(row.packageKey());
            }
            return reached;
        });
    }

    /**
     * The roots the workspace siblings on {@code module}'s class path bring to it
     * ({@link WorkspaceClasspath#siblings}): their packages, the optional dependencies their path
     * dependencies' features activate, and their language runtimes. Empty outside a workspace.
     */
    static Set<String> inherited(JkBuild module, @Nullable Path moduleDir, Set<Scope> scopes, Lockfile lock) {
        return inherited(module, moduleDir, MemberPaths.Shape.of(scopes), lock);
    }

    static Set<String> inherited(JkBuild module, @Nullable Path moduleDir, MemberPaths.Shape shape, Lockfile lock) {
        if (moduleDir == null) return Set.of();
        WorkspaceClasspath.Siblings siblings;
        try {
            siblings = WorkspaceClasspath.siblings(moduleDir, module, shape);
        } catch (IOException e) {
            throw new UncheckedIOException("cannot read the workspace of " + moduleDir + ": " + e.getMessage(), e);
        }
        Set<String> roots = new LinkedHashSet<>();
        for (MemberPaths.Held<Path> held : siblings.packages()) addDeclared(roots, held.declared(), held.by(), lock);
        siblings.members().forEach((dir, build) -> {
            addFeatureExtras(roots, build.dependencies().of(Scope.MAIN), dir, lock);
            roots.addAll(LanguageRuntimes.of(build, dir).modules());
        });
        return roots;
    }

    /**
     * The packages {@code module}'s own entries keep off a class path of {@code shape}, whose rows it
     * is walked without ({@link MemberPaths.Shape#leaves}): what the module says is there where it
     * runs, or optional, is off it, with what it alone brings, whatever else brings it. What its
     * siblings bring, in a manifest they are folded into, is no word of the module's.
     */
    static Set<String> left(JkBuild module, @Nullable Path moduleDir, MemberPaths.Shape shape, Lockfile lock) {
        Set<String> out = new LinkedHashSet<>();
        for (Scope scope : shape.leaving()) {
            for (Dependency dep : module.dependencies().of(scope)) {
                if (shape.leaves(scope, dep)) addDeclared(out, dep, moduleDir, lock);
            }
        }
        if (out.isEmpty()) return out;
        Set<String> kept = new LinkedHashSet<>();
        for (Scope scope : shape.scopes()) {
            for (Dependency dep : module.dependencies().of(scope)) {
                if (shape.takes(scope, dep)) addDeclared(kept, dep, moduleDir, lock);
            }
        }
        out.removeAll(kept);
        return out;
    }

    /**
     * The scopes of the lock rows a sibling's roots are walked through in a view over {@code
     * scopes}: main's, runtime's where the class path runs, and the test rows too in a test view. A sibling
     * only the module's tests reach is in the module's test graph, so where the module has rows of
     * its own for that sibling's dependencies they are test rows; where a main row of the same
     * module is in the view, it is still the one read ({@link LockView}).
     * The provided and development rows likewise in a view with those scopes: what such a sibling
     * brings is locked in the scope that names it.
     */
    static Set<Scope> inheritedRowScopes(Set<Scope> scopes) {
        Set<Scope> rows = EnumSet.of(Scope.EXPORT, Scope.MAIN);
        if (scopes.contains(Scope.RUNTIME) || !scopes.contains(Scope.MAIN)) rows.add(Scope.RUNTIME);
        for (Scope scope : List.of(Scope.PROVIDED, Scope.DEV)) if (scopes.contains(scope)) rows.add(scope);
        if (scopes.contains(Scope.TEST) || scopes.contains(Scope.TEST_DEV)) rows.addAll(TEST_SCOPES);
        return rows;
    }

    /**
     * The lock row names a declaration stands for. A coordinate is its package key; a local jar
     * ({@code sha256 =}) is the row {@code jk lock} writes under the declaration's own name; a path
     * dependency is the coordinate its target publishes, read from the target's {@code jk.toml} with the path resolved
     * from {@code baseDir}, the declaring module's directory, or every row a path build published
     * when the target is a Maven or Gradle project. A workspace edge is not a lock row, nor is a git
     * dependency: its checkout is built as a member.
     */
    private static void addDeclared(Set<String> roots, Dependency dep, @Nullable Path baseDir, Lockfile lock) {
        if (dep.isWorkspace() || dep.gitSource() != null) return;
        if (dep.isFile()) {
            roots.add(dep.module());
            return;
        }
        PathSource path = dep.pathSource();
        if (path != null) {
            String coordinate = pathCoordinate(path, baseDir);
            if (coordinate != null) {
                roots.add(coordinate);
            } else {
                for (Lockfile.Artifact row : lock.artifacts()) {
                    if (row.source().startsWith(RepoArtifactResolver.GIT_SOURCE_PREFIX)) {
                        roots.add(row.name());
                    }
                }
            }
            return;
        }
        String key = dep.packageKey();
        if (!key.isBlank()) roots.add(key);
    }

    /**
     * The optional dependencies a path dependency's feature selection activates in its target,
     * which {@code jk lock} roots in the consumer's main graph.
     */
    private static void addFeatureExtras(
            Set<String> roots, List<Dependency> main, @Nullable Path baseDir, Lockfile lock) {
        if (baseDir == null || main.stream().noneMatch(Dependency::hasFeatureSelection)) return;
        for (Dependency extra : CrossPackageFeatures.expand(baseDir, main).extrasList()) {
            addDeclared(roots, extra, baseDir, lock);
        }
    }

    /** The {@code group:artifact} a path dependency's jk target publishes, or null for a foreign target. */
    private static @Nullable String pathCoordinate(PathSource path, @Nullable Path baseDir) {
        return baseDir == null ? null : PathTargets.coordinate(baseDir, path);
    }
}
