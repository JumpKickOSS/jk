// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.jdk.JdkLts;
import cc.jumpkick.layout.LanguageRuntimes;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.model.WorkspaceMerge.Declares;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.resolver.JupiterLine;
import cc.jumpkick.resolver.TestEngines;
import cc.jumpkick.version.LanguageCompiler;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * A module as another build tool has to be told it: everything jk brings unasked is written down.
 * The tests' framework, engines and launcher, the language runtime, the root's BOMs and managed
 * pins become dependencies of the module's own, and every version is the lock's.
 */
final class ExportView {

    private ExportView() {}

    /**
     * The versions a lock pins, by package id: those of the test class path, which are main's for what
     * main has, and the annotation processors', which run apart; and by {@code group:artifact} those
     * a platform or a managed pin decided, {@code byPlatform}, and the jars that only a Gradle
     * module file names, {@code moduleJars}.
     */
    record Pins(
            Map<String, String> classPath,
            Map<String, String> processors,
            Map<String, String> byPlatform,
            Map<String, ModuleJar> moduleJars) {

        static Pins of(@Nullable Lockfile lock) {
            if (lock == null) return new Pins(Map.of(), Map.of(), Map.of(), Map.of());
            LockView classPath = lock.on(LockView.TEST);
            LockView processors = lock.on(LockView.PROCESSOR);
            Map<String, ModuleJar> moduleJars = new TreeMap<>();
            for (Lockfile.Artifact row : lock.artifacts()) {
                String classifier = row.classifierOfFile();
                if (classifier == null) continue;
                String module = row.moduleGroup() + ":" + row.moduleArtifact();
                moduleJars.putIfAbsent(module, new ModuleJar(classifier, row.version(), row.scopes()));
            }
            return new Pins(classPath.versions(), processors.versions(), byPlatform(classPath, processors), moduleJars);
        }

        /** Less what one of the two paths has at another version: it is declared there, and one pin holds for both. */
        private static Map<String, String> byPlatform(LockView classPath, LockView processors) {
            Map<String, String> out = new TreeMap<>();
            Set<String> apart = new HashSet<>();
            for (LockView path : List.of(classPath, processors)) {
                for (Lockfile.Artifact row : path.rows()) {
                    String module = row.moduleGroup() + ":" + row.moduleArtifact();
                    if (row.pinnedBy() != null) out.put(module, row.version());
                    for (LockView other : List.of(classPath, processors)) {
                        Lockfile.Artifact there = other.row(row.name());
                        if (there != null && !there.version().equals(row.version())) apart.add(module);
                    }
                }
            }
            out.keySet().removeAll(apart);
            return out;
        }

        boolean isEmpty() {
            return classPath.isEmpty() && processors.isEmpty();
        }

        /** These, and what {@code more} pins beside them. */
        Pins or(Pins more) {
            return new Pins(
                    joined(classPath, more.classPath),
                    joined(processors, more.processors),
                    joined(byPlatform, more.byPlatform),
                    joined(moduleJars, more.moduleJars));
        }

        private static <V> Map<String, V> joined(Map<String, V> first, Map<String, V> more) {
            Map<String, V> out = new LinkedHashMap<>(first);
            more.forEach(out::putIfAbsent);
            return out;
        }

        /** The versions a dependency of {@code scope} is at one of. */
        Map<String, String> in(Scope scope) {
            return LockView.PROCESSOR.contains(scope) ? processors : classPath;
        }
    }

    /** A module's only jar, under a classifier that its POM has no word for, and the class paths it is on. */
    record ModuleJar(String classifier, String version, List<Scope> scopes) {

