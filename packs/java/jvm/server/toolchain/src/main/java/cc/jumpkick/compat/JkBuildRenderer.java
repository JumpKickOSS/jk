// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.library.LibraryCatalog;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.Feature;
import cc.jumpkick.model.GitRefSpec;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Jlink;
import cc.jumpkick.model.LibDir;
import cc.jumpkick.model.NullnessConfig;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.Profile;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.ReleaseSources;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.SourcesMode;
import cc.jumpkick.model.SuiteSettings;
import cc.jumpkick.model.TestCache;
import cc.jumpkick.model.TestFailureMode;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.util.MinimalToml;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * Renders a {@link JkBuild} as name-as-key {@code jk.toml}: the project block, plugin tables,
 * application / native / image / manifest, the workspace, {@code [build]} / {@code [test]} source roots,
 * {@code [javac]}, profiles, features, repositories and the dependency tables. Dep keys within a
 * scope are alphabetized; a table whose every value is its default is not written.
 */
public final class JkBuildRenderer {

    private JkBuildRenderer() {}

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
        NodeTomlRenderer.renderNode(sb, jkBuild);
        NodeTomlRenderer.renderEnv(sb, jkBuild.build().env());
        renderDokka(sb, jkBuild.build().dokka());
        renderResolve(sb, jkBuild.build());
        renderJavac(sb, jkBuild.build().javac());
        renderNullness(sb, jkBuild.build().nullness());
        renderFormat(sb, jkBuild.format());
        renderMultiRelease(sb, jkBuild.build().multiRelease());
        renderProfiles(sb, jkBuild);
        renderFeatures(sb, jkBuild);
        renderPublish(sb, jkBuild.publish());
        renderRepositories(sb, jkBuild.repositories());
        renderDependencies(sb, jkBuild, catalog);
        return sb.toString();
    }

    /**
     * {@code [build] extra-src}, {@code generated-src}, {@code include-src}, {@code exclude-src} and {@code module-services}; {@code [test]} extra source roots and source includes and excludes, the baseline
     * tag filters, the excluded classes and dependencies, the test JVM's flags and system properties,
     * and a {@code [test.suites.<name>]} table per declared suite.
     */
    private static void renderBuild(StringBuilder sb, BuildBlock build) {
        // generated-src roots are extra-src roots too; each is written once, under its own key.
        List<String> extra = build.extraSrc().stream()
                .filter(r -> !build.generatedSrc().contains(r))
                .toList();
        BuildBlock.SourceGlobs globs = build.sourceGlobs();
        if (!build.extraSrc().isEmpty()
                || build.moduleServices()
                || !globs.include().isEmpty()
                || !globs.exclude().isEmpty()) sb.append("\n[build]\n");
        if (!extra.isEmpty()) sb.append("extra-src = ").append(list(extra)).append('\n');
        if (!build.generatedSrc().isEmpty())
            sb.append("generated-src = ").append(list(build.generatedSrc())).append('\n');
        if (!globs.include().isEmpty()) sb.append("include-src = ").append(list(globs.include())).append('\n');
        if (!globs.exclude().isEmpty()) sb.append("exclude-src = ").append(list(globs.exclude())).append('\n');
        if (build.moduleServices()) sb.append("module-services = true\n");
        renderTest(sb, build);
        build.testSuites().forEach((suite, spec) -> {
            sb.append("\n[test.suites.").append(suite).append("]\n");
            if (!spec.classes().isEmpty())
                sb.append("classes = ").append(list(spec.classes())).append('\n');
            if (!spec.tags().isEmpty())
                sb.append("tags = ").append(list(spec.tags())).append('\n');
            if (!spec.excludeClasses().isEmpty()) {
                sb.append("exclude-classes = ")
                        .append(list(spec.excludeClasses()))
                        .append('\n');
            }
            if (!spec.excludeTags().isEmpty()) {
                sb.append("exclude-tags = ").append(list(spec.excludeTags())).append('\n');
            }
            SuiteSettings run = spec.settings();
            if (!run.env().isEmpty())
                sb.append("env = ").append(inlineTable(run.env())).append('\n');
            if (!run.jvmArgs().isEmpty())
                sb.append("jvm-args = ").append(list(run.jvmArgs())).append('\n');
            if (!run.systemProperties().isEmpty()) {
                sb.append("system-properties = ")
                        .append(inlineTable(run.systemProperties()))
                        .append('\n');
            }
            if (run.timeoutMs() != null)
                sb.append("timeout = \"").append(run.timeoutMs()).append("ms\"\n");
            if (spec.explicit()) sb.append("explicit = true\n");
        });
    }

    private static void renderTest(StringBuilder sb, BuildBlock build) {
        if (build.testExtraSrc().isEmpty()
                && build.fixtures() == null
                && build.testExcludeClasses().isEmpty()
                && build.testScan().isDefault()
                && build.testExcludeSrc().isEmpty()
                && build.sourceGlobs().testInclude().isEmpty()
                && build.testExcludeDependencies().isEmpty()
                && build.testFailures() == TestFailureMode.FAIL
                && build.testFastMethodBudgetMs() == 0
                && build.testIdleTimeoutMs() == 0
                && build.testCache() == TestCache.CLASS
                && build.testJvm().isEmpty()
                && build.testEnv().isEmpty()) {
            return;
        }
        sb.append("\n[test]\n");
        if (build.fixtures() != null)
            sb.append("fixtures = ")
                    .append(
                            build.fixtures().equals(BuildBlock.DEFAULT_FIXTURES)
                                    ? "true"
                                    : quote(Objects.requireNonNull(build.fixtures())))
                    .append('\n');
        if (!build.testExtraSrc().isEmpty())
            sb.append("extra-src = ").append(list(build.testExtraSrc())).append('\n');
        if (!build.sourceGlobs().testInclude().isEmpty())
            sb.append("include-src = ").append(list(build.sourceGlobs().testInclude())).append('\n');
        if (!build.testExcludeSrc().isEmpty())
            sb.append("exclude-src = ").append(list(build.testExcludeSrc())).append('\n');
        if (!build.testExcludeClasses().isEmpty())
            sb.append("exclude-classes = ")
                    .append(list(build.testExcludeClasses()))
                    .append('\n');
        TestScanToml.render(sb, build.testScan());
        if (!build.testExcludeDependencies().isEmpty())
            sb.append("exclude-dependencies = ")
                    .append(list(build.testExcludeDependencies()))
                    .append('\n');
        if (build.testFailures() != TestFailureMode.FAIL)
            sb.append("failures = ")
                    .append(quote(build.testFailures().wireName()))
                    .append('\n');
        long budget = build.testFastMethodBudgetMs();
        if (budget > 0)
            sb.append("fast-method-budget = ")
                    .append(quote(budget % 1000 == 0 ? budget / 1000 + "s" : budget + "ms"))
                    .append('\n');
        if (build.testCache() != TestCache.CLASS)
            sb.append("cache = ").append(quote(build.testCache().wireName())).append("\n");
        long idle = build.testIdleTimeoutMs();
        if (idle > 0)
            sb.append("idle-timeout = ")
                    .append(quote(idle % 1000 == 0 ? idle / 1000 + "s" : idle + "ms"))
                    .append('\n');
        if (build.testJvm().classesPerJvm() > 0)
            sb.append("classes-per-jvm = ")
                    .append(build.testJvm().classesPerJvm())
                    .append('\n');
        if (!build.testJvm().jvmArgs().isEmpty())
            sb.append("jvm-args = ").append(list(build.testJvm().jvmArgs())).append('\n');
        if (!build.testJvm().systemProperties().isEmpty()) {
            sb.append("system-properties = ")
                    .append(inlineTable(build.testJvm().systemProperties()))
                    .append('\n');
        }
        if (!build.testEnv().isEmpty())
            sb.append("env = ").append(envArray(build.testEnv())).append('\n');
    }

    /** {@code [test] env}: a bare name forwards, a one-entry table sets. */
    private static String envArray(List<EnvDecl> decls) {
        List<String> items = new ArrayList<>();
        for (EnvDecl d : decls) {
            items.add(
                    switch (d) {
                        case EnvDecl.Forward f -> quote(f.name());
                        case EnvDecl.Set set -> inlineTable(Map.of(set.name(), set.value()));
                    });
        }
        return "[" + String.join(", ", items) + "]";
    }

    /** {@code [build-info]} — the table itself is the declaration; only keys off their defaults are written. */
    private static void renderBuildInfo(StringBuilder sb, BuildBlock.@Nullable BuildInfo info) {
        if (info == null) return;
        sb.append("\n[build-info]\n");
        if (!info.file().equals(BuildBlock.BuildInfo.DEFAULT_FILE)) {
            sb.append("file = ").append(quote(info.file())).append('\n');
        }
        if (info.buildTime()) sb.append("time = \"build\"\n");
    }

    /** {@code [war]}, its keys only when off their defaults. */
    /** {@code [resources]}, each list only when non-empty and the delimiters only off their default, then {@code [resources.properties]}. */
    private static void renderResources(StringBuilder sb, BuildBlock.Resources resources) {
        if (resources.isEmpty()) return;
        sb.append("\n[resources]\n");
        renderDirList(sb, "dirs", resources.dirs());
        renderDirList(sb, "filtered", resources.filtered());
        renderDirList(sb, "test-dirs", resources.testDirs());
        renderDirList(sb, "test-filtered", resources.testFiltered());
        if (!resources.delimiters().equals(BuildBlock.Resources.DEFAULT_DELIMITERS))
            sb.append("delimiters = ").append(list(resources.delimiters())).append('\n');
        SourceTemplatesToml.render(sb, resources.sourceTemplates());
        SourceTemplatesToml.renderFromClasses(sb, resources.fromClasses());
        if (!resources.properties().isEmpty()) {
            sb.append("\n[resources.properties]\n");
            resources
                    .properties()
                    .forEach((k, v) ->
                            sb.append(safeKey(k)).append(" = ").append(quote(v)).append('\n'));
        }
    }

    private static void renderDirList(StringBuilder sb, String key, List<String> dirs) {
        if (!dirs.isEmpty()) sb.append(key).append(" = ").append(list(dirs)).append('\n');
    }

    private static void renderWar(StringBuilder sb, BuildBlock.@Nullable War war) {
        if (war == null) return;
        sb.append("\n[war]\n");
        if (war.name() != null) sb.append("name = ").append(quote(war.name())).append('\n');
        if (!war.webapp().equals(BuildBlock.War.DEFAULT_WEBAPP)) {
            sb.append("webapp = ").append(quote(war.webapp())).append('\n');
        }
    }

    /** {@code [jlink]}, its keys only when off their defaults. */
    private static void renderJlink(StringBuilder sb, @Nullable Jlink jlink) {
        if (jlink == null) return;
        sb.append("\n[jlink]\n");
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
            sb.append("\n[jlink.training-env]\n");
            new TreeMap<>(jlink.trainingEnv())
                    .forEach((k, v) ->
                            sb.append(safeKey(k)).append(" = ").append(quote(v)).append('\n'));
        }
    }

    /** {@code [dokka]} — only when a key is off its default. */
    private static void renderDokka(StringBuilder sb, BuildBlock.Dokka dokka) {
        if (dokka.isDefault()) return;
        sb.append("\n[dokka]\n");
        if (!dokka.version().equals(BuildBlock.Dokka.DEFAULT.version())) {
            sb.append("version = ").append(quote(dokka.version().raw())).append('\n');
        }
        if (dokka.format() != BuildBlock.Dokka.DEFAULT.format()) {
            sb.append("format = ").append(quote(dokka.format().wireName())).append('\n');
        }
    }

    /** {@code [multi-release]} — one key per release; a single source root is written as a string, an entry with includes as a table. */
    private static void renderMultiRelease(StringBuilder sb, List<ReleaseSources> releases) {
        if (releases.isEmpty()) return;
        sb.append("\n[multi-release]\n");
        for (ReleaseSources r : releases) {
            String src = r.src().size() == 1 ? quote(r.src().get(0)) : list(r.src());
            String value = r.include().isEmpty() ? src : "{ src = " + src + ", include = " + list(r.include()) + " }";
            sb.append(r.release() + " = " + value + "\n");
        }
    }

    /** {@code { key = "value", "dotted.key" = "value" }} in map order. */
    private static String inlineTable(Map<String, String> values) {
        StringBuilder sb = new StringBuilder("{ ");
        boolean first = true;
        for (Map.Entry<String, String> e : values.entrySet()) {
            if (!first) sb.append(", ");
            first = false;
            sb.append(safeKey(e.getKey())).append(" = ").append(quote(e.getValue()));
        }
        return sb.append(" }").toString();
    }

    /** {@code [resolve]} — only the policies that differ from their defaults. */
    private static void renderResolve(StringBuilder sb, BuildBlock build) {
        boolean platform = build.platformPolicy() != PlatformPolicy.ENFORCED;
        boolean unmapped = build.unmappedPolicy() != UnmappedPolicy.MEDIATE;
        boolean pomRepositories = build.pomRepositories() != PomRepositoriesPolicy.USE;
        if (!platform && !unmapped && !pomRepositories) return;
        sb.append("\n[resolve]\n");
        if (platform)
            sb.append("platform = \"").append(build.platformPolicy().wireName()).append("\"\n");
        if (unmapped)
            sb.append("unmapped = \"").append(build.unmappedPolicy().wireName()).append("\"\n");
        if (pomRepositories)
            sb.append("pom-repositories = \"")
                    .append(build.pomRepositories().wireName())
                    .append("\"\n");
    }

    /**
     * {@code [javac]} — verbatim args, then {@code [javac.test]} when compile-test has a table of
     * its own (an empty one is spelled {@code plugins = {}}), then each plugin's options table.
     */
    private static void renderJavac(StringBuilder sb, JavacConfig javac) {
        JavacConfig test = javac.test();
        if (javac.isEmpty() && test == null) return;
        if (!javac.isEmpty()) {
            sb.append("\n[javac]\n");
            if (javac.sourceTarget()) sb.append("source-target = true\n");
            if (!javac.args().isEmpty())
                sb.append("args = ").append(list(javac.args())).append('\n');
        }
        if (test != null) {
            sb.append("\n[javac.test]\n");
            if (test.release() != null)
                sb.append("release = ").append(test.release()).append('\n');
            if (!test.args().isEmpty())
                sb.append("args = ").append(list(test.args())).append('\n');
            if (test.isEmpty() && test.release() == null) sb.append("plugins = {}\n");
            renderJavacPlugins(sb, "[javac.test.plugins.", test.plugins());
        }
        renderJavacPlugins(sb, "[javac.plugins.", javac.plugins());
    }

    /** {@code [nullness]}, each key only when it is not the default. */
    private static void renderNullness(StringBuilder sb, @Nullable NullnessConfig nullness) {
        if (nullness == null) return;
        sb.append("\n[nullness]\n");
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

    /** {@code [format]}, each key only when it is set. */
    private static void renderFormat(StringBuilder sb, JkBuild.FormatConfig format) {
        if (format.equals(JkBuild.FormatConfig.EMPTY)) return;
        sb.append("\n[format]\n");
        if (format.style() != null)
            sb.append("style = \"").append(format.style()).append("\"\n");
        if (format.java() != null) sb.append("java = \"").append(format.java()).append("\"\n");
        if (format.kotlin() != null)
            sb.append("kotlin = \"").append(format.kotlin()).append("\"\n");
        if (format.enforce()) sb.append("enforce = true\n");
    }

    private static void renderJavacPlugins(StringBuilder sb, String prefix, Map<String, List<String>> plugins) {
        plugins.forEach((name, options) -> {
            sb.append('\n').append(prefix).append(safeKey(name)).append("]\n");
            if (!options.isEmpty())
                sb.append("options = ").append(list(options)).append('\n');
        });
    }

    /** One {@code [profiles.<name>]} per profile: {@code inherits}, {@code javac}, {@code jvm-args}. */
    private static void renderProfiles(StringBuilder sb, JkBuild jkBuild) {
        for (Profile p : jkBuild.profiles().byName().values()) {
            sb.append("\n[profiles.").append(safeKey(p.name())).append("]\n");
            if (p.inherits() != null)
                sb.append("inherits = ").append(quote(p.inherits())).append('\n');
            if (!p.javacArgs().isEmpty())
                sb.append("javac = ").append(list(p.javacArgs())).append('\n');
            if (!p.jvmArgs().isEmpty())
                sb.append("jvm-args = ").append(list(p.jvmArgs())).append('\n');
        }
    }

    /** {@code [features] default} when there is a default list, then one {@code [features.<name>]} per feature. */
    private static void renderFeatures(StringBuilder sb, JkBuild jkBuild) {
        var features = jkBuild.features();
        if (!features.defaults().isEmpty()) {
            sb.append("\n[features]\ndefault = ")
                    .append(list(features.defaults()))
                    .append('\n');
        }
        for (Feature f : features.byName().values()) {
            sb.append("\n[features.").append(safeKey(f.name())).append("]\n");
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

    /** {@code [manifest]} table — custom jar-manifest attributes, in insertion order. */
    private static void renderManifest(StringBuilder sb, Map<String, String> manifest) {
        if (manifest == null || manifest.isEmpty()) return;
        sb.append("\n[manifest]\n");
        for (Map.Entry<String, String> e : manifest.entrySet()) {
            sb.append(quote(e.getKey()))
                    .append(" = ")
                    .append(quote(e.getValue()))
                    .append('\n');
        }
    }

    private static void renderProject(StringBuilder sb, Project p) {
        sb.append("group    = ").append(quote(p.group())).append('\n');
        sb.append("name     = ").append(quote(p.name())).append('\n');
        sb.append("version  = ").append(quote(p.version())).append('\n');
        if (p.description() != null) {
            // Longer key than the rest of the block; emit unpadded.
            sb.append("description = ").append(quote(p.description())).append('\n');
        }
        String jdkTable = JdkTable.render(p.jdkSpec());
        if (jdkTable == null && p.jdk() != null) jdkTable = JdkTable.fromRetired(p.jdk());
        if (jdkTable != null) {
            sb.append(jdkTable.replaceFirst("^jdk = ", "jdk      = ")).append('\n');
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
        if (p.java() > 0) sb.append("java     = ").append(p.java()).append('\n');
        if (p.isScala()) {
            sb.append("scala    = ")
                    .append(quote(versionLiteral(Objects.requireNonNull(p.scala()))))
                    .append('\n');
        }
        if (!p.m2integration()) sb.append("\n[m2]\nintegration = false\n");
        if (p.installDestination() != null) {
            sb.append("\n[install]\ndestination = ")
                    .append(quote(p.installDestination().spelling()))
                    .append('\n');
        }
    }

    /**
     * Every plugin-owned table ({@code [spring-boot]}, …), rendered from its manifest schema:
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
                sb.append("\n[").append(table).append("]\n");
                // No manifest installed here: every value as the model carries it, so the table is
                // never dropped from the file it belongs in.
                renderPluginKeys(sb, manifest == null ? Map.of() : manifest.schema(), own);
            }
            Map<String, PluginDescriptor.SchemaKey> entrySchema = manifest == null || manifest.entrySchema() == null
                    ? Map.of()
                    : manifest.subSchemas().getOrDefault(manifest.entrySchema(), Map.of());
            for (Map.Entry<String, Map<String, Object>> entry : entries.entrySet()) {
                sb.append("\n[")
                        .append(table)
                        .append('.')
                        .append(safeKey(entry.getKey()))
                        .append("]\n");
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
                sb.append(safeKey(e.getKey())).append(" = ");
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

    /** {@code [application]} table — its presence alone marks the project as an application. */
    private static void renderApplication(StringBuilder sb, JkBuild.@Nullable Application app) {
        if (app == null) return;
        sb.append("\n[application]\n");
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

    /** {@code [native]} table — {@code enabled} defaults true when the table is present. */
    private static void renderNative(StringBuilder sb, JkBuild.@Nullable NativeConfig nc) {
        if (nc == null) return;
        sb.append("\n[native]\n");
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
        // graal defaults to "graalvm" at parse time when [native] is declared and the key is
        // omitted — elide exactly that default so a round-trip stays minimal. "native" is a
        // DISTINCT legal spec (parseGraalSpec: "graalvm-25", "25", or "native"); eliding it
        // silently re-parsed as "graalvm" and flipped the toolchain choice.
        if (nc.graal() != null && !nc.graal().equals("graalvm")) {
            sb.append("graal      = ").append(quote(nc.graal())).append('\n');
        }
        // Same rule as graal: the parser substitutes METADATA_REPOSITORY_DEFAULT for an omitted
        // key, so eliding exactly that selector keeps a round-trip minimal without losing a
        // deliberate pin — `=1.1.4` and `^1` both survive.
        VersionSelector metadata = nc.metadataRepository();
        if (metadata != null && !metadata.raw().equals(JkBuild.NativeConfig.METADATA_REPOSITORY_DEFAULT.raw())) {
            sb.append("metadata-repository = ").append(quote(metadata.raw())).append('\n');
        }
    }

    /** {@code [image]} — only the keys that are set, in the table's documented order; no table when none is. */
    private static void renderImage(StringBuilder sb, ImageTable image) {
        if (image.isEmpty()) return;
        sb.append("\n[image]\n");
        string(sb, "base", image.base());
        string(sb, "name", image.name());
        string(sb, "user", image.user());
        string(sb, "registry", image.registry());
        string(sb, "tag", image.tag());
        string(sb, "main", image.main());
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
            sb.append("training-env = ")
                    .append(inlineTable(image.trainingEnv()))
                    .append('\n');
        if (!image.labels().isEmpty())
            sb.append("labels = ").append(inlineTable(image.labels())).append('\n');
        string(sb, "docker-executable", image.dockerExecutable());
        string(sb, "docker-file", image.dockerFile());
        if (image.aotCache() != null)
            sb.append("aot-cache = ").append(image.aotCache()).append('\n');
        if (image.kind() != null)
            sb.append("kind = ").append(quote(image.kind())).append('\n');
        if (image.referrers() != null)
            sb.append("referrers = ").append(image.referrers()).append('\n');
        if (image.sigstore() != null)
            sb.append("sigstore = ").append(image.sigstore()).append('\n');
    }

    private static void string(StringBuilder sb, String key, @Nullable String value) {
        if (value != null) sb.append(key).append(" = ").append(quote(value)).append('\n');
    }

    private static void renderWorkspace(StringBuilder sb, JkBuild jkBuild) {
        if (!jkBuild.isWorkspaceRoot()) return;
        sb.append('\n');
        sb.append("[workspace]\n");
        sb.append("modules = [");
        List<String> modules = Objects.requireNonNull(jkBuild.workspace()).modules();
        for (int i = 0; i < modules.size(); i++) {
            if (i > 0) sb.append(", ");
            sb.append(quote(modules.get(i)));
        }
        sb.append("]\n");
        Map<String, Workspace.WorkspaceDependency> shared =
                Objects.requireNonNull(jkBuild.workspace()).dependencies();
        if (shared.isEmpty()) return;
        sb.append('\n');
        sb.append("[workspace.dependencies]\n");
        for (Map.Entry<String, Workspace.WorkspaceDependency> e : new TreeMap<>(shared).entrySet()) {
            Workspace.WorkspaceDependency entry = e.getValue();
            VersionSelector version =
                    Objects.requireNonNull(entry.version(), "a shared entry the import writes is versioned");
            sb.append(safeKey(e.getKey()))
                    .append(" = ")
                    .append(quote(entry.module() + ":" + versionLiteral(version)))
                    .append('\n');
        }
    }

    /** {@code [publish]}: the POM metadata and the release target, never a secret. */
    private static void renderPublish(StringBuilder sb, @Nullable PomMetadata publish) {
        if (publish == null || publish.isEmpty()) return;
        sb.append("\n[publish]\n");
        if (publish.name() != null)
            sb.append("name = ").append(quote(publish.name())).append('\n');
        if (publish.url() != null)
            sb.append("url = ").append(quote(publish.url())).append('\n');
        if (!publish.licenses().isEmpty()) {
            List<String> licenses = new ArrayList<>();
            for (PomMetadata.License l : publish.licenses()) {
                Map<String, String> t = new LinkedHashMap<>();
                t.put("name", l.name());
                if (l.url() != null) t.put("url", l.url());
                licenses.add(inlineTable(t));
            }
            sb.append("licenses = [").append(String.join(", ", licenses)).append("]\n");
        }
        if (!publish.developers().isEmpty()) {
            List<String> developers = new ArrayList<>();
            for (PomMetadata.Developer d : publish.developers()) {
                Map<String, String> t = new LinkedHashMap<>();
                t.put("id", d.id());
                if (d.name() != null) t.put("name", d.name());
                if (d.email() != null) t.put("email", d.email());
                developers.add(inlineTable(t));
            }
            sb.append("developers = [").append(String.join(", ", developers)).append("]\n");
        }
        PomMetadata.Scm scm = publish.scm();
        if (scm != null) {
            Map<String, String> t = new LinkedHashMap<>();
            if (scm.url() != null) t.put("url", scm.url());
            if (scm.connection() != null) t.put("connection", scm.connection());
            if (scm.developerConnection() != null) t.put("developer-connection", scm.developerConnection());
            if (!t.isEmpty()) sb.append("scm = ").append(inlineTable(t)).append('\n');
        }
        if (publish.repository() != null)
            sb.append("repository = ").append(quote(publish.repository())).append('\n');
        if (!publish.sign()) sb.append("sign = false\n");
        if (!publish.sbom()) sb.append("sbom = false\n");
        if (!publish.provenance()) sb.append("provenance = false\n");
        if (publish.hold()) sb.append("hold = true\n");
        if (publish.keyFile() != null)
            sb.append("key-file = ").append(quote(publish.keyFile())).append('\n');
        if (publish.skip()) sb.append("skip = true\n");
    }

    private static void renderRepositories(StringBuilder sb, List<RepositorySpec> repos) {
        if (repos.isEmpty()) return;
        sb.append('\n');
        sb.append("[repositories]\n");
        for (RepositorySpec r : repos) {
            sb.append(safeKey(r.name())).append(" = ");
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
            sb.append('\n');
            sb.append('[').append(scope.tomlSection()).append("]\n");
            if (ownTestPath) sb.append("inherit = false\n");
            for (Dependency d : ordered(scope, deps)) {
                sb.append(renderEntry(d, catalog)).append('\n');
            }
        }
    }

    /**
     * The rows of one scope table. {@code [platform-dependencies]} is ordered — the first BOM
     * that manages a module wins — so it keeps declaration order and the first row of a key, as a
     * BOM declared twice (once per Gradle configuration) is one BOM; every other table sorts by the
     * manifest key.
     */
    private static Collection<Dependency> ordered(Scope scope, List<Dependency> deps) {
        if (scope == Scope.PLATFORM) {
            Map<String, Dependency> first = new LinkedHashMap<>();
            for (Dependency d : deps) first.putIfAbsent(d.library(), d);
            return first.values();
        }
        Map<String, Dependency> sorted = new TreeMap<>();
        for (Dependency d : deps) sorted.put(d.library(), d);
        return sorted.values();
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
                return safeKey(d.library()) + " = " + quote(catalogHit ? Dependency.MANAGED_KEYWORD : d.module());
            }
            String version = versionLiteral(d.version());
            return safeKey(d.library()) + " = " + quote(catalogHit ? version : d.module() + ":" + version);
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
                return safeKey(d.library()) + ".workspace = true";
            }
            StringBuilder ws = new StringBuilder(safeKey(d.library())).append(" = { workspace = true");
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
        sb.append(safeKey(d.library())).append(" = { ");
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
            if (!s.submodules()) sb.append(", submodules = false");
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

    /**
     * A TOML key: bare when every character is one of {@code A-Za-z0-9_-} (the bare-key alphabet
     * of the TOML spec; a letter outside ASCII is not in it), quoted otherwise.
     */
    static String safeKey(String name) {
        if (name.isEmpty()) return quote(name);
        for (int i = 0; i < name.length(); i++) {
            char c = name.charAt(i);
            boolean bare =
                    (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-';
            if (!bare) return quote(name);
        }
        return name;
    }

    private static String quote(String s) {
        return MinimalToml.quote(s);
    }
}
