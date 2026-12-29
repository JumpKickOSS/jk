// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.config.JavaTable;
import cc.jumpkick.host.Platform;
import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.Feature;
import cc.jumpkick.model.GitRefSpec;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Jlink;
import cc.jumpkick.model.KotlincConfig;
import cc.jumpkick.model.Layout;
import cc.jumpkick.model.LibDir;
import cc.jumpkick.model.NullnessConfig;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.ReleaseSources;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.SourcesMode;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.util.MinimalToml;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * Renders a {@link JkBuild} as a {@code jk.toml} in jk's format: the identity every language has at
 * the top level ({@code name}, {@code version}, {@code description}), the JVM settings under the
 * pack's table {@code [java]} and its sub-tables (plugin tables, application / native / image /
 * manifest, {@code [java.build]}, {@code [java.javac]}, features, repositories, the dependency
 * tables), and the split tables in their two halves ({@code [test]} and {@code [java.test]},
 * {@code [publish]} and {@code [java.publish]}, {@code [format]} and {@code [java.format]}, a
 * profile's {@code [profiles.<name>.java]}); the workspace lists its {@code members} and keeps its
 * catalog in {@code [workspace.java.dependencies]}. A front end (a module the node pack builds:
 * {@link #renderFrontEnd}) says {@code pack = "node"} and keeps its node settings in {@code [java.node]}.
 * Dep keys within a scope are alphabetized; a table whose every value is its default is not
 * written.
 */
public final class JkBuildRenderer {

    private JkBuildRenderer() {}

    /** The pack's table: every JVM setting of a manifest sits under it. */
    static final String PACK = JavaTable.NAME;

    /** The node pack's id and table, for a module it builds. */
    static final String NODE_PACK = "node";

    /** The header of the pack's sub-table {@code name}, after a blank line: {@code [java.<name>]}. */
    static String header(String name) {
        return "\n[" + PACK + "." + name + "]\n";
    }

    /** {@link #render(JkBuild, LibraryCatalog)} against the bundled catalog. */
    public static String render(JkBuild jkBuild) {
        return render(jkBuild, LibraryCatalog.bundled());
    }

    /**
     * The manifest as TOML. {@code catalog} decides the spelling of a platform-managed dependency:
     * a handle it maps to the dependency's coordinate is written {@code handle = "managed"}, any
     * other {@code handle = "group:artifact"}.
     */
    public static String render(JkBuild jkBuild, LibraryCatalog catalog) {
        Objects.requireNonNull(jkBuild, "jkBuild");
        Objects.requireNonNull(catalog, "catalog");
        StringBuilder sb = new StringBuilder();
        renderProject(sb, jkBuild.project());
        NodeTomlRenderer.renderNodeKey(sb, jkBuild);
        renderInstall(sb, jkBuild.project());
        renderPluginTables(sb, jkBuild);
        renderApplication(sb, jkBuild.applicationOpt().orElse(null));
        renderNative(sb, jkBuild.nativeConfigOpt().orElse(null));
        renderImage(sb, jkBuild.image());
        renderManifest(sb, jkBuild.manifest());
        renderWorkspace(sb, jkBuild);
        renderBuild(sb, jkBuild.build());
        renderBuildInfo(sb, jkBuild.build().buildInfo());
        renderWar(sb, jkBuild.build().war());
        renderJlink(sb, jkBuild.build().jlink());
        renderResources(sb, jkBuild.build().resources());
        TestScanToml.renderJar(sb, jkBuild.build().jarExclude());
        NodeTomlRenderer.renderNode(sb, jkBuild, PACK + ".node");
        NodeTomlRenderer.renderEnv(sb, jkBuild.build().env());
        renderDokka(sb, jkBuild.build().dokka());
        renderResolve(sb, jkBuild.build());
        renderJavac(sb, jkBuild.build().javac());
        renderKotlinc(sb, jkBuild.build().kotlinc());
        renderNullness(sb, jkBuild.build().nullness());
        renderKotlinPlugins(sb, jkBuild.build().kotlinPlugins());
        SplitTables.format(sb, jkBuild.format());
        renderMultiRelease(sb, jkBuild.build().multiRelease());
        SplitTables.profiles(sb, jkBuild);
        renderFeatures(sb, jkBuild);
        SplitTables.publish(sb, jkBuild.publish());
        renderRepositories(sb, jkBuild.repositories());
        renderDependencies(sb, jkBuild, catalog);
        return sb.toString();
    }

    /**
     * As {@link #render(JkBuild, LibraryCatalog)} for a front end: a module whose node build is all
     * it has (a {@code package.json} and no JVM sources), which the node pack builds. It says {@code
     * pack = "node"}, and its node toolchain and settings are the node pack's {@code [node]} table,
     * not the JVM pack's {@code [java] node} / {@code [java.node]}. It has no {@code [java]} table: one
     * would make it a JVM module too, and a dependency on it one on that module's classes.
     */
    static String renderFrontEnd(JkBuild jkBuild) {
        StringBuilder sb = new StringBuilder();
        renderName(sb, jkBuild.project());
        sb.append("pack     = ").append(quote(NODE_PACK)).append('\n');
        NodeTomlRenderer.renderNode(sb, jkBuild, NODE_PACK);
        NodeTomlRenderer.renderEnv(sb, jkBuild.build().env());
        return sb.toString();
    }

    private static void renderName(StringBuilder sb, Project p) {
        sb.append("name     = ").append(quote(p.name())).append('\n');
        sb.append("version  = ").append(quote(p.version())).append('\n');
        if (p.description() != null) {
            // Longer key than the rest of the block; emit unpadded.
            sb.append("description = ").append(quote(p.description())).append('\n');
        }
    }

    /**
     * {@code [java.build] extra-src}, {@code generated-src}, {@code include-src}, {@code exclude-src} and {@code module-services}; {@code [test]} extra source roots and source includes and excludes, the baseline
     * tag filters, the excluded classes and dependencies, the test JVM's flags and system properties,
     * and a {@code [test.suites.<name>]} table per declared suite.
     */
    private static void renderBuild(StringBuilder sb, BuildBlock build) {
        // generated-src roots are extra-src roots too; each is written once, under its own key.
        List<String> extra = build.extraSrc().stream()
                .filter(r -> !build.generatedSrc().contains(r))
                .toList();
        BuildBlock.SourceGlobs globs = build.sourceGlobs();
        boolean filtered = !globs.include().isEmpty() || !globs.exclude().isEmpty();
        if (!build.extraSrc().isEmpty() || build.moduleServices() || filtered) sb.append(header("build"));
        if (!extra.isEmpty()) sb.append("extra-src = ").append(list(extra)).append('\n');
        if (!build.generatedSrc().isEmpty())
            sb.append("generated-src = ").append(list(build.generatedSrc())).append('\n');
        TestScanToml.renderSources(sb, globs.include(), globs.exclude());
        if (build.moduleServices()) sb.append("module-services = true\n");
        SplitTables.test(sb, build);
        SplitTables.suites(sb, build);
    }

    /** {@code [java.build-info]} — the table itself is the declaration; only keys off their defaults are written. */
    private static void renderBuildInfo(StringBuilder sb, BuildBlock.@Nullable BuildInfo info) {
        if (info == null) return;
        sb.append(header(TaskNames.BUILD_INFO));
        if (!info.file().equals(BuildBlock.BuildInfo.DEFAULT_FILE)) {
            sb.append("file = ").append(quote(info.file())).append('\n');
        }
    }

    /** {@code [java.war]}, its keys only when off their defaults. */
    /** {@code [java.resources]}, each list only when non-empty and the delimiters only off their default, then {@code [java.resources.properties]}. */
    private static void renderResources(StringBuilder sb, BuildBlock.Resources resources) {
        if (resources.isEmpty()) return;
        sb.append(header("resources"));
        renderDirList(sb, "dirs", resources.dirs());
        renderDirList(sb, "filtered", resources.filtered());
        renderDirList(sb, "test-dirs", resources.testDirs());
        renderDirList(sb, "test-filtered", resources.testFiltered());
        if (!resources.delimiters().equals(BuildBlock.Resources.DEFAULT_DELIMITERS))
            sb.append("delimiters = ").append(list(resources.delimiters())).append('\n');
        SourceTemplatesToml.render(sb, resources.sourceTemplates());
        SourceTemplatesToml.renderFromClasses(sb, resources.fromClasses());
        if (!resources.properties().isEmpty()) {
            sb.append(header("resources.properties"));
            resources
                    .properties()
                    .forEach((k, v) -> sb.append(MinimalToml.key(k))
                            .append(" = ")
                            .append(quote(v))
                            .append('\n'));
        }
    }

    /** One {@code [[java.kotlin-plugins]]} per plugin, the version the project's Kotlin unless it names one. */
    private static void renderKotlinPlugins(StringBuilder sb, List<BuildBlock.KotlinPluginDecl> plugins) {
        for (BuildBlock.KotlinPluginDecl p : plugins) {
            sb.append("\n[[").append(PACK).append(".kotlin-plugins]]\n");
            sb.append("id = ").append(quote(p.id())).append('\n');
            sb.append("coordinate = ").append(quote(p.coordinate())).append('\n');
            renderDirList(sb, "options", p.options());
        }
    }

    private static void renderDirList(StringBuilder sb, String key, List<String> dirs) {
        if (!dirs.isEmpty()) sb.append(key).append(" = ").append(list(dirs)).append('\n');
    }

    private static void renderWar(StringBuilder sb, BuildBlock.@Nullable War war) {
        if (war == null) return;
        sb.append(header("war"));
        if (war.name() != null) sb.append("name = ").append(quote(war.name())).append('\n');
        if (!war.webapp().equals(BuildBlock.War.DEFAULT_WEBAPP)) {
            sb.append("webapp = ").append(quote(war.webapp())).append('\n');
        }
    }

    /** {@code [java.jlink]}, its keys only when off their defaults. */
    private static void renderJlink(StringBuilder sb, @Nullable Jlink jlink) {
        if (jlink == null) return;
        sb.append(header("jlink"));
        if (!jlink.modules().isEmpty())
            sb.append("modules = ").append(list(jlink.modules())).append('\n');
        if (!jlink.stripDebug()) sb.append("strip-debug = false\n");
        switch (jlink.aotCache()) {
            case AUTO -> {}
            case OFF -> sb.append("aot-cache = false\n");
            case CDS -> sb.append("aot-cache = \"cds\"\n");
        }
        if (!jlink.jvmArgs().isEmpty())
            sb.append("jvm-args = ").append(list(jlink.jvmArgs())).append('\n');
        if (!jlink.args().isEmpty())
            sb.append("args = ").append(list(jlink.args())).append('\n');
        if (jlink.startTimeoutSeconds() != Jlink.DEFAULT_START_TIMEOUT) {
            sb.append("start-timeout = ").append(jlink.startTimeoutSeconds()).append('\n');
        }
        if (!jlink.testStart()) sb.append("test-start = false\n");
        if (!jlink.trainingEnv().isEmpty()) {
            sb.append(header("jlink.training-env"));
            new TreeMap<>(jlink.trainingEnv())
                    .forEach((k, v) -> sb.append(MinimalToml.key(k))
                            .append(" = ")
                            .append(quote(v))
                            .append('\n'));
        }
    }

    /** {@code [java.dokka]} — only when a key is off its default. */
    private static void renderDokka(StringBuilder sb, BuildBlock.Dokka dokka) {
        if (dokka.isDefault()) return;
        sb.append(header("dokka"));
        if (!dokka.version().equals(BuildBlock.Dokka.DEFAULT.version())) {
            sb.append("version = ").append(quote(dokka.version().raw())).append('\n');
        }
        if (dokka.format() != BuildBlock.Dokka.DEFAULT.format()) {
            sb.append("format = ").append(quote(dokka.format().wireName())).append('\n');
        }
    }

    /** {@code [java.multi-release]} — one key per release; a single source root is written as a string, an entry with includes as a table. */
    private static void renderMultiRelease(StringBuilder sb, List<ReleaseSources> releases) {
        if (releases.isEmpty()) return;
        sb.append(header("multi-release"));
        for (ReleaseSources r : releases) {
            String src = r.src().size() == 1 ? quote(r.src().get(0)) : list(r.src());
            String value = r.include().isEmpty() ? src : "{ src = " + src + ", include = " + list(r.include()) + " }";
            sb.append(r.release() + " = " + value + "\n");
        }
    }

    /** {@code { key = "value", "dotted.key" = "value" }} in map order. */
    static String inlineTable(Map<String, String> values) {
        StringBuilder sb = new StringBuilder("{ ");
        boolean first = true;
        for (Map.Entry<String, String> e : values.entrySet()) {
            if (!first) sb.append(", ");
            first = false;
            sb.append(MinimalToml.key(e.getKey())).append(" = ").append(quote(e.getValue()));
        }
        return sb.append(" }").toString();
    }

    /** {@code [java.resolve]} — only the policies (and the lock's platforms) that differ from their defaults. */
    private static void renderResolve(StringBuilder sb, BuildBlock build) {
        boolean platform = build.platformPolicy() != PlatformPolicy.ENFORCED;
        boolean unmapped = build.unmappedPolicy() != UnmappedPolicy.MEDIATE;
        boolean pomRepositories = build.pomRepositories() != PomRepositoriesPolicy.USE;
        boolean lockPlatforms = !build.lockPlatforms().equals(Platform.ALL);
        if (!platform && !unmapped && !pomRepositories && !lockPlatforms) return;
        sb.append(header("resolve"));
        if (platform)
            sb.append("platform = \"").append(build.platformPolicy().wireName()).append("\"\n");
        if (unmapped)
            sb.append("unmapped = \"").append(build.unmappedPolicy().wireName()).append("\"\n");
        if (pomRepositories)
            sb.append("pom-repositories = \"")
                    .append(build.pomRepositories().wireName())
                    .append("\"\n");
        if (lockPlatforms) {
            List<String> words = new ArrayList<>();
            for (Platform p : build.lockPlatforms()) words.add(p.word());
            sb.append("lock-platforms = ").append(list(words)).append('\n');
        }
    }

    /**
     * {@code [java.javac]} — verbatim args, then {@code [java.javac.test]} when compile-test has a table of
     * its own (an empty one is spelled {@code plugins = {}}), then each plugin's options table.
     */
    private static void renderJavac(StringBuilder sb, JavacConfig javac) {
        JavacConfig test = javac.test();
        if (javac.isEmpty() && test == null) return;
        if (!javac.isEmpty()) {
            sb.append(header("javac"));
            if (javac.sourceTarget()) sb.append("source-target = true\n");
            if (!javac.args().isEmpty())
                sb.append("args = ").append(list(javac.args())).append('\n');
        }
        if (test != null) {
            sb.append(header("javac.test"));
            if (test.release() != null)
                sb.append("release = ").append(test.release()).append('\n');
            if (!test.args().isEmpty())
                sb.append("args = ").append(list(test.args())).append('\n');
            if (test.isEmpty() && test.release() == null) sb.append("plugins = {}\n");
            renderJavacPlugins(sb, "[" + PACK + ".javac.test.plugins.", test.plugins());
        }
        renderJavacPlugins(sb, "[" + PACK + ".javac.plugins.", javac.plugins());
    }

    /** {@code [java.kotlinc]}, then {@code [java.kotlinc.test]} when the tests compile with others (none is {@code args = []}). */
    private static void renderKotlinc(StringBuilder sb, KotlincConfig kotlinc) {
        if (!kotlinc.args().isEmpty())
            sb.append(header("kotlinc"))
                    .append("args = ")
                    .append(list(kotlinc.args()))
                    .append('\n');
        KotlincConfig test = kotlinc.test();
        if (test != null)
            sb.append(header("kotlinc.test"))
                    .append("args = ")
                    .append(list(test.args()))
                    .append('\n');
    }

    /** {@code [java.nullness]}, each key only when it is not the default. */
    private static void renderNullness(StringBuilder sb, @Nullable NullnessConfig nullness) {
        if (nullness == null) return;
        sb.append(header("nullness"));
        List<String> include = nullness.include();
        if (include != null) sb.append("include = ").append(list(include)).append('\n');
        if (!nullness.exclude().isEmpty())
            sb.append("exclude = ").append(list(nullness.exclude())).append('\n');
        if (nullness.explicit()) sb.append("explicit = true\n");
        if (nullness.severity() != NullnessConfig.Severity.ERROR)
            sb.append("severity = \"").append(nullness.severity().toml()).append("\"\n");
        if (!nullness.options().isEmpty())
            sb.append("options = ").append(list(nullness.options())).append('\n');
        if (nullness.tests()) sb.append("tests = true\n");
    }

    private static void renderJavacPlugins(StringBuilder sb, String prefix, Map<String, List<String>> plugins) {
        plugins.forEach((name, options) -> {
            sb.append('\n').append(prefix).append(MinimalToml.key(name)).append("]\n");
            if (!options.isEmpty())
                sb.append("options = ").append(list(options)).append('\n');
        });
    }

    /** {@code [java.features] default} when there is a default list, then one {@code [java.features.<name>]} per feature. */
    private static void renderFeatures(StringBuilder sb, JkBuild jkBuild) {
        var features = jkBuild.features();
        if (!features.defaults().isEmpty()) {
            sb.append(header("features"))
                    .append("default = ")
                    .append(list(features.defaults()))
                    .append('\n');
        }
        for (Feature f : features.byName().values()) {
            sb.append(header("features." + MinimalToml.key(f.name())));
            if (!f.deps().isEmpty()) sb.append("deps = ").append(list(f.deps())).append('\n');
            if (!f.features().isEmpty())
                sb.append("features = ").append(list(f.features())).append('\n');
        }
    }

    /** A TOML array of quoted strings. */
    static String list(List<String> values) {
        StringBuilder sb = new StringBuilder("[");
        for (int i = 0; i < values.size(); i++) {
            if (i > 0) sb.append(", ");
            sb.append(quote(values.get(i)));
        }
        return sb.append(']').toString();
    }

    /** {@code [java.manifest]} table — custom jar-manifest attributes, in insertion order. */
    private static void renderManifest(StringBuilder sb, Map<String, String> manifest) {
        if (manifest == null || manifest.isEmpty()) return;
        sb.append(header("manifest"));
        for (Map.Entry<String, String> e : manifest.entrySet()) {
            sb.append(quote(e.getKey()))
                    .append(" = ")
                    .append(quote(e.getValue()))
                    .append('\n');
        }
    }

    /**
     * The identity every language has ({@code name}, {@code version}, {@code description}; {@code
     * pack = "node"} for a front end), then the pack's table {@code [java]}: the group, the JDK, the
     * sources and javadoc modes, the Kotlin, Groovy and Scala versions and the Java level as {@code version}.
     */
    private static void renderProject(StringBuilder sb, Project p) {
        renderName(sb, p);
        sb.append("\n[").append(PACK).append("]\n");
        sb.append("group    = ").append(quote(p.group())).append('\n');
        String jdkTable = JdkTable.render("jdk", p.jdkSpec());
        if (jdkTable == null && p.jdk() != null) jdkTable = JdkTable.fromRetired(p.jdk());
        if (jdkTable != null) {
            sb.append(jdkTable.replaceFirst("^jdk = ", "jdk      = ")).append('\n');
        }
        if (p.layout() != Layout.AUTO) {
            sb.append("layout   = ")
                    .append(quote(p.layout().name().toLowerCase(Locale.ROOT)))
                    .append('\n');
        }
        if (p.sourcesMode() == SourcesMode.ALWAYS) {
            sb.append("sources  = \"always\"\n");
        } else if (p.sourcesMode() == SourcesMode.PUBLISH) {
            sb.append("sources  = true\n");
        }
        // The default (no key) documents a library only when it is published or asked for.
        switch (p.javadocMode()) {
            case STRICT -> sb.append("javadoc  = \"strict\"\n");
            case LENIENT -> sb.append("javadoc  = true\n");
            case DISABLED -> sb.append("javadoc  = false\n");
            case PUBLISH -> {}
        }
        if (p.isKotlin()) {
            sb.append("kotlin   = ")
                    .append(quote(versionLiteral(Objects.requireNonNull(p.kotlin()))))
                    .append('\n');
        }
        // Beside `kotlin` the level is javac's for a mixed module's Java sources.
        if (p.java() > 0) sb.append("version  = ").append(p.java()).append('\n');
        if (p.isGroovy()) {
            sb.append("groovy   = ")
                    .append(quote(versionLiteral(Objects.requireNonNull(p.groovy()))))
                    .append('\n');
        }
        if (p.isScala()) {
            sb.append("scala    = ")
                    .append(quote(versionLiteral(Objects.requireNonNull(p.scala()))))
                    .append('\n');
        }
    }

    /** {@code [java.m2]} and {@code [java.install]}, when off their defaults. */
    private static void renderInstall(StringBuilder sb, Project p) {
        if (!p.m2integration()) sb.append(header("m2")).append("integration = false\n");
        if (p.installDestination() != null) {
            sb.append(header("install"))
                    .append("destination = ")
                    .append(quote(p.installDestination().spelling()))
                    .append('\n');
        }
    }

    /**
     * Every plugin-owned table ({@code [java.spring-boot]}, …), rendered from its manifest schema:
     * keys in schema order, values formatted by type, values equal to their schema default
     * omitted (and absent tri-state keys stay absent) — so the round trip through {@code jk
     * import} stays as minimal as the hand-written Boot renderer was. The table's
     * {@code [<table>.<name>]} entries follow it, each against the manifest's entry schema. Zero
     * framework knowledge lives here.
     */
    private static void renderPluginTables(StringBuilder sb, JkBuild jkBuild) {
        for (PluginConfig config : jkBuild.pluginConfigs().values()) {
            PluginDescriptor manifest = installedManifest(config.id());
            String table = manifest != null ? manifest.table() : config.id();
            Map<String, Object> own = new LinkedHashMap<>(config.values());
            own.remove(PluginConfig.ENTRIES);
            Map<String, Map<String, Object>> entries = config.entries();
            // A table of entries alone has no bare header: one [<table>.<name>] sub-table per entry.
            if (!own.isEmpty() || entries.isEmpty()) {
                sb.append(header(table));
                // No manifest installed here: every value as the model carries it, so the table is
                // never dropped from the file it belongs in.
                renderPluginKeys(sb, manifest == null ? Map.of() : manifest.schema(), own);
            }
            Map<String, PluginDescriptor.SchemaKey> entrySchema = manifest == null || manifest.entrySchema() == null
                    ? Map.of()
                    : manifest.subSchemas().getOrDefault(manifest.entrySchema(), Map.of());
            for (Map.Entry<String, Map<String, Object>> entry : entries.entrySet()) {
                sb.append(header(table + "." + MinimalToml.key(entry.getKey())));
                renderPluginKeys(sb, entrySchema, entry.getValue());
            }
        }
    }

    /**
     * The manifest owning {@code idOrTable}, installing the built-in that owns it first when the
     * store has not shelved its worker yet — an import writes a table before its plugin ever ran,
     * and the table's defaults elide only against the schema. Null when no manifest can be had:
     * a fetch that fails leaves the table rendered from its values.
     */
    public static @Nullable PluginDescriptor installedManifest(String idOrTable) {
        PluginDescriptor manifest = PluginTableRegistry.byIdOrTable(idOrTable);
        if (manifest != null) return manifest;
        PluginTableRegistry.tryFetchMissingBuiltIn(idOrTable);
        return PluginTableRegistry.byIdOrTable(idOrTable);
    }

    /** One table's keys: in schema order minus defaults when a schema is known, else every value as carried. */
    private static void renderPluginKeys(
            StringBuilder sb, Map<String, PluginDescriptor.SchemaKey> schema, Map<String, Object> values) {
        if (schema.isEmpty()) {
            for (Map.Entry<String, Object> e : values.entrySet()) {
                if (PluginConfig.ENTRIES.equals(e.getKey())) continue;
                sb.append(MinimalToml.key(e.getKey())).append(" = ");
                renderPluginValue(sb, e.getValue());
                sb.append('\n');
            }
            return;
        }
        for (var schemaKey : schema.values()) {
            Object value = values.get(schemaKey.name());
            if (value == null || value.equals(schemaKey.normalizedDefault())) continue;
            sb.append(schemaKey.name()).append(" = ");
            renderPluginValue(sb, value);
            sb.append('\n');
        }
    }

    /** A plugin table value by its runtime shape: string, string map, string list, else bare (bool / int). */
    private static void renderPluginValue(StringBuilder sb, Object value) {
        if (value instanceof String str) {
            sb.append(quote(str));
        } else if (value instanceof Map<?, ?> map) {
            Map<String, String> strings = new LinkedHashMap<>();
            map.forEach((k, v) -> strings.put(String.valueOf(k), String.valueOf(v)));
            sb.append(inlineTable(strings));
        } else if (value instanceof List<?> list) {
            sb.append('[');
            for (int i = 0; i < list.size(); i++) {
                if (i > 0) sb.append(", ");
                sb.append(quote(String.valueOf(list.get(i))));
            }
            sb.append(']');
        } else {
            sb.append(value);
        }
    }

    /** {@code [java.application]} table — its presence alone marks the project as an application. */
    private static void renderApplication(StringBuilder sb, JkBuild.@Nullable Application app) {
        if (app == null) return;
        sb.append(header("application"));
        if (app.main() != null)
            sb.append("main       = ").append(quote(app.main())).append('\n');
        if (app.assembly()) sb.append("assembly = true\n");
        if (!app.relocate().isEmpty()) {
            sb.append("relocate = ").append(inlineTable(app.relocate())).append('\n');
        }
        if (app.minified()) sb.append("minified = true\n");
        if (app.nativeImage()) sb.append("native   = true\n");
        if (app.config() != null)
            sb.append("config   = ").append(quote(app.config())).append('\n');
        if (!app.jvmArgs().isEmpty())
            sb.append("jvm-args = ").append(list(app.jvmArgs())).append('\n');
        LibDir libDir = app.libDir();
        if (libDir != null) {
            sb.append("lib-dir  = ")
                    .append(libDir.dir().equals(LibDir.DEFAULT_DIR) ? "true" : quote(libDir.dir()))
                    .append('\n');
            if (!libDir.versions()) sb.append("lib-versions = false\n");
            if (!libDir.exclude().isEmpty())
                sb.append("lib-exclude = ").append(list(libDir.exclude())).append('\n');
        }
    }

    /** {@code [java.native]} table — {@code enabled} defaults true when the table is present. */
    private static void renderNative(StringBuilder sb, JkBuild.@Nullable NativeConfig nc) {
        if (nc == null) return;
        sb.append(header("native"));
        // Omit enabled when SUPPORTED (table presence == enabled true). Emit false / "always".
        if (nc.enabled() == JkBuild.NativeMode.ALWAYS) {
            sb.append("enabled    = \"always\"\n");
        } else if (nc.enabled() == JkBuild.NativeMode.DISABLED) {
            sb.append("enabled    = false\n");
        }
        if (nc.mainClass() != null)
            sb.append("main       = ").append(quote(nc.mainClass())).append('\n');
        if (nc.name() != null)
            sb.append("name       = ").append(quote(nc.name())).append('\n');
        if (!nc.args().isEmpty()) {
            sb.append("args       = [");
            for (int i = 0; i < nc.args().size(); i++) {
                if (i > 0) sb.append(", ");
                sb.append(quote(nc.args().get(i)));
            }
            sb.append("]\n");
        }
        String graal = JdkTable.render("graal     ", nc.graal());
        if (graal != null) sb.append(graal).append('\n');
        // The parser substitutes METADATA_REPOSITORY_DEFAULT for an omitted
        // key, so eliding exactly that selector keeps a round-trip minimal without losing a
        // deliberate pin — `=1.1.4` and `^1` both survive.
        VersionSelector metadata = nc.metadataRepository();
        if (metadata != null && !metadata.raw().equals(JkBuild.NativeConfig.METADATA_REPOSITORY_DEFAULT.raw())) {
            sb.append("metadata-repository = ").append(quote(metadata.raw())).append('\n');
        }
    }

    /** {@code [image]} and {@code [java.image]}: only the keys that are set, in the documented order; no table when none is. */
    private static void renderImage(StringBuilder sb, ImageTable image) {
        StringBuilder core = new StringBuilder();
        StringBuilder jvm = new StringBuilder();
        imageKeys(core, jvm, image);
        if (!core.isEmpty()) sb.append("\n[image]\n").append(core);
        if (!jvm.isEmpty()) sb.append(header("image")).append(jvm);
    }

    private static void imageKeys(StringBuilder sb, StringBuilder jvm, ImageTable image) {
        string(sb, "base", image.base());
        string(sb, "name", image.name());
        string(sb, "user", image.user());
        string(sb, "registry", image.registry());
        string(sb, "tag", image.tag());
        string(jvm, "main", image.main());
        if (!image.ports().isEmpty()) {
            sb.append("ports = [");
            for (int i = 0; i < image.ports().size(); i++) {
                if (i > 0) sb.append(", ");
                sb.append(image.ports().get(i));
            }
            sb.append("]\n");
        }
        if (!image.platforms().isEmpty())
            sb.append("platforms = ").append(list(image.platforms())).append('\n');
        if (!image.env().isEmpty())
            sb.append("env = ").append(inlineTable(image.env())).append('\n');
        if (!image.trainingEnv().isEmpty())
            jvm.append("training-env = ")
                    .append(inlineTable(image.trainingEnv()))
                    .append('\n');
        if (!image.labels().isEmpty())
            sb.append("labels = ").append(inlineTable(image.labels())).append('\n');
        string(sb, "engine", image.dockerExecutable());
        string(jvm, "docker-file", image.dockerFile());
        if (image.aotCache() != null)
            jvm.append("aot-cache = ").append(image.aotCache()).append('\n');
        if (image.referrers() != null)
            sb.append("referrers = ").append(image.referrers()).append('\n');
        if (image.sigstore() != null)
            jvm.append("sigstore = ").append(image.sigstore()).append('\n');
    }

    private static void string(StringBuilder sb, String key, @Nullable String value) {
        if (value != null) sb.append(key).append(" = ").append(quote(value)).append('\n');
    }

    private static void renderWorkspace(StringBuilder sb, JkBuild jkBuild) {
        if (!jkBuild.isWorkspaceRoot()) return;
        sb.append('\n');
        sb.append("[workspace]\n");
        sb.append("members = [");
        List<String> modules = Objects.requireNonNull(jkBuild.workspace()).modules();
        for (int i = 0; i < modules.size(); i++) {
            if (i > 0) sb.append(", ");
            sb.append(quote(modules.get(i)));
        }
        sb.append("]\n");
        Map<String, Workspace.WorkspaceDependency> shared =
                Objects.requireNonNull(jkBuild.workspace()).dependencies();
        if (shared.isEmpty()) return;
        sb.append("\n[workspace.").append(PACK).append(".dependencies]\n");
        for (Map.Entry<String, Workspace.WorkspaceDependency> e : new TreeMap<>(shared).entrySet()) {
            Workspace.WorkspaceDependency entry = e.getValue();
            VersionSelector version =
                    Objects.requireNonNull(entry.version(), "a shared entry the import writes is versioned");
            sb.append(MinimalToml.key(e.getKey()))
                    .append(" = ")
                    .append(quote(entry.module() + ":" + versionLiteral(version)))
                    .append('\n');
        }
    }

    private static void renderRepositories(StringBuilder sb, List<RepositorySpec> repos) {
        if (repos.isEmpty()) return;
        sb.append(header("repositories"));
        for (RepositorySpec r : repos) {
            sb.append(MinimalToml.key(r.name())).append(" = ");
            if (r.releases()
                    && r.snapshots()
                    && !r.blocked()
                    && !r.optional()
                    && r.groups().isEmpty()) {
                sb.append(quote(r.url().toString()));
            } else {
                // Groups, a policy other than Maven's default, a block or an optional repository need the table form.
                sb.append("{ url = ").append(quote(r.url().toString()));
                if (!r.groups().isEmpty()) sb.append(", groups = ").append(list(r.groups()));
                if (!r.releases()) sb.append(", releases = false");
                if (!r.snapshots()) sb.append(", snapshots = false");
                if (r.blocked()) sb.append(", blocked = true");
                if (r.optional()) sb.append(", optional = true");
                sb.append(" }");
            }
            sb.append('\n');
        }
    }

    private static void renderDependencies(StringBuilder sb, JkBuild jkBuild, LibraryCatalog catalog) {
        Map<Scope, List<Dependency>> byScope = jkBuild.dependencies().byScope();
        if (byScope.isEmpty()) return;
        for (Scope scope : new Scope[] {
            Scope.PLATFORM,
            Scope.MANAGED,
            Scope.MAIN,
            Scope.RUNTIME,
            Scope.DEV,
            Scope.TEST_DEV,
            Scope.PROVIDED,
            Scope.TEST,
            Scope.PROCESSOR,
            Scope.TEST_PROCESSOR
        }) {
            // An edge a table implies is the table's to write, not the scope's.
            List<Dependency> deps = byScope.getOrDefault(scope, List.of()).stream()
                    .filter(d -> d.impliedBy() == null)
                    .toList();
            // inherit = false is the test table's whole meaning even when it lists nothing: compile-test
            // then runs no declared processor, as Maven's testCompile without annotationProcessorPaths.
            boolean ownTestPath =
                    scope == Scope.TEST_PROCESSOR && !jkBuild.dependencies().testProcessorsInherit();
            if (deps.isEmpty() && !ownTestPath) continue;
            sb.append(header(scope.tomlSection()));
            if (ownTestPath) sb.append("inherit = false\n");
            for (Dependency d : ordered(scope, deps)) {
                sb.append(renderEntry(d, catalog)).append('\n');
            }
        }
    }

    /**
     * The rows of one scope table. {@code [java.platform-dependencies]} is ordered — the first BOM
     * that manages a module wins — and so are the processor tables, whose processors run in that
     * order; each keeps declaration order and the first row of a key, as a BOM declared twice (once
     * per Gradle configuration) is one BOM. Every other table sorts by the manifest key.
     */
    private static Collection<Dependency> ordered(Scope scope, List<Dependency> deps) {
        if (scope == Scope.PLATFORM || scope == Scope.PROCESSOR || scope == Scope.TEST_PROCESSOR) {
            Map<String, Dependency> first = new LinkedHashMap<>();
            for (Dependency d : deps) first.putIfAbsent(d.library(), d);
            return first.values();
        }
        Map<String, Dependency> sorted = new TreeMap<>();
        for (Dependency d : deps) sorted.put(d.library(), d);
        return sorted.values();
    }

    /** The line of {@code d} in its table, as an imported manifest has it. */
    public static String entry(Dependency d) {
        return renderEntry(d, LibraryCatalog.bundled());
    }

    /**
     * One dependency line, spelled as {@code jk add} writes it: a plain Maven coordinate is one
     * string — the version alone when {@code catalog} maps the key to the coordinate, else
     * {@code group:artifact:version} ({@code managed} / {@code group:artifact} when a platform
     * supplies the version); a workspace edge is its flag; git, classifier, kind, optional and
     * exclusions need the inline table.
     */
    private static String renderEntry(Dependency d, LibraryCatalog catalog) {
        if (plainMavenEdge(d)) {
            boolean catalogHit = catalog.lookup(d.library())
                    .map(m -> m.moduleKey().equals(d.module()))
                    .orElse(false);
            if (d.isPlatformManaged()) {
                return MinimalToml.key(d.library()) + " = "
                        + quote(catalogHit ? Dependency.MANAGED_KEYWORD : d.module());
            }
            String version = versionLiteral(d.version());
            return MinimalToml.key(d.library()) + " = " + quote(catalogHit ? version : d.module() + ":" + version);
        }
        if (d.isWorkspace()) {
            // Shorthand only for the default main kind under the sibling's own name; another
            // handle, a group, kind=tests and optional need the table form.
            String group = d.workspaceGroup();
            String sibling = d.workspaceName() == null ? d.library() : d.workspaceName();
            boolean renamed = !sibling.equals(d.library());
            if (group == null
                    && !renamed
                    && d.kind() == DependencyKind.MAIN
                    && !d.optional()
                    && !d.fixtures()
                    && d.exclusions().isEmpty()) {
                return MinimalToml.key(d.library()) + ".workspace = true";
            }
            StringBuilder ws = new StringBuilder(MinimalToml.key(d.library())).append(" = { workspace = true");
            if (renamed) ws.append(", name = ").append(quote(sibling));
            if (group != null) ws.append(", group = ").append(quote(group));
            if (d.kind() != DependencyKind.MAIN)
                ws.append(", kind = ").append(quote(d.kind().toml()));
            if (d.optional()) ws.append(", optional = true");
            if (d.fixtures()) ws.append(", fixtures = true");
            if (!d.exclusions().isEmpty()) ws.append(", exclude = ").append(list(d.exclusions()));
            return ws.append(" }").toString();
        }
        StringBuilder sb = new StringBuilder();
        sb.append(MinimalToml.key(d.library())).append(" = { ");
        if (d.isGit()) {
            // Pure discovery: JkBuildParser rejects `group`/`name` alongside `git` — the
            // coordinate and version always come from the cloned repo's own jk.toml.
            GitSource s = Objects.requireNonNull(d.gitSource());
            sb.append("git = ").append(quote(s.originalUrl()));
            switch (s.ref()) {
                case GitRefSpec.Tag t -> sb.append(", tag = ").append(quote(t.name()));
                case GitRefSpec.Branch b -> sb.append(", branch = ").append(quote(b.name()));
                case GitRefSpec.Rev r -> sb.append(", rev = ").append(quote(r.sha()));
            }
            if (s.path() != null) sb.append(", path = ").append(quote(s.path()));
            if (s.verifySignature()) sb.append(", verify-signed = true");
        } else {
            sb.append("group = ").append(quote(d.group()));
            if (!d.name().equals(d.library())) {
                sb.append(", name = ").append(quote(d.name()));
            }
            // Platform-managed (versionless — a BOM pins it): no version clause; the
            // parser re-derives the platform-managed marker from its absence.
            if (!d.isPlatformManaged()) {
                sb.append(", version = ").append(quote(versionLiteral(d.version())));
            }
            if (d.classifier() != null) {
                sb.append(", classifier = ").append(quote(d.classifier()));
            }
            if (d.isTestsKind()) {
                sb.append(", kind = ").append(quote(d.kind().toml()));
            }
        }
        if (d.optional()) sb.append(", optional = true");
        if (!d.exclusions().isEmpty()) sb.append(", exclude = ").append(list(d.exclusions()));
        sb.append(" }");
        return sb.toString();
    }

    /** A Maven coordinate with nothing the string forms cannot carry: the main jar, required, unpruned. */
    private static boolean plainMavenEdge(Dependency d) {
        return !d.isWorkspace()
                && !d.isGit()
                && !d.isPath()
                && !d.isFile()
                && d.classifier() == null
                && d.kind() == DependencyKind.MAIN
                && !d.optional()
                && d.exclusions().isEmpty()
                && d.requestedFeatures().isEmpty();
    }

    /**
     * Convert a {@link VersionSelector} into the literal that goes inside {@code version = "..."}.
     * An exact selector is the bare version; every floating selector carries its decoration.
     */
    private static String versionLiteral(VersionSelector v) {
        return switch (v) {
            case VersionSelector.Exact e -> e.version();
            case VersionSelector.Caret c -> "^" + c.version();
            case VersionSelector.Tilde t -> "~" + t.version();
            case VersionSelector.Range r -> r.raw();
            case VersionSelector.Latest l -> "latest";
            case VersionSelector.Snapshot sn -> "snapshot";
        };
    }

    static String quote(String s) {
        return MinimalToml.quote(s);
    }
}
