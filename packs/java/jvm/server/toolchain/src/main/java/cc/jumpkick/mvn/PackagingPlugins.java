// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.RelocationRules;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.ToolchainSpec;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import org.apache.maven.model.Model;
import org.apache.maven.model.Plugin;
import org.apache.maven.model.PluginExecution;
import org.codehaus.plexus.util.xml.Xpp3Dom;
import org.jspecify.annotations.Nullable;

/** Maps Maven plugins that shape the packaged artifact. */
final class PackagingPlugins {

    /**
     * What the packaging plugins add: a fat jar with its package relocations, a native table, a
     * Boot table, a Quarkus table and an image table, each optional ({@code image} is {@link
     * ImageTable#EMPTY} without one).
     */
    record Packaging(
            boolean fatJar,
            Map<String, String> relocate,
            JkBuild.@Nullable NativeConfig nativeConfig,
            @Nullable PluginConfig springBoot,
            @Nullable PluginConfig quarkus,
            ImageTable image,
            BuildBlock.@Nullable War war) {}

    private static final String SHADE = "maven-shade-plugin";
    private static final String WAR = "maven-war-plugin";
    private static final String ASSEMBLY = "maven-assembly-plugin";
    private static final String SPRING_BOOT = "spring-boot-maven-plugin";
    private static final String QUARKUS = "quarkus-maven-plugin";

    /** The oldest Quarkus the {@code [java.quarkus]} table takes ({@code min-version} in its manifest). */
    static final int OLDEST_QUARKUS = 4;

    private static final String NATIVE = "native-maven-plugin";
    /** Shade transformers whose effect is jk's default fat-jar merge, so they need no row. */
    private static final Set<String> COVERED_TRANSFORMERS =
            Set.of("ManifestResourceTransformer", "ServicesResourceTransformer");

    private PackagingPlugins() {}

    /**
     * {@code mainClass} is the application main the import already found, if any; the Boot and
     * native mappings read it. A plugin the POM declares bare whose executions live only in an
     * inactive profile ({@link PluginFacts#boundOnlyInProfile}) runs under Maven only with {@code
     * -P}, so it shapes nothing here: a row names the profile and the table or fat jar it would
     * have written.
     */
    static Packaging map(EffectiveModel em, @Nullable String mainClass, ImportReport.Builder report) {
        Model model = em.model();
        Map<String, String> relocate = new LinkedHashMap<>();
        boolean fatJar = mapShade(em, mainClass != null, relocate, report) | mapAssembly(em, mainClass != null, report);
        PluginConfig springBoot = PluginFacts.plugin(model, SPRING_BOOT)
                .filter(boot -> repackages(boot, mainClass, report))
                .map(boot -> mapSpringBoot(boot, model, report))
                .orElse(null);
        PluginConfig quarkus = PluginFacts.plugin(model, QUARKUS)
                .map(plugin -> mapQuarkus(plugin, model, report))
                .orElse(null);
        JkBuild.NativeConfig nativeConfig = active(em, NATIVE, "no [java.native] table", report)
                .map(plugin -> mapNative(plugin, mainClass))
                .orElse(null);
        ImageTable image = active(em, "jib-maven-plugin", "no [image] table", report)
                .or(() -> active(em, "docker-maven-plugin", "no [image] table", report))
                .map(plugin -> mapImage(plugin, report))
                .orElse(ImageTable.EMPTY);
        // Packaging decides: a parent's <build><plugins> declaration of the war plugin is inherited
        // by every jar module and binds nothing there.
        BuildBlock.War war = "war".equals(model.getPackaging()) ? mapWar(em, report) : null;
        return new Packaging(
                fatJar,
                Collections.unmodifiableMap(new LinkedHashMap<>(relocate)),
                nativeConfig,
                springBoot,
                quarkus,
                image,
                war);
    }

