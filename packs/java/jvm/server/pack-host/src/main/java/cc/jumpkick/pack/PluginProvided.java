// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.PluginBuild;
import cc.jumpkick.runtime.base.ProvidedJars;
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
    static Jars plan(
            Members.Member m,
            JkBuild b,
            Resolutions.Resolved r,
            RepoGroup repos,
            Planner.Picked picked,
            boolean testsRun)
            throws IOException, InterruptedException {
        List<PluginContributions.Provided> entries = entries(b, m.dir(), testsRun);
        if (entries.isEmpty()) return Jars.NONE;
        Map<String, Path> fetched = fetched(entries, m, b, r, repos);
        for (Path tool : fetched.values()) picked.readTool(tool);
        return split(entries, fetched, m.name());
    }

    /** Whether the plugins of {@code b} at {@code dir} put jars on its main compile that its lock lists no rows for. */
    static boolean compiles(JkBuild b, Path dir) {
        return PluginContributions.providedClasspath(b, dir).stream().anyMatch(p -> !p.testOnly() && !p.runtimeOnly());
    }

    private static List<PluginContributions.Provided> entries(JkBuild b, Path dir, boolean testsRun) {
        if (!Plugins.anyActive(b, dir)) return List.of();
        List<PluginContributions.Provided> out = new ArrayList<>();
        for (PluginContributions.Provided p : PluginContributions.providedClasspath(b, dir)) {
            if (testsRun || !p.runtimeOnly()) out.add(p);
        }
        return out;
    }

    /** The tools {@code entries} name, as {@code m}'s lock pins them: artifact name to path. */
    private static Map<String, Path> fetched(
            List<PluginContributions.Provided> entries,
            Members.Member m,
            JkBuild b,
            Resolutions.Resolved r,
            RepoGroup repos)
            throws IOException, InterruptedException {
        Set<String> names = new LinkedHashSet<>();
        for (PluginContributions.Provided p : entries) names.add(p.dependency());
        PluginBuild.StepTools tools = new PluginBuild.StepTools();
        return tools.fetch(tools.named(b, m.dir(), r.lock(), names), JkStores.storeCas(), r.lock(), repos);
    }

    /**
     * The provided jars of {@code m}'s compiles as an IDE's libraries, each named for its tool and
     * its path in it. What the test JVMs alone run on (a whole IntelliJ distribution) is not one: no
     * code compiles against it, and an import would fetch it.
     */
    static List<ProvidedJars.Jar> libraries(Members.Member m, Resolutions.Resolved r, RepoGroup repos)
            throws IOException, InterruptedException {
        List<PluginContributions.Provided> entries = entries(m.build(), m.dir(), false);
        if (entries.isEmpty()) return List.of();
        Map<String, Path> fetched = fetched(entries, m, m.build(), r, repos);
        List<ProvidedJars.Jar> out = new ArrayList<>();
        for (PluginContributions.Provided p : entries) {
            Path tool = tool(p, fetched, m.name());
            for (Path jar : jars(p, tool)) {
                String name = jar.equals(tool)
                        ? p.dependency()
                        : p.dependency() + "/" + tool.relativize(jar).toString().replace('\\', '/');
                out.add(new ProvidedJars.Jar(name, jar, p.testOnly()));
            }
        }
        return out;
    }

    private static Path tool(PluginContributions.Provided p, Map<String, Path> fetched, String member)
            throws IOException {
        Path tool = fetched.get(p.dependency());
        if (tool == null) {
            throw new IOException("[[contribute.provided-classpath]] `" + p.dependency()
                    + "`: no step dependency of that name resolved for " + member);
        }
        return tool;
    }

    /** The jars of {@code p}, whose tool is at {@code tool}: what its globs match in it, else the tool itself. */
    private static List<Path> jars(PluginContributions.Provided p, Path tool) throws IOException {
        if (p.jars().isEmpty()) return List.of(tool);
        List<Path> out = new ArrayList<>();
        for (String glob : p.jars()) out.addAll(matching(tool, glob));
        return out;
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
            Path tool = tool(p, fetched, member);
            List<Path> jars = jars(p, tool);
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

    /**
     * Whether a jar of {@code lane} registers an implementation of a JUnit Platform launcher
     * interface ({@link LauncherServices}: IntelliJ's test framework's session listener). The
     * launcher then loads with the tests' class path, where that implementation can see the
     * interface, not below it beside jk's runner.
     */
    static boolean plugsIntoLauncher(Lane lane) {
        return LauncherServices.registeredOn(lane.paths());
    }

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