        /** The table that puts it on them. */
        @Nullable
        Scope table() {
            for (Scope s : List.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.RUNTIME, Scope.TEST)) {
                if (scopes.contains(s)) return s == Scope.EXPORT ? Scope.MAIN : s;
            }
            return null;
        }
    }

    /**
     * {@code build} (the root itself, or one of its {@code members}) at {@code dir}, with {@code
     * pins} the versions its lock pins and {@code tests} the {@code group:artifact}s that lock added to
     * its tests.
     */
    static JkBuild of(
            Path dir, JkBuild root, JkBuild build, Collection<JkBuild> members, Pins pins, Set<String> tests) {
        Map<String, String> locked = pins.classPath();
        JkBuild own = WorkspaceMerge.resolveSiblingCoordinates(root, build, members);
        Map<Scope, List<Dependency>> scopes = new EnumMap<>(Scope.class);
        own.dependencies().byScope().forEach((scope, deps) -> scopes.put(scope, new ArrayList<>(deps)));
        // The BOMs and managed pins jk solves it under: the root's, its own, and those of the members it uses.
        JkBuild folded = WorkspaceMerge.applyToModule(root, build, members);
        for (Scope scope : List.of(Scope.PLATFORM, Scope.MANAGED)) {
            scopes.put(scope, new ArrayList<>(folded.dependencies().of(scope)));
        }

        LanguageRuntimes declared = LanguageRuntimes.of(own, dir);
        LanguageRuntimes sources = LanguageRuntimes.sources(dir);
        Project project = own.project();
        Runtimes runtimes = new Runtimes(locked, scopes);
        VersionSelector kotlin = !sources.kotlin()
                ? null
                : runtimes.of(LanguageRuntimes.KOTLIN, declared.kotlin(), project.kotlin(), LanguageCompiler.KOTLIN);
        VersionSelector groovy = !sources.groovy()
                ? null
                : runtimes.of(LanguageRuntimes.GROOVY, declared.groovy(), project.groovy(), LanguageCompiler.GROOVY);
        VersionSelector scala = !sources.scala()
                ? null
                : runtimes.of(LanguageRuntimes.SCALA, declared.scala(), project.scala(), LanguageCompiler.SCALA);

        // With no level of its own a module compiles for the JDK jk picks, which no other tool knows.
        int java = project.javaRelease() > 0 ? project.java() : JdkLts.OFFLINE_LATEST_LTS;
        boolean aggregator = own.isWorkspaceRoot() && !Files.isDirectory(dir.resolve("src"));
        if (!aggregator) {
            for (Dependency d : TestEngines.seedRoots(own)) add(scopes, Scope.TEST, TESTS, d);
            for (String ga : tests) {
                // The Jupiter engine is written below, where no aggregate brings it.
                if (!ga.equals(JupiterLine.ENGINE)) {
                    add(scopes, Scope.TEST, TESTS, new Dependency(ga, TestEngines.LAUNCHER.version()));
                }
            }
            VersionSelector engine = pinned(JupiterLine.ENGINE, locked);
            // The aggregate artifact brings the engine itself.
            boolean aggregate = scopes.getOrDefault(Scope.TEST, List.of()).stream()
                    .anyMatch(d -> d.module().equals(TestEngines.JUPITER.module()));
            if (engine != null && !aggregate)
                add(scopes, Scope.TEST, TESTS, new Dependency(JupiterLine.ENGINE, engine));
        }

        scopes.replaceAll((scope, deps) -> deps.stream()
                .map(d -> {
                    VersionSelector v = pinned(d, pins.in(scope));
                    return v == null ? d : d.withVersion(v);
                })
                .collect(Collectors.toCollection(ArrayList::new)));
        return contributed(own, dir, kotlin, locked)
                .withRepositories(repositories(root, build, pins))
                .withDependencyScopes(scopes)
                .withProject(project.withCompilers(java, kotlin, groovy, scala));
    }

    /** The language runtimes of a module, added to its {@code scopes} at the versions it has {@code locked}. */
    private record Runtimes(Map<String, String> locked, Map<Scope, List<Dependency>> scopes) {

        /**
         * The version of a language's compiler, which is the one its {@code runtime} is locked at,
         * once that is a dependency: of the module when {@code jk.toml} declares the language, of its
         * tests when only their sources and libraries say so (Spock).
         */
        VersionSelector of(
                String runtime, boolean declared, @Nullable VersionSelector version, LanguageCompiler compiler) {
            VersionSelector v = pinned(runtime, locked);
            if (v == null) v = version;
            if (v == null) v = VersionSelector.parse("=" + compiler.standard());
            add(scopes, declared ? Scope.MAIN : Scope.TEST, declared ? MAIN : TESTS, new Dependency(runtime, v));
            return v;
        }
    }

    /**
     * {@code view} for Maven. It reads no Gradle module metadata: a multiplatform library's own
     * artifact has no classes, and the lock holds the {@code -jvm} one its metadata points at. It
     * takes the nearest version, not the newest: the JUnit platform an engine names (Spock's 1.x)
     * would run under the lock's launcher, so its modules are managed at the lock's versions.
     */
    static JkBuild forMaven(JkBuild view, Pins pins) {
        Map<String, String> locked = pins.classPath();
        Map<Scope, List<Dependency>> scopes = new EnumMap<>(Scope.class);
        view.dependencies()
                .byScope()
                .forEach((scope, deps) -> scopes.put(
                        scope,
                        deps.stream()
                                .map(d -> {
                                    Dependency jvm = d.withModule(d.module() + "-jvm");
                                    Map<String, String> its = pins.in(scope);
                                    String version = its.get(jvm.packageKey());
                                    return version != null && version.equals(its.get(d.packageKey())) ? jvm : d;
                                })
                                .toList()));
        if (!scopes.getOrDefault(Scope.TEST, List.of()).isEmpty()) {
            for (String id : new TreeSet<>(locked.keySet())) {
                String[] parts = id.split(":");
                if (!parts[0].equals("org.junit.platform")) continue;
                String module = parts[0] + ":" + parts[1];
                List<Dependency> managed = new ArrayList<>(scopes.getOrDefault(Scope.MANAGED, List.of()));
                VersionSelector version = pinned(module, locked);
                if (version == null || managed.stream().anyMatch(d -> d.module().equals(module))) continue;
                managed.add(new Dependency(module, version));
                scopes.put(Scope.MANAGED, managed);
            }
        }
        nameModuleJars(scopes, pins.moduleJars());
        return view.withDependencyScopes(scopes);
    }

    /**
     * Has {@code scopes} name each of {@code jars} by its classifier: Maven looks for the default jar,
     * which there is none of, and stops. What another library brings of them is excluded there and
     * declared beside it.
     */
    private static void nameModuleJars(Map<Scope, List<Dependency>> scopes, Map<String, ModuleJar> jars) {
        if (jars.isEmpty()) return;
        Set<String> declared = new HashSet<>();
        scopes.replaceAll((scope, deps) -> scope == Scope.PLATFORM || scope == Scope.MANAGED
                ? deps
                : deps.stream()
                        .map(d -> {
                            Set<String> out = new LinkedHashSet<>(d.exclusions());
                            for (String module : jars.keySet()) if (!module.equals(d.module())) out.add(module);
                            Dependency named = d.withExclusions(List.copyOf(out));
                            ModuleJar jar = jars.get(d.module());
                            if (jar == null
                                    || !d.packageKey().equals(new Dependency(d.module(), d.version()).packageKey()))
                                return named;
                            if (!LockView.PROCESSOR.contains(scope)) declared.add(d.module());
                            return named.withClassifier(jar.classifier());
                        })
                        .toList());
        jars.forEach((module, jar) -> {
            Scope table = jar.table();
            if (table == null || declared.contains(module)) return;
            Set<String> others = new LinkedHashSet<>(jars.keySet());
            others.remove(module);
            List<Dependency> deps = new ArrayList<>(scopes.getOrDefault(table, List.of()));
            deps.add(new Dependency(module, new VersionSelector.Exact("=" + jar.version(), jar.version()))
                    .withClassifier(jar.classifier())
                    .withExclusions(List.copyOf(others)));
            scopes.put(table, deps);
        });
    }

    /**
     * {@code view} for Gradle. A library that asks for a newer version than a platform's gets it
     * there, where in jk the platform's holds: what a platform gave its version ({@code byPlatform})
     * is managed at the lock's.
     */
    static JkBuild forGradle(JkBuild view, Map<String, String> byPlatform) {
        List<Dependency> managed = new ArrayList<>(view.dependencies().of(Scope.MANAGED));
        byPlatform.forEach((module, version) -> {
            if (managed.stream().noneMatch(d -> d.module().equals(module)))
                managed.add(new Dependency(module, new VersionSelector.Exact("=" + version, version)));
        });
        if (managed.isEmpty()) return view;
        Map<Scope, List<Dependency>> scopes = new EnumMap<>(Scope.class);
        scopes.putAll(view.dependencies().byScope());
        scopes.put(Scope.MANAGED, managed);
        return view.withDependencyScopes(scopes);
    }

    /**
     * The root's repositories and {@code build}'s own, and JumpKick's, which jk asks unasked, when the lock
     * holds something of it.
     */
    private static List<RepositorySpec> repositories(JkBuild root, JkBuild build, Pins pins) {
        RepositorySpec official = RepositorySpec.JUMPKICK;
        List<Declares> declaring = new ArrayList<>(List.of(Declares.of(root, 0)));
        if (build != root) declaring.add(Declares.of(build, 1));
        List<RepositorySpec> out = new ArrayList<>(WorkspaceMerge.joinRepositories(declaring));
        if (out.stream().noneMatch(r -> r.name().equals(official.name()))
                && Stream.of(pins.classPath(), pins.processors())
                        .flatMap(locked -> locked.keySet().stream())
                        .anyMatch(id -> official.groups().contains(id.substring(0, id.indexOf(':'))))) {
            out.add(official);
        }
        return out;
    }

    /** {@code own} with what the plugins whose tables it has add to its compiles: Spring Boot's {@code -parameters}. */
    private static JkBuild contributed(
            JkBuild own, Path dir, @Nullable VersionSelector compiler, Map<String, String> locked) {
        Set<String> modules = new HashSet<>();
        for (String id : locked.keySet()) {
            String[] parts = id.split(":");
            if (parts.length > 1) modules.add(parts[0] + ":" + parts[1]);
        }
        JavacConfig javac = own.build().javac();
        Set<String> args = new LinkedHashSet<>(javac.args());
        args.addAll(PluginContributions.javacArgs(own, dir, modules));
        List<BuildBlock.KotlinPluginDecl> kotlin = new ArrayList<>();
        if (compiler != null) {
            for (var use : PluginContributions.kotlinPlugins(own, dir, compiler.raw(), modules)) {
                kotlin.add(
                        new BuildBlock.KotlinPluginDecl(use.id(), use.group() + ":" + use.artifact(), use.options()));
            }
        }
        kotlin.addAll(own.build().kotlinPlugins());
        return own.withBuild(own.build()
                .withKotlinPlugins(kotlin)
                .withJavac(new JavacConfig(
                        javac.plugins(), List.copyOf(args), javac.test(), javac.release(), javac.sourceTarget())));
    }

    private static final Set<Scope> MAIN = Set.of(Scope.EXPORT, Scope.MAIN);
    private static final Set<Scope> TESTS = Set.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.RUNTIME, Scope.TEST);

    /** Adds {@code d} to {@code scope} unless one of {@code held} names its module. */
    private static void add(Map<Scope, List<Dependency>> scopes, Scope scope, Set<Scope> held, Dependency d) {
        for (Scope s : held) {
            for (Dependency have : scopes.getOrDefault(s, List.of())) {
                if (have.module().equals(d.module())) return;
            }
        }
        scopes.computeIfAbsent(scope, k -> new ArrayList<>()).add(d);
    }

    private static @Nullable VersionSelector pinned(String module, Map<String, String> locked) {
        return pinned(new Dependency(module, VersionSelector.parse("latest")), locked);
    }

    private static @Nullable VersionSelector pinned(Dependency d, Map<String, String> locked) {
        if (d.isWorkspace() || d.isGit() || d.isPath() || d.isFile()) return null;
        String version = locked.get(d.packageKey());
        if (version == null || version.isBlank()) version = locked.get(d.module());
        return version == null || version.isBlank() ? null : new VersionSelector.Exact("=" + version, version);
    }
}