    /** War plugin options jk's {@code [java.war]} does not model; each one is reported. */
    private static final List<String> UNMAPPED_WAR_OPTIONS = List.of(
            "webResources",
            "overlays",
            "packagingExcludes",
            "packagingIncludes",
            "warSourceExcludes",
            "warSourceIncludes",
            "filteringDeploymentDescriptors",
            "outputFileNameMapping",
            "archiveClasses",
            "attachClasses",
            "classifier",
            "webXml");

    /**
     * {@code [java.war]} for a {@code war}-packaged module: {@code <warName>} or a {@code <finalName>}
     * other than Maven's default as its name, {@code <warSourceDirectory>} as its webapp.
     */
    static BuildBlock.War mapWar(EffectiveModel em, ImportReport.Builder report) {
        Model model = em.model();
        String name = null;
        String webapp = null;
        Optional<Plugin> plugin = PluginFacts.plugin(model, WAR);
        for (Xpp3Dom config : plugin.map(PluginFacts::configurations).orElse(List.of())) {
            String warName = PluginFacts.child(config, "warName");
            if (warName != null) name = warName;
            String source = PluginFacts.child(config, "warSourceDirectory");
            if (source != null) webapp = moduleRelative(source, model.getProjectDirectory());
            for (String option : UNMAPPED_WAR_OPTIONS) {
                if (PluginFacts.child(config, option) != null) {
                    report.warning("maven-war-plugin <" + option + ">: not carried into [java.war]; skipped");
                }
            }
        }
        String finalName = model.getBuild() == null ? null : model.getBuild().getFinalName();
        if (name == null && finalName != null && !finalName.equals(model.getArtifactId() + "-" + model.getVersion())) {
            name = finalName;
        }
        return new BuildBlock.War(name, webapp == null ? BuildBlock.War.DEFAULT_WEBAPP : webapp);
    }

    /** {@code path} relative to {@code moduleDir}, with a leading {@code ${basedir}} or an absolute prefix dropped. */
    private static String moduleRelative(String path, java.io.@Nullable File projectDir) {
        String p = path.replace('\\', '/');
        for (String prefix : List.of("${basedir}/", "${project.basedir}/")) {
            if (p.startsWith(prefix)) return p.substring(prefix.length());
        }
        Path asPath = Path.of(p).normalize();
        if (projectDir == null || !asPath.isAbsolute()) return p;
        Path moduleDir = projectDir.toPath().toAbsolutePath().normalize();
        return asPath.startsWith(moduleDir)
                ? moduleDir.relativize(asPath).toString().replace('\\', '/')
                : p;
    }

    /** Every {@code <relocation>} of the module's shade plugin, in declaration order; empty without the plugin. */
    static List<RelocationRules.Relocation> relocations(Model model) {
        Optional<Plugin> shade = PluginFacts.plugin(model, SHADE);
        if (shade.isEmpty()) return List.of();
        List<RelocationRules.Relocation> relocations = new ArrayList<>();
        for (Xpp3Dom config : PluginFacts.configurations(shade.get())) {
            PluginFacts.visit(config, "relocation", relocation -> {
                String pattern = PluginFacts.child(relocation, "pattern");
                if (pattern == null) return;
                relocations.add(new RelocationRules.Relocation(
                        pattern,
                        PluginFacts.child(relocation, "shadedPattern"),
                        Boolean.parseBoolean(PluginFacts.child(relocation, "rawString")),
                        children(relocation.getChild("includes")),
                        children(relocation.getChild("excludes"))));
            });
        }
        return relocations;
    }

    /** The text of every child element of {@code node}, in order; empty for a missing or childless node. */
    private static List<String> children(@Nullable Xpp3Dom node) {
        if (node == null) return List.of();
        List<String> out = new ArrayList<>();
        for (Xpp3Dom child : node.getChildren()) {
            String value = PluginFacts.usable(child.getValue());
            if (value != null) out.add(value);
        }
        return out;
    }

