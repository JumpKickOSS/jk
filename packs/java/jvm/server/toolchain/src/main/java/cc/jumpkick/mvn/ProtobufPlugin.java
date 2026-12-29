// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.PluginConfig;
import java.io.IOException;
import java.nio.file.FileSystems;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.PathMatcher;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.apache.maven.model.Dependency;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/**
 * {@code protobuf-maven-plugin} — xolstice's or ascopes' — is the {@code [java.protobuf]} preset on a
 * module that owns {@code .proto} sources: {@code <protocArtifact>}'s version or {@code
 * <protocVersion>} is {@code version} (the protobuf-java dependency's when the POM names no
 * protoc), {@code <protoSourceRoot>} or the {@code <sourceDirectories>} are {@code src}, the
 * {@code <excludes>} of the plugin and of its {@code compile} executions are {@code exclude}, a
 * {@code test-compile} execution's protos ({@code <protoTestSourceRoot>}, else {@code
 * src/test/proto}) are {@code test-src}, its {@code <excludes>} {@code test-exclude} (with {@code
 * src = []} when the module has test protos alone), and the
 * protoc plugin the {@code compile-custom} goal runs (gRPC's) is the {@code [java.protobuf.<pluginId>]}
 * entry — {@code <pluginArtifact>}'s {@code group:artifact:version} as {@code plugin},
 * {@code <pluginParameter>}'s comma-separated items as {@code options} — and each of ascopes'
 * {@code <binaryMavenPlugins>} is the entry named for its artifact less {@code protoc-gen-}
 * ({@code io.grpc:protoc-gen-grpc-java} is {@code [java.protobuf.grpc-java]}), its {@code <options>}
 * the entry's. The plugin's output under
 * {@code target/generated-sources/protobuf} is the preset's contribution, so a build-helper root
 * inside it is not written as an {@code extra-src}; a module the plugin reaches by inheritance
 * without protos of its own gets neither the table nor the root. A {@code replacer} execution
 * rewriting the generated sources is the table's {@code replace} ({@link ReplacerPlugin}).
 */
final class ProtobufPlugin {

    static final String ARTIFACT = "protobuf-maven-plugin";

    /** What an {@code add-source} root inside the output is, for the build-helper row. */
    static final String ADD_SOURCE_ROW = "the [java.protobuf] output; no extra-src needed";

    private static final String NO_PROTOS_ROW =
            "the [java.protobuf] output, but the module has no .proto files; no extra-src";

    /** xolstice's proto root when the POM names none; the {@code [java.protobuf]} preset's own default is {@code proto}. */
    private static final String DEFAULT_SRC = "src/main/proto";

    /** The other plugin of this artifact id, whose default roots are {@code src/<set>/protobuf}. */
    private static final String ASCOPES = "io.github.ascopes";

    private static final String PRESET_SRC = "proto";
    private static final String DEFAULT_OUTPUT = "target/generated-sources/protobuf";
    private static final String PROTOBUF_GROUP = "com.google.protobuf";
    private static final String PROTOBUF_JAVA = "protobuf-java";

    /** The main-codegen goals: xolstice's {@code compile} and {@code compile-custom}, ascopes' {@code generate}. */
    private static final Set<String> GOALS = Set.of("compile", "compile-custom", "generate");

    private static final String CUSTOM_GOAL = "compile-custom";
    private static final String TEST_CUSTOM_GOAL = "test-compile-custom";

    /** The test-codegen goals: xolstice's {@code test-compile} and {@code test-compile-custom}, ascopes' {@code generate-test}. */
    private static final Set<String> TEST_GOALS = Set.of("test-compile", "test-compile-custom", "generate-test");

    /** Maven's test proto root when the POM names none. */
    private static final String DEFAULT_TEST_SRC = "src/test/proto";

    /** The table, null when the module owns no protos, the output roots the plugin fills, the plugins consumed. */
    record Mapped(@Nullable PluginConfig table, Map<String, String> outputRoots, Set<String> consumed) {
        static final Mapped NONE = new Mapped(null, Map.of(), Set.of());
    }

    private ProtobufPlugin() {}

