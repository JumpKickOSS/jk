// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.PluginBuild;
import java.io.IOException;
import java.nio.file.FileSystems;
import java.nio.file.Path;
import java.nio.file.PathMatcher;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.jar.JarFile;
import org.jspecify.annotations.Nullable;

/**
 * The jars a member's carried plugins put on its classpaths without making them dependencies
 * ({@code [[contribute.provided-classpath]]}: the IntelliJ Platform's modules to compile against,
 * the IDE distribution its tests run in, the platform test framework). Each names a step tool the
 * lock pins, fetched as the lock names it, whole or globbed out of the tool's directory (an
 * unpacked archive, a resolved closure). They join the classpaths by scope, as jk's engine adds
 * them: {@code compile} the main compile, the test compile and the test JVMs; {@code compile-only}
 * the two compiles; {@code test} the test compile and the test JVMs; {@code test-runtime} the test
 * JVMs alone, and only when tests run, so a build that compiles fetches no distribution. They are
 * never on the runtime classpath or in an artifact.
 *
 * <p>An action that reads them takes one input per tool, keyed by the tool's content ({@link
 * Plugins#toolDigest}), and the jars' paths in its spec ({@link #SPEC}), which the compile and test
 * workers add after the classpath jkd hands them. A member whose plugins provide nothing pays a
 * read of its manifest's plugin tables and nothing else.
 */
final class PluginProvided {

    private PluginProvided() {}

    /** The input role of a provided tool, by its artifact name and content digest. */
    static final String ROLE = "provided";

    /** The spec field listing the provided jars, in classpath order. */
    static final String SPEC = "providedClasspath";

    /** The jars one classpath gets: the inputs that key them and their paths, in order. */
    record Lane(List<Object> inputs, List<String> paths) {
        static final Lane NONE = new Lane(List.of(), List.of());

        /** The spec value: the paths, or null when there are none. */
        @Nullable
        List<Object> spec() {
            return paths.isEmpty() ? null : new ArrayList<>(paths);
        }
    }

    /** The main compile's, the test compile's and the test JVMs' provided jars. */
    record Jars(Lane compile, Lane testCompile, Lane testRuntime) {
        static final Jars NONE = new Jars(Lane.NONE, Lane.NONE, Lane.NONE);
    }

    /**
     * What {@code m}'s carried plugins provide, fetched through {@code repos} as its lock pins the
     * tools; the {@code test-runtime} entries only when {@code testsRun}.
     */
    static Jars plan(Members.Member m, JkBuild b, Resolutions.Resolved r, RepoGroup repos, boolean testsRun)
            throws IOException, InterruptedException {
        if (!Plugins.anyActive(b, m.dir())) return Jars.NONE;
        List<PluginContributions.Provided> entries = new ArrayList<>();
        for (PluginContributions.Provided p : PluginContributions.providedClasspath(b, m.dir())) {
            if (testsRun || !p.runtimeOnly()) entries.add(p);
        }
        if (entries.isEmpty()) return Jars.NONE;
        Set<String> names = new LinkedHashSet<>();
        for (PluginContributions.Provided p : entries) names.add(p.dependency());
        PluginBuild.StepTools tools = new PluginBuild.StepTools();
        Path lock = Plugins.materializedLock(r);
        Map<String, Path> fetched =
                tools.fetch(tools.named(b, m.dir(), lock, names), b, JkStores.storeCas(), lock, repos);
        return split(entries, fetched, m.name());
    }

    /**
     * {@code entries} over the tools {@code fetched} (artifact name to path), each jar on the lanes
     * its scope reaches; {@code member} names the member in the error for a tool that is missing.
     */
    static Jars split(List<PluginContributions.Provided> entries, Map<String, Path> fetched, String member)
            throws IOException {
        Builder compile = new Builder();
        Builder testCompile = new Builder();
        Builder testRuntime = new Builder();
        for (PluginContributions.Provided p : entries) {
            Path tool = fetched.get(p.dependency());
            if (tool == null) {
                throw new IOException("[[contribute.provided-classpath]] `" + p.dependency()
                        + "`: no step dependency of that name resolved for " + member);
            }
            List<Path> jars = new ArrayList<>();
            if (p.jars().isEmpty()) jars.add(tool);
            for (String glob : p.jars()) jars.addAll(matching(tool, glob));
            Object input = J.obj("role", ROLE, "name", p.dependency(), "digest", "sha256:" + Plugins.toolDigest(tool));
            if (!p.testOnly() && !p.runtimeOnly()) compile.add(input, jars);
            if (!p.runtimeOnly()) testCompile.add(input, jars);
            if (!p.compileOnly()) testRuntime.add(input, jars);
        }
        return new Jars(compile.lane(), testCompile.lane(), testRuntime.lane());
    }