    /**
     * The module's declaration of {@code artifactId} when Maven would run it here; a declaration
     * bound only in an inactive profile is a row saying so and {@code written} is what stays out.
     */
    private static Optional<Plugin> active(
            EffectiveModel em, String artifactId, String written, ImportReport.Builder report) {
        Optional<Plugin> plugin = PluginFacts.plugin(em.model(), artifactId);
        if (plugin.isEmpty()) return plugin;
        Optional<String> profile = PluginFacts.boundOnlyInProfile(em, plugin.get());
        if (profile.isEmpty()) return plugin;
        report.warning(artifactId + " is configured only in inactive profile " + profile.get() + "; " + written
                + ". Re-import with -P " + profile.get() + " or add the table by hand");
        return Optional.empty();
    }

    /**
     * Shade is the fat jar; the relocations that agree with jk's whole-package rules ({@link
     * RelocationRules}) are written into {@code relocate}, and what the rules do not express is a
     * row per construct.
     */
    private static boolean mapShade(
            EffectiveModel em, boolean application, Map<String, String> relocate, ImportReport.Builder report) {
        Model model = em.model();
        Optional<Plugin> shade = active(em, SHADE, "no fat jar", report);
        if (shade.isEmpty()) return false;
        List<RelocationRules.Relocation> rules = relocations(model);
        if (!application) {
            report.warning("maven-shade-plugin: library jars ship thin");
            for (RelocationRules.Relocation rule : rules) {
                report.warning(
                        "maven-shade-plugin <relocation> " + rule.pattern() + ": use [java.application] to relocate");
            }
            return false;
        }
        RelocationRules.Mapped mapped = RelocationRules.map(rules);
        relocate.putAll(mapped.rules());
        List<String> partial = mapped.unmapped();
        List<String> filters = new ArrayList<>();
        List<String> transformers = new ArrayList<>();
        List<String> artifacts = new ArrayList<>();
        List<String> namings = new ArrayList<>();
        boolean minimize = false;
        for (Xpp3Dom config : PluginFacts.configurations(shade.get())) {
            PluginFacts.visit(config, "filter", filter -> {
                String artifact = PluginFacts.child(filter, "artifact");
                if (artifact != null) filters.add(artifact);
            });
            PluginFacts.visit(config, "transformer", transformer -> {
                String implementation = transformer.getAttribute("implementation");
                if (implementation == null) return;
                String simple = implementation.substring(implementation.lastIndexOf('.') + 1);
                if (!COVERED_TRANSFORMERS.contains(simple)) transformers.add(simple);
            });
            minimize |= Boolean.parseBoolean(PluginFacts.child(config, "minimizeJar"));
            Xpp3Dom artifactSet = config.getChild("artifactSet");
            if (artifactSet != null) {
                for (String list : List.of("includes", "excludes")) {
                    Xpp3Dom entries = artifactSet.getChild(list);
                    if (entries == null) continue;
                    for (Xpp3Dom entry : entries.getChildren()) {
                        String value = PluginFacts.usable(entry.getValue());
                        if (value != null) artifactSet(artifacts, list, value.trim());
                    }
                }
            }
            for (String naming : List.of("shadedArtifactAttached", "shadedClassifierName")) {
                if (PluginFacts.child(config, naming) != null && !namings.contains(naming)) namings.add(naming);
            }
        }
        if (!artifacts.isEmpty()) {
            report.warning("maven-shade-plugin <artifactSet> " + String.join(", ", artifacts)
                    + ": skipped; the fat jar carries every runtime dependency");
        }
        if (!namings.isEmpty()) {
            report.warning(
                    "maven-shade-plugin <" + String.join(">, <", namings) + ">: skipped; jk names the fat jar itself");
        }
        if (!partial.isEmpty()) {
            report.warning("maven-shade-plugin <relocations> " + String.join(", ", partial)
                    + ": partly written (relocate moves whole packages); the rest stay unrelocated");
        }
        if (!filters.isEmpty()) {
            report.warning("maven-shade-plugin <filters> on " + String.join(", ", filters)
                    + ": skipped; the fat jar keeps every entry");
        }
        if (!transformers.isEmpty()) {
            report.warning("maven-shade-plugin transformers " + String.join(", ", transformers)
                    + ": skipped; the fat jar merges META-INF/services and Spring registries only");
        }
        if (minimize) {
            report.warning("maven-shade-plugin <minimizeJar>: fat jar left unminimized; opt in with"
                    + " [java.application] minified = true (R8)");
        }
        return true;
    }