    static Mapped map(Model model, ImportReport.Builder report) {
        Plugin plugin = PluginFacts.plugin(model, ARTIFACT).orElse(null);
        if (plugin == null) return Mapped.NONE;
        Path baseDir = model.getProjectDirectory() == null
                ? null
                : model.getProjectDirectory().toPath();
        List<Xpp3Dom> configs = PluginFacts.configurations(plugin);
        boolean ascopes = ASCOPES.equals(plugin.getGroupId());
        List<String> srcs = sourceRoots(configs, ascopes ? DEFAULT_SRC + "buf" : DEFAULT_SRC, baseDir);
        List<String> excludes = excludes(plugin, GOALS);
        List<Path> protos = new ArrayList<>();
        if (baseDir != null) {
            for (String src : srcs) protos.addAll(protos(baseDir.resolve(src), excludes, report));
        }
        Map<String, String> outputRoots = new LinkedHashMap<>();
        String row = protos.isEmpty() ? NO_PROTOS_ROW : ADD_SOURCE_ROW;
        outputRoots.put(DEFAULT_OUTPUT, row);
        String output = value(configs, "outputDirectory");
        if (output != null) outputRoots.put(SourceTreePlugins.moduleRelative(output, baseDir), row);
        List<String> testExcludes = excludes(plugin, TEST_GOALS);
        List<String> testSrcs = testSourceRoots(plugin, ascopes, baseDir, testExcludes, report);
        if (protos.isEmpty() && testSrcs.isEmpty()) {
            reportElsewhere(srcs, baseDir, report);
            return new Mapped(null, outputRoots, Set.of());
        }

        Map<String, Object> values = new LinkedHashMap<>();
        String version = version(model, configs, report);
        if (version != null) values.put("version", version);
        if (protos.isEmpty()) {
            values.put("src", List.of()); // test protos alone: no main protoc step
        } else if (srcs.size() > 1) {
            values.put("src", srcs);
        } else if (!PRESET_SRC.equals(srcs.getFirst())) {
            values.put("src", srcs.getFirst());
        }
        if (!testSrcs.isEmpty()) values.put("test-src", testSrcs.size() == 1 ? testSrcs.getFirst() : testSrcs);
        if (!excludes.isEmpty()) values.put("exclude", excludes);
        if (!testSrcs.isEmpty() && !testExcludes.isEmpty()) values.put("test-exclude", testExcludes);
        ReplacerPlugin.Mapped replacer = ReplacerPlugin.map(model, mainOutputRoots(plugin, baseDir), baseDir, report);
        if (!replacer.replace().isEmpty()) values.put("replace", replacer.replace());
        Map<String, Map<String, Object>> plugins =
                new LinkedHashMap<>(protocPlugins(plugin, configs, !protos.isEmpty(), !testSrcs.isEmpty(), report));
        plugins.putAll(binaryMavenPlugins(configs, report));
        if (!plugins.isEmpty()) values.put(PluginConfig.ENTRIES, plugins);
        reportOtherGoals(plugin, report);
        PluginElements.report(ARTIFACT, configs, report);
        Set<String> consumed = replacer.consumed() ? Set.of(ReplacerPlugin.ARTIFACT) : Set.of();
        return new Mapped(new PluginConfig("protobuf", values), outputRoots, consumed);
    }

    /**
     * The protoc release: {@code <protocArtifact>}'s version segment ({@code g:a:v:exe:classifier}),
     * else the protobuf-java dependency's, whose release protoc matches. Neither is a Tier-3 row,
     * since {@code [java.protobuf] version} is required and pins protoc in the lockfile.
     */
    private static @Nullable String version(Model model, List<Xpp3Dom> configs, ImportReport.Builder report) {
        String artifact = value(configs, "protocArtifact");
        if (artifact != null) {
            String[] parts = artifact.split(":");
            String version = parts.length >= 3 ? PluginFacts.usable(parts[2]) : null;
            if (version != null) return version;
        }
        String protocVersion = protocVersion(configs);
        if (protocVersion != null && Character.isDigit(protocVersion.charAt(0))) return protocVersion;
        for (Dependency d : model.getDependencies()) {
            if (PROTOBUF_GROUP.equals(d.getGroupId()) && PROTOBUF_JAVA.equals(d.getArtifactId())) {
                String version = PluginFacts.usable(d.getVersion());
                if (version != null) return version;
            }
        }
        String managed = PluginFacts.managedVersion(model, PROTOBUF_GROUP, PROTOBUF_JAVA);
        if (managed != null) return managed;
        report.error(ARTIFACT + ": no protocArtifact or protobuf-java version; set [java.protobuf] version to the"
                + " protoc release");
        return null;
    }