    /** The provided jars a worker's spec lists ({@link #SPEC}). */
    static List<Path> paths(Map<String, Object> spec) {
        List<Path> out = new ArrayList<>();
        for (String p : J.strs(spec, SPEC)) out.add(Path.of(p));
        return out;
    }

    /**
     * A compile's classpath as every compiler gets it (javac and Scala's joint compile, kotlinc,
     * groovyc, KSP): what jkd hands as the classpath, then the provided jars its spec lists, once
     * each.
     */
    static List<Path> compileClasspath(PackWorkerMain.Exec x, Map<String, Object> spec) {
        Set<Path> out = new LinkedHashSet<>(x.inputs("classpath"));
        out.addAll(paths(spec));
        return new ArrayList<>(out);
    }

    /**
     * The inputs of a javac compile that key its classpath: its {@code classpath} entries and the
     * provided tools ({@link #ROLE}). A Kotlin, Groovy or KSP compile ahead of it reads the same
     * classpath, so it takes these too, with the provided jars' paths in its spec ({@link #SPEC}).
     */
    static List<Object> classpathInputs(List<Object> javacInputs) {
        List<Object> out = new ArrayList<>();
        for (Object o : javacInputs) {
            if (o instanceof Map<?, ?> in && ("classpath".equals(in.get("role")) || ROLE.equals(in.get("role")))) {
                out.add(in);
            }
        }
        return out;
    }

    private static final Map<String, Boolean> PLUGS = new ConcurrentHashMap<>();

    /**
     * Whether a jar of {@code lane} registers an implementation of a JUnit Platform launcher
     * interface ({@code META-INF/services/org.junit.platform.launcher.*}: IntelliJ's test framework's
     * session listener). The launcher then loads with the tests' class path, where that
     * implementation can see the interface, not below it beside jk's runner. Memoized per jar.
     */
    static boolean plugsIntoLauncher(Lane lane) {
        for (String jar : lane.paths()) {
            if (PLUGS.computeIfAbsent(jar, PluginProvided::registersLauncherService)) return true;
        }
        return false;
    }

    private static boolean registersLauncherService(String jar) {
        if (!jar.endsWith(".jar")) return false;
        try (JarFile j = new JarFile(jar)) {
            var entries = j.entries();
            while (entries.hasMoreElements()) {
                if (entries.nextElement().getName().startsWith(LAUNCHER_SERVICES)) return true;
            }
        } catch (IOException e) {
            return false; // not a jar the test JVM can read either
        }
        return false;
    }

    private static final String LAUNCHER_SERVICES = "META-INF/services/org.junit.platform.launcher.";

    private static final class Builder {
        private final List<Object> inputs = new ArrayList<>();
        private final Set<String> paths = new LinkedHashSet<>();

        void add(Object input, List<Path> jars) {
            if (!inputs.contains(input)) inputs.add(input);
            for (Path j : jars) paths.add(j.toString());
        }

        Lane lane() {
            return inputs.isEmpty() ? Lane.NONE : new Lane(List.copyOf(inputs), List.copyOf(paths));
        }
    }

    private static final Map<String, List<Path>> MATCHED = new ConcurrentHashMap<>();

    /**
     * The regular files under {@code dir} whose slashed relative path matches {@code glob} ({@code
     * *} within a segment, {@code **} across), sorted by that path; memoized, the tools being
     * content-addressed directories.
     */
    static List<Path> matching(Path dir, String glob) throws IOException {
        String memo = dir + "\n" + glob;
        List<Path> known = MATCHED.get(memo);
        if (known != null) return known;
        PathMatcher matcher = FileSystems.getDefault().getPathMatcher("glob:" + glob);
        List<String> rels = new ArrayList<>();
        PathUtil.forEachRegularFile(dir, (file, attrs) -> {
            String rel = dir.relativize(file).toString().replace('\\', '/');
            if (matcher.matches(Path.of(rel))) rels.add(rel);
        });
        rels.sort(null);
        List<Path> out = new ArrayList<>(rels.size());
        for (String rel : rels) out.add(dir.resolve(rel));
        List<Path> fixed = List.copyOf(out);
        MATCHED.put(memo, fixed);
        return fixed;
    }
}