    /** {@code value} of {@code <artifactSet><list>} as a row names it: {@code excludes g:a}. */
    private static void artifactSet(List<String> artifacts, String list, String value) {
        String row = list.substring(0, list.length() - 1) + " " + value;
        if (!artifacts.contains(row)) artifacts.add(row);
    }

    /** {@code jar-with-dependencies} is the fat jar; any other descriptor is a row. */
    private static boolean mapAssembly(EffectiveModel em, boolean application, ImportReport.Builder report) {
        Optional<Plugin> assembly = active(em, ASSEMBLY, "no fat jar", report);
        if (assembly.isEmpty()) return false;
        boolean fatJar = false;
        List<String> other = new ArrayList<>();
        for (Xpp3Dom config : PluginFacts.configurations(assembly.get())) {
            PluginFacts.visit(config, "descriptorRef", ref -> {
                String value = PluginFacts.usable(ref.getValue());
                if ("jar-with-dependencies".equals(value)) return;
                if (value != null) other.add(value);
            });
            PluginFacts.visit(config, "descriptor", descriptor -> {
                String value = PluginFacts.usable(descriptor.getValue());
                if (value != null) other.add(value);
            });
            Xpp3Dom refs = config.getChild("descriptorRefs");
            if (refs != null) {
                for (Xpp3Dom ref : refs.getChildren()) {
                    fatJar |= "jar-with-dependencies".equals(PluginFacts.usable(ref.getValue()));
                }
            }
        }
        if (!other.isEmpty()) {
            report.warning("maven-assembly-plugin descriptors " + String.join(", ", other)
                    + ": skipped; only jar-with-dependencies maps (to the fat jar)");
        }
        if (fatJar && !application) {
            report.warning("maven-assembly-plugin jar-with-dependencies: library jars ship thin");
        }
        return fatJar && application;
    }

    /**
     * Whether the Boot plugin packages this module: not skipped, and either bound to its {@code
     * repackage} goal (the starter parent binds it in {@code pluginManagement}, so the effective
     * model carries the execution) or told a {@code <mainClass>}. A bare declaration on a module
     * with neither is a library that lists the plugin and runs nothing under Maven, and a {@code
     * [java.spring-boot]} table would ask jk's Boot packager for a main the module does not have.
     */
    private static boolean repackages(Plugin boot, @Nullable String mainClass, ImportReport.Builder report) {
        for (Xpp3Dom config : PluginFacts.configurations(boot)) {
            if (EnvValues.parseBool(PluginFacts.child(config, "skip")).orElse(false)) {
                report.warning("spring-boot-maven-plugin is skipped (<skip>true</skip>); no [java.spring-boot] table");
                return false;
            }
        }
        if (mainClass != null) return true;
        for (PluginExecution execution : boot.getExecutions()) {
            if (execution.getGoals().contains("repackage")) return true;
        }
        report.warning("spring-boot-maven-plugin has no repackage execution or <mainClass>; no [java.spring-boot]"
                + " table, plain jar");
        return false;
    }