    /** ascopes' {@code <protocVersion>}, which its later releases spell {@code <protoc>}, a value or a {@code <version>} in it. */
    private static @Nullable String protocVersion(List<Xpp3Dom> configs) {
        String version = value(configs, "protocVersion");
        if (version != null) return version;
        for (Xpp3Dom config : configs) {
            Xpp3Dom protoc = config.getChild("protoc");
            if (protoc == null) continue;
            String named = PluginFacts.child(protoc, "version");
            version = named == null ? PluginFacts.usable(protoc.getValue()) : named;
        }
        return version;
    }

    /**
     * A row when the module holds {@code .proto} files and none is where the plugin was taken to read
     * them: without it the module would compile what is generated from nothing.
     */
    private static void reportElsewhere(List<String> srcs, @Nullable Path baseDir, ImportReport.Builder report) {
        if (baseDir == null) return;
        Path sources = baseDir.resolve("src");
        List<Path> elsewhere = protos(sources, List.of(), report);
        if (elsewhere.isEmpty()) return;
        String first = baseDir.relativize(elsewhere.getFirst()).toString().replace('\\', '/');
        report.warning(ARTIFACT + ": no .proto file under " + String.join(", ", srcs) + ", and " + first
                + (elsewhere.size() == 1 ? " is" : " and " + (elsewhere.size() - 1) + " more are")
                + " elsewhere: nothing generates Java from them. If the build does, set [java.protobuf] src");
    }

    /**
     * The protoc plugin {@code compile-custom} or {@code test-compile-custom} runs, as the {@code [java.protobuf.<pluginId>]} entry:
     * {@code <pluginArtifact>} is {@code group:artifact:version:exe:classifier}, whose first three
     * segments are {@code plugin} (the host classifier is the build's, not the POM's). A
     * configured plugin neither goal runs over protos is inert under Maven too, so it writes nothing; one the import cannot name is a row that says what to write.
     */
    private static Map<String, Map<String, Object>> protocPlugins(
            Plugin plugin, List<Xpp3Dom> configs, boolean main, boolean test, ImportReport.Builder report) {
        boolean forMain = main && runs(plugin, CUSTOM_GOAL);
        boolean forTest = test && runs(plugin, TEST_CUSTOM_GOAL);
        if (!forMain && !forTest) return Map.of();
        String pluginId = value(configs, "pluginId");
        String artifact = value(configs, "pluginArtifact");
        String coordinate = artifact == null ? null : gav(artifact);
        String goal = forMain ? CUSTOM_GOAL : TEST_CUSTOM_GOAL;
        if (pluginId == null || coordinate == null) {
            String table = "[java.protobuf." + (pluginId == null ? "<id>" : pluginId) + "]";
            report.error(ARTIFACT + " " + goal + ": protoc plugin "
                    + (pluginId == null ? "has no <pluginId>" : pluginId + " has no resolvable <pluginArtifact>")
                    + "; add " + table + " plugin = \"group:artifact:version\"");
            return Map.of();
        }
        if (main && test && forMain != forTest) {
            report.warning(ARTIFACT + " " + goal + ": [java.protobuf." + pluginId + "] runs on the main protos and the"
                    + " test protos alike; the POM runs it on the " + (forMain ? "main" : "test") + " ones alone");
        }
        Map<String, Object> entry = new LinkedHashMap<>();
        entry.put("plugin", coordinate);
        List<String> options = options(value(configs, "pluginParameter"));
        if (!options.isEmpty()) entry.put("options", options);
        Map<String, Map<String, Object>> plugins = new LinkedHashMap<>();
        plugins.put(pluginId, entry);
        return plugins;
    }

    private static boolean runs(Plugin plugin, String goal) {
        return plugin.getExecutions().stream()
                .anyMatch(execution -> execution.getGoals().contains(goal));
    }