    /**
     * {@code [java.spring-boot] version} is the Boot version the chain resolves: the plugin's own, else the
     * managed {@code spring-boot} artifact (the starter parent or an imported BOM), else the {@code
     * spring-boot.version} property. Without one the table is a row, since the key is required. A
     * POM that manages no {@code spring-boot} imports no Boot BOM, so the table says {@code platform
     * = false}: Boot's BOM would otherwise re-version the module's transitives where Maven does not.
     */
    private static @Nullable PluginConfig mapSpringBoot(Plugin boot, Model model, ImportReport.Builder report) {
        for (Xpp3Dom config : PluginFacts.configurations(boot)) {
            Xpp3Dom excludes = config.getChild("excludes");
            if (excludes != null && excludes.getChildCount() > 0) {
                List<String> names = new ArrayList<>();
                for (Xpp3Dom exclude : excludes.getChildren()) {
                    String group = PluginFacts.child(exclude, "groupId");
                    String artifact = PluginFacts.child(exclude, "artifactId");
                    if (artifact != null) names.add(group == null ? artifact : group + ":" + artifact);
                }
                report.warning("spring-boot-maven-plugin <excludes> " + String.join(", ", names)
                        + ": skipped; the Boot jar nests every runtime dependency");
            }
            if (config.getChild("image") != null) {
                report.warning("spring-boot-maven-plugin <image>: skipped; use jk image and [image]");
            }
        }
        @Nullable String managed = PluginFacts.managedVersion(model, "org.springframework.boot", "spring-boot");
        String version = PluginFacts.usable(boot.getVersion());
        if (version == null) version = managed;
        if (version == null) version = PluginFacts.usable(model.getProperties().getProperty("spring-boot.version"));
        if (version == null) {
            report.warning("spring-boot-maven-plugin: no Boot version found; add [java.spring-boot] version by hand");
            return null;
        }
        Map<String, Object> values = new LinkedHashMap<>();
        values.put("version", version);
        if (managed == null) values.put("platform", false);
        return new PluginConfig("spring-boot", values);
    }

    /**
     * {@code [java.quarkus] version} is the platform version the chain resolves: the plugin's own (the
     * platform plugin shares the BOM's version), else the managed {@code quarkus-bom}, else the
     * {@code quarkus.platform.version} / {@code quarkus.version} property. Without one the table is
     * a row, since the key is required. The table is what activates the Quarkus plugin: the
     * augment, the fast-jar and the test model {@code @QuarkusTest} boots from. A version
     * older than {@value #OLDEST_QUARKUS} is a row too: the plugin drives that line's bootstrap, and
     * its table refuses any other.
     */
    private static @Nullable PluginConfig mapQuarkus(Plugin plugin, Model model, ImportReport.Builder report) {
        String version = PluginFacts.usable(plugin.getVersion());
        if (version == null) version = PluginFacts.managedVersion(model, "io.quarkus.platform", "quarkus-bom");
        if (version == null) version = PluginFacts.managedVersion(model, "io.quarkus", "quarkus-bom");
        if (version == null) {
            version = PluginFacts.usable(model.getProperties().getProperty("quarkus.platform.version"));
        }
        if (version == null) version = PluginFacts.usable(model.getProperties().getProperty("quarkus.version"));
        if (version == null) {
            report.warning("quarkus-maven-plugin: no platform version found; add [java.quarkus] version by hand");
            return null;
        }
        if (majorOf(version) < OLDEST_QUARKUS) {
            report.warning("quarkus-maven-plugin at Quarkus " + version
                    + ": JumpKick supports Quarkus " + OLDEST_QUARKUS
                    + " and later; no [java.quarkus] table. Upgrade, then add [java.quarkus] version");
            return null;
        }
        return new PluginConfig("quarkus", Map.of("version", version));
    }

    /** The leading number of a version or selector ({@code 1.0.0.Final}, {@code ^3}); {@code MAX_VALUE} when none. */
    static int majorOf(String version) {
        int i = 0;
        while (i < version.length() && !Character.isDigit(version.charAt(i))) i++;
        int start = i;
        while (i < version.length() && Character.isDigit(version.charAt(i))) i++;
        if (i == start || i - start > 6) return Integer.MAX_VALUE;
        return Integer.parseInt(version.substring(start, i));
    }

    /** {@code <mainClass>}, {@code <imageName>} and {@code <buildArgs>} → {@code [java.native]} main, name and args. */
    private static JkBuild.NativeConfig mapNative(Plugin plugin, @Nullable String applicationMain) {
        String main = null;
        String name = null;
        List<String> args = new ArrayList<>();
        for (Xpp3Dom config : PluginFacts.configurations(plugin)) {
            if (main == null) main = PluginFacts.child(config, "mainClass");
            if (name == null) name = PluginFacts.child(config, "imageName");
            Xpp3Dom buildArgs = config.getChild("buildArgs");
            if (buildArgs == null) continue;
            if (buildArgs.getChildCount() > 0) {
                for (Xpp3Dom arg : buildArgs.getChildren()) {
                    String value = PluginFacts.usable(arg.getValue());
                    if (value != null) args.add(value);
                }
            } else {
                String text = PluginFacts.usable(buildArgs.getValue());
                if (text != null) args.addAll(List.of(text.split("[,\\s]+")));
            }
        }
        // [java.application] main already names the entry point; [java.native] main is for a different one.
        if (main != null && main.equals(applicationMain)) main = null;
        return new JkBuild.NativeConfig(
                main,
                name,
                args,
                ToolchainSpec.NONE,
                JkBuild.NativeMode.SUPPORTED,
                JkBuild.NativeConfig.METADATA_REPOSITORY_DEFAULT);
    }

    /**
     * Jib's {@code <from><image>} / {@code <to><image>} (and the Docker plugins' {@code <from>} /
     * {@code <baseImage>} and {@code <imageName>} / {@code <name>}) as the {@code [image]} table's
     * {@code base}, {@code registry}, {@code name} and {@code tag}: jk builds the image from the
     * module itself, so the table is the whole configuration and a row points at the keys the
     * plugin's other settings land in.
     */
    private static ImageTable mapImage(Plugin plugin, ImportReport.Builder report) {
        String base = null;
        String target = null;
        for (Xpp3Dom config : PluginFacts.configurations(plugin)) {
            Xpp3Dom from = config.getChild("from");
            if (base == null && from != null)
                base = from.getChildCount() == 0
                        ? PluginFacts.usable(from.getValue())
                        : PluginFacts.child(from, "image");
            if (base == null) base = PluginFacts.child(config, "baseImage");
            Xpp3Dom to = config.getChild("to");
            if (target == null && to != null) target = PluginFacts.child(to, "image");
            if (target == null) target = PluginFacts.child(config, "imageName");
            if (target == null) {
                List<String> names = new ArrayList<>();
                PluginFacts.visit(config, "name", node -> {
                    String value = PluginFacts.usable(node.getValue());
                    if (value != null) names.add(value);
                });
                if (!names.isEmpty()) target = names.getFirst();
            }
        }
        ImageReference reference = target == null ? new ImageReference(null, null, null) : ImageReference.parse(target);
        report.warning(plugin.getArtifactId() + " <from>/<to> became [image]; build with jk image"
                + (base == null && target == null ? ". Neither image is named; fill in base and name" : "")
                + ". Ports, env, labels: docs/user/images.md");
        return new ImageTable(
                base,
                reference.name(),
                null,
                List.of(),
                Map.of(),
                Map.of(),
                Map.of(),
                reference.registry(),
                reference.tag(),
                List.of(),
                null,
                null,
                null,
                null,
                null,
                null);
    }

    /** {@code registry/name:tag} split into the {@code [image]} keys, each set only when the reference carries it. */
    record ImageReference(
            @Nullable String registry,
            @Nullable String name,
            @Nullable String tag) {
        static ImageReference parse(String reference) {
            String rest = reference;
            String tag = null;
            int colon = rest.lastIndexOf(':');
            if (colon > rest.lastIndexOf('/')) {
                tag = rest.substring(colon + 1);
                rest = rest.substring(0, colon);
            }
            String registry = null;
            int slash = rest.indexOf('/');
            if (slash > 0) {
                String head = rest.substring(0, slash);
                if (head.contains(".") || head.contains(":") || head.equals("localhost")) {
                    registry = head;
                    rest = rest.substring(slash + 1);
                }
            }
            return new ImageReference(registry, rest, tag);
        }
    }
}