    /**
     * Each of ascopes' {@code <binaryMavenPlugins>} as a {@code [java.protobuf.<id>]} entry, the id its
     * artifact less {@code protoc-gen-}; one Maven skips writes nothing, one without a readable
     * coordinate is a row.
     */
    private static Map<String, Map<String, Object>> binaryMavenPlugins(
            List<Xpp3Dom> configs, ImportReport.Builder report) {
        Map<String, Map<String, Object>> plugins = new LinkedHashMap<>();
        for (Xpp3Dom config : configs) {
            Xpp3Dom declared = config.getChild("binaryMavenPlugins");
            if (declared == null) continue;
            for (Xpp3Dom binary : declared.getChildren()) {
                if (EnvValues.parseBool(PluginFacts.child(binary, "skip")).orElse(false)) continue;
                String group = PluginFacts.child(binary, "groupId");
                String artifact = PluginFacts.child(binary, "artifactId");
                String version = PluginFacts.child(binary, "version");
                if (group == null || artifact == null || version == null) {
                    report.error(ARTIFACT + " <binaryMavenPlugin> " + (artifact == null ? "" : artifact + " ")
                            + "has no full coordinate; add [java.protobuf.<id>] plugin = \"group:artifact:version\"");
                    continue;
                }
                String id = artifact.startsWith("protoc-gen-") ? artifact.substring("protoc-gen-".length()) : artifact;
                Map<String, Object> entry = new LinkedHashMap<>();
                entry.put("plugin", group + ":" + artifact + ":" + version);
                List<String> options = options(PluginFacts.child(binary, "options"));
                if (!options.isEmpty()) entry.put("options", options);
                plugins.put(id, entry);
            }
        }
        return plugins;
    }

    /** A plugin parameter string's comma-separated items. */
    private static List<String> options(@Nullable String parameter) {
        List<String> options = new ArrayList<>();
        if (parameter == null) return options;
        for (String option : parameter.split(",")) {
            if (!option.isBlank()) options.add(option.trim());
        }
        return options;
    }

    /**
     * The module-relative proto roots: xolstice's {@code <protoSourceRoot>}, else ascopes' {@code
     * <sourceDirectories>}, else the plugin's {@code defaultRoot}.
     */
    private static List<String> sourceRoots(List<Xpp3Dom> configs, String defaultRoot, @Nullable Path baseDir) {
        String root = value(configs, "protoSourceRoot");
        if (root != null) return List.of(SourceTreePlugins.moduleRelative(root, baseDir));
        Set<String> roots = directories(configs, "sourceDirectories", baseDir);
        return roots.isEmpty() ? List.of(defaultRoot) : List.copyOf(roots);
    }

    /** The module-relative directories of ascopes' {@code list}. */
    private static Set<String> directories(List<Xpp3Dom> configs, String list, @Nullable Path baseDir) {
        Set<String> roots = new LinkedHashSet<>();
        for (Xpp3Dom config : configs) {
            Xpp3Dom declared = config.getChild(list);
            if (declared == null) continue;
            for (Xpp3Dom dir : declared.getChildren()) {
                String v = PluginFacts.usable(dir.getValue());
                if (v != null) roots.add(SourceTreePlugins.moduleRelative(v, baseDir));
            }
        }
        return roots;
    }

    /** {@code group:artifact:version} out of a plugin artifact coordinate, null when a segment is missing. */
    private static @Nullable String gav(String artifact) {
        String[] parts = artifact.split(":");
        if (parts.length < 3) return null;
        for (int i = 0; i < 3; i++) if (PluginFacts.usable(parts[i]) == null) return null;
        return parts[0].trim() + ":" + parts[1].trim() + ":" + parts[2].trim();
    }

    private static void reportOtherGoals(Plugin plugin, ImportReport.Builder report) {
        Set<String> others = new LinkedHashSet<>();
        for (PluginExecution execution : plugin.getExecutions()) {
            for (String goal : execution.getGoals()) {
                if (!GOALS.contains(goal) && !TEST_GOALS.contains(goal)) others.add(goal);
            }
        }
        if (others.isEmpty()) return;
        report.warning(ARTIFACT + " goals " + String.join(", ", others) + " not imported; [java.protobuf] covers"
                + " compile and test-compile only");
    }

    /**
     * The module-relative roots of the test protos a {@code test-compile} (xolstice) or {@code
     * generate-test} (ascopes) execution compiles: its {@code <protoTestSourceRoot>} or {@code
     * <sourceDirectories>}, else the plugin's default; only roots holding a {@code .proto} file no exclude names, so a test
     * goal over nothing writes no {@code test-src}.
     */
    private static List<String> testSourceRoots(
            Plugin plugin,
            boolean ascopes,
            @Nullable Path baseDir,
            List<String> excludes,
            ImportReport.Builder report) {
        Set<String> roots = new LinkedHashSet<>();
        for (PluginExecution execution : plugin.getExecutions()) {
            if (execution.getGoals().stream().noneMatch(TEST_GOALS::contains)) continue;
            List<Xpp3Dom> configs = new ArrayList<>();
            if (plugin.getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
            if (execution.getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
            String root = value(configs, "protoTestSourceRoot");
            if (root != null) {
                roots.add(SourceTreePlugins.moduleRelative(root, baseDir));
                continue;
            }
            Set<String> declared = directories(configs, "sourceDirectories", baseDir);
            if (declared.isEmpty()) roots.add(ascopes ? DEFAULT_TEST_SRC + "buf" : DEFAULT_TEST_SRC);
            else roots.addAll(declared);
        }
        List<String> out = new ArrayList<>();
        for (String root : roots) {
            if (baseDir != null
                    && !protos(baseDir.resolve(root), excludes, report).isEmpty()) out.add(root);
        }
        return out;
    }

    /**
     * Where the main protos' Java lands: the plugin's default output, and the {@code
     * <outputDirectory>} of its own configuration or of an execution running a main goal — never a
     * {@code test-compile} execution's, whose output the table does not cover.
     */
    private static Set<String> mainOutputRoots(Plugin plugin, @Nullable Path baseDir) {
        Set<String> roots = new LinkedHashSet<>();
        roots.add(DEFAULT_OUTPUT);
        List<Xpp3Dom> configs = new ArrayList<>();
        if (plugin.getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
        for (PluginExecution execution : plugin.getExecutions()) {
            boolean main = execution.getGoals().stream().anyMatch(GOALS::contains);
            if (main && execution.getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
        }
        for (Xpp3Dom config : configs) {
            String output = PluginFacts.child(config, "outputDirectory");
            if (output != null) roots.add(SourceTreePlugins.moduleRelative(output, baseDir));
        }
        return roots;
    }

    /**
     * The {@code <excludes>} the main protos ({@link #GOALS}) or the test protos ({@link
     * #TEST_GOALS}) compile under: the plugin's own configuration and that of every execution running
     * one of {@code goals}, in declaration order without repeats. Each is a root-relative glob as
     * {@code [java.protobuf] exclude} and {@code test-exclude} read it.
     */
    private static List<String> excludes(Plugin plugin, Set<String> goals) {
        List<Xpp3Dom> configs = new ArrayList<>();
        if (plugin.getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
        for (PluginExecution execution : plugin.getExecutions()) {
            boolean runs = execution.getGoals().stream().anyMatch(goals::contains);
            if (runs && execution.getConfiguration() instanceof Xpp3Dom dom) configs.add(dom);
        }
        Set<String> excludes = new LinkedHashSet<>();
        for (Xpp3Dom config : configs) {
            Xpp3Dom declared = config.getChild("excludes");
            if (declared == null) continue;
            for (Xpp3Dom exclude : declared.getChildren()) {
                String glob = PluginFacts.usable(exclude.getValue());
                if (glob != null) excludes.add(glob.trim());
            }
        }
        return List.copyOf(excludes);
    }

    /**
     * The {@code .proto} files under {@code dir} no glob of {@code excludes} names, sorted; empty
     * when it is not a directory. A glob matches the file's path relative to {@code dir}, and one
     * starting {@code **&#47;} matches at the root too, as Maven's {@code <excludes>} do.
     */
    private static List<Path> protos(Path dir, List<String> excludes, ImportReport.Builder report) {
        List<Path> protos = new ArrayList<>();
        if (!Files.isDirectory(dir)) return protos;
        List<PathMatcher> excluded = new ArrayList<>();
        for (String glob : excludes) {
            excluded.add(FileSystems.getDefault().getPathMatcher("glob:" + glob));
            if (glob.startsWith("**/"))
                excluded.add(FileSystems.getDefault().getPathMatcher("glob:" + glob.substring(3)));
        }
        try {
            PathUtil.forEachRegularFile(dir, (path, attrs) -> {
                if (!path.getFileName().toString().endsWith(".proto")) return;
                Path relative = dir.relativize(path);
                for (PathMatcher matcher : excluded) if (matcher.matches(relative)) return;
                protos.add(path);
            });
        } catch (IOException e) {
            report.warning(
                    ARTIFACT + ": could not read " + dir + " (" + e.getMessage() + "); its protos are not imported");
        }
        protos.sort(null);
        return protos;
    }

    /** The last usable value of {@code name} across {@code configs}, so an execution's wins over the plugin's. */
    private static @Nullable String value(List<Xpp3Dom> configs, String name) {
        String found = null;
        for (Xpp3Dom config : configs) {
            String v = PluginFacts.child(config, name);
            if (v != null) found = v;
        }
        return found;
    }
}
