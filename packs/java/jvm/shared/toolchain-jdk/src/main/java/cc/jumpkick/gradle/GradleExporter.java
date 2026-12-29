// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static cc.jumpkick.compat.ExportTarget.GRADLE;

import cc.jumpkick.compat.ExportKotlin;
import cc.jumpkick.compat.ExportProcessors;
import cc.jumpkick.compat.ExportProcessors.Found;
import cc.jumpkick.compat.ExportTarget;
import cc.jumpkick.compat.ExportTests;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.jdk.JdkLts;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Layout;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * Renders a {@link JkBuild} (and workspace) as a Gradle Kotlin-DSL build: {@code
 * settings.gradle.kts} plus a {@code build.gradle.kts} per project. The export-direction companion
 * to the importer's {@code GradleImporter}.
 *
 * <p>Versions come from {@code jk-lock.toml} when present ({@code locked} maps the lock's package
 * id, {@code group:artifact:jar:classifier}, → exact version), so the generated build reproduces
 * what jk builds; otherwise the declared selector collapses with a warning. A workspace sibling is a
 * {@code project(":path")} reference. {@code jdk} maps to a Gradle Java toolchain, with the {@code
 * foojay-resolver-convention} settings plugin enabling auto-download.
 */
public final class GradleExporter {

    // Plugin versions baked into generated builds — bump as upstreams release.
    private static final String FOOJAY = "1.0.0"; // org.gradle.toolchains.foojay-resolver-convention
    private static final String SHADOW = "9.6.1"; // com.gradleup.shadow
    private static final String NATIVE = "1.1.21"; // org.graalvm.buildtools.native

    /**
     * What jk's fat jar does with files several jars have, and leaves out. Shadow hands a merger every
     * copy of a file only where duplicates are let through.
     */
    private static final String SHADOW_JAR = """

            tasks.shadowJar {
                val merged = listOf(
                    "META-INF/services/**",
                    "META-INF/spring/*.imports",
                    "META-INF/spring.*",
                    "META-INF/spring/aot.factories",
                    "reference.conf",
                )
                filesMatching(merged) { duplicatesStrategy = DuplicatesStrategy.INCLUDE }
                mergeServiceFiles()
                append("META-INF/spring/org.springframework.boot.autoconfigure.AutoConfiguration.imports")
                append("META-INF/spring.handlers")
                append("META-INF/spring.schemas")
                append("reference.conf")
                transform<com.github.jengelman.gradle.plugins.shadow.transformers.PropertiesFileTransformer> {
                    paths = listOf("META-INF/spring.factories", "META-INF/spring/aot.factories")
                    mergeStrategy =
                        com.github.jengelman.gradle.plugins.shadow.transformers.PropertiesFileTransformer.MergeStrategy.Append
                }
                transform<com.github.jengelman.gradle.plugins.shadow.transformers.Log4j2PluginsCacheFileTransformer>()
                exclude("META-INF/*.SF", "META-INF/*.DSA", "META-INF/*.RSA", "META-INF/*.EC", "META-INF/SIG-*")
                exclude("META-INF/INDEX.LIST", "META-INF/maven/**", "**/module-info.class")
            }
            """;

    private static final String QUARKUS_BOM = "io.quarkus.platform:quarkus-bom";

    private static final int JUNIT_JAVA = 17; // the oldest Java JUnit 6 runs on

    /**
     * {@code settings} = settings.gradle.kts; {@code buildFiles} maps a project-relative dir ("" =
     * root) to its build.gradle.kts.
     */
    public record Result(String settings, Map<String, String> buildFiles, ImportReport report) {}

    private GradleExporter() {}

    /** Single-project export (auto layout). */
    public static Result export(JkBuild project, Map<String, String> locked) {
        return export(project, Map.of(), Map.of(), locked);
    }

    /** Workspace export with auto layout for every project. */
    public static Result export(JkBuild root, Map<String, JkBuild> modulesByRelPath, Map<String, String> locked) {
        return export(root, modulesByRelPath, Map.of(), locked);
    }

    /**
     * Export a project or workspace. {@code modulesByRelPath} (empty for a single project) maps each
     * module's path relative to the root to its parsed build; {@code layoutByRelPath} carries the
     * concrete {@link Layout} for each project keyed the same way (root = {@code ""}), so
     * jk's flat {@code SIMPLE} layout emits a matching {@code sourceSets} block. Missing entries
     * default to traditional (Maven source sets).
     */
    public static Result export(
            JkBuild root,
            Map<String, JkBuild> modulesByRelPath,
            Map<String, Layout> layoutByRelPath,
            Map<String, String> locked) {
        return export(root, modulesByRelPath, layoutByRelPath, locked, Map.of());
    }

    /** As above, with what each project's class paths register as annotation processors, keyed as the layouts are. */
    public static Result export(
            JkBuild root,
            Map<String, JkBuild> modulesByRelPath,
            Map<String, Layout> layoutByRelPath,
            Map<String, String> locked,
            Map<String, Found> processorsByRelPath) {
        if (locked == null) locked = Map.of();
        if (layoutByRelPath == null) layoutByRelPath = Map.of();
        ImportReport.Builder report = ImportReport.builder();
        Map<String, String> buildFiles = new LinkedHashMap<>();

        Map<String, String> names = projectNames(modulesByRelPath);
        String settings = renderSettings(root, names);
        Map<String, String> projectPaths = new LinkedHashMap<>();
        for (Map.Entry<String, JkBuild> e : modulesByRelPath.entrySet()) {
            Project p = e.getValue().project();
            projectPaths.put(p.group() + ":" + p.name(), ":" + names.get(e.getKey()));
        }
        Set<String> used = new HashSet<>();
        for (JkBuild m : modulesByRelPath.values()) {
            member(root, m, modulesByRelPath)
                    .dependencies()
                    .byScope()
                    .values()
                    .forEach(deps -> deps.forEach(d -> used.add(d.module())));
        }
        Map<String, String> kotlin = kotlinPlugins(root, modulesByRelPath.values(), report);
        String ksp = kspVersion(root, modulesByRelPath, processorsByRelPath);
        Found rootFound = processorsByRelPath.getOrDefault("", Found.NOTHING);
        Exporting exporting = new Exporting(projectPaths, used, kotlin, ksp, true, locked, rootFound, report);
        buildFiles.put("", renderBuild(member(root, root, modulesByRelPath), layoutOf(layoutByRelPath, ""), exporting));
        // A table of the root's that a member inherits is dropped once.
        Set<String> said = messages(report);
        for (Map.Entry<String, JkBuild> e : modulesByRelPath.entrySet()) {
            ImportReport.Builder own = ImportReport.builder();
            buildFiles.put(
                    e.getKey(),
                    renderBuild(
                            member(root, e.getValue(), modulesByRelPath),
                            layoutOf(layoutByRelPath, e.getKey()),
                            new Exporting(
                                    projectPaths,
                                    used,
                                    kotlin,
                                    ksp,
                                    false,
                                    locked,
                                    processorsByRelPath.getOrDefault(e.getKey(), Found.NOTHING),
                                    own)));
            for (String message : messages(own)) {
                if (!said.contains(message)) report.warning(e.getKey() + ": " + message);
            }
        }
        return new Result(settings, buildFiles, report.build());
    }

    /** The version of KSP's plugin, which a Gradle build loads once in its root: the newest a project asks for; empty without one. */
    private static String kspVersion(JkBuild root, Map<String, JkBuild> modules, Map<String, Found> found) {
        Map<String, JkBuild> all = new LinkedHashMap<>(modules);
        all.put("", root);
        TreeSet<String> versions = new TreeSet<>(Versions::compare);
        all.forEach((rel, jk) -> {
            Found its = found.getOrDefault(rel, Found.NOTHING);
            if (GradleCompiles.ksp(jk, ExportProcessors.of(jk, its))) versions.add(its.kspVersion());
        });
        return versions.isEmpty() ? "" : versions.last();
    }

    private static Set<String> messages(ImportReport.Builder report) {
        Set<String> out = new LinkedHashSet<>();
        for (ImportReport.Issue i : report.build().issues()) out.add(i.message());
        return out;
    }

    /**
     * The Gradle name of each member by its folder: its artifact's, which is what Gradle names a jar
     * by and tells two projects of one group apart by. Members of two groups that share a name take
     * {@code <group>.<name>}.
     */
    private static Map<String, String> projectNames(Map<String, JkBuild> modulesByRelPath) {
        Set<String> seen = new HashSet<>();
        Set<String> shared = new HashSet<>();
        for (JkBuild m : modulesByRelPath.values()) {
            if (!seen.add(m.project().name())) shared.add(m.project().name());
        }
        Map<String, String> out = new LinkedHashMap<>();
        modulesByRelPath.forEach((rel, m) -> {
            Project p = m.project();
            out.put(rel, shared.contains(p.name()) ? p.group() + "." + p.name() : p.name());
        });
        return out;
    }

    /**
     * What a build file reads: sibling {@code group:artifact} → Gradle project path, the {@code
     * group:artifact}s some member depends on, the Kotlin plugins of the build at their version,
     * the version of KSP's (empty without it), whether the file is the root's, the lock, what the
     * project's class paths register, the report.
     */
    private record Exporting(
            Map<String, String> projectPaths,
            Set<String> used,
            Map<String, String> kotlin,
            String ksp,
            boolean root,
            Map<String, String> locked,
            Found found,
            ImportReport.Builder report) {}

    /**
     * The Kotlin plugins the root and {@code members} apply, by {@code kotlin("…")} name. A Gradle
     * build loads them once, in its root, so they have one version: the newest a member asks for.
     */
    private static Map<String, String> kotlinPlugins(
            JkBuild root, Collection<JkBuild> members, ImportReport.Builder report) {
        List<JkBuild> all = new ArrayList<>(List.of(root));
        all.addAll(members);
        TreeSet<String> versions = new TreeSet<>(Versions::compare);
        Set<String> names = new LinkedHashSet<>();
        for (JkBuild jk : all) {
            VersionSelector kotlin = jk.project().kotlin();
            if (kotlin == null) continue;
            versions.add(GRADLE.version(kotlin, "kotlin", report));
            names.addAll(kotlinNames(jk));
        }
        Map<String, String> out = new LinkedHashMap<>();
        if (versions.isEmpty()) return out;
        String newest = versions.last();
        if (versions.size() > 1) {
            report.warning("[java] kotlin: " + String.join(", ", versions) + " written as " + newest
                    + "; a Gradle build has one Kotlin");
        }
        for (String name : names) out.put(name, newest);
        return out;
    }

    /** The {@code kotlin("…")} plugins of {@code jk} itself, none without Kotlin. */
    private static List<String> kotlinNames(JkBuild jk) {
        if (jk.project().kotlin() == null) return List.of();
        List<String> names = new ArrayList<>(List.of("jvm"));
        for (ExportKotlin.Plugin plugin : ExportKotlin.of(jk).plugins()) names.add("plugin." + plugin.gradle());
        return names;
    }

    /** {@code build} with its {@code workspace = true} edges naming the sibling's or the shared entry's coordinate. */
    private static JkBuild member(JkBuild root, JkBuild build, Map<String, JkBuild> modulesByRelPath) {
        return modulesByRelPath.isEmpty()
                ? build
                : WorkspaceMerge.resolveSiblingCoordinates(root, build, modulesByRelPath.values());
    }

    private static Layout layoutOf(Map<String, Layout> map, String key) {
        Layout l = map.get(key);
        return l != null ? l : Layout.TRADITIONAL;
    }

    /** {@code names} maps each member's folder to its project's name. */
    private static String renderSettings(JkBuild root, Map<String, String> names) {
        StringBuilder sb = new StringBuilder();
        sb.append("plugins {\n");
        sb.append("    // Auto-provisions JDK toolchains via the foojay Disco API (jk's `project.jdk`).\n");
        sb.append("    id(\"org.gradle.toolchains.foojay-resolver-convention\") version \"")
                .append(FOOJAY)
                .append("\"\n");
        sb.append("}\n\n");
        sb.append("rootProject.name = \"").append(kEsc(root.project().name())).append("\"\n");

        if (!names.isEmpty()) sb.append('\n');
        names.forEach((rel, name) -> {
            sb.append("include(\":").append(kEsc(name)).append("\")\n");
            if (rel.equals(name)) return;
            sb.append("project(\":").append(kEsc(name)).append("\").projectDir = file(\"");
            sb.append(kEsc(rel)).append("\")\n");
        });
        return sb.toString();
    }

    private static String renderBuild(JkBuild jk, Layout layout, Exporting exporting) {
        ImportReport.Builder report = exporting.report();
        Project p = jk.project();
        boolean kotlin = p.kotlin() != null;
        boolean app = jk.mainClass() != null;
        boolean assembly = jk.assembly();
        boolean nativeImg = jk.nativeMode() == JkBuild.NativeMode.ALWAYS;

        StringBuilder sb = new StringBuilder();
        sb.append("plugins {\n");
        // The api configuration exists only under java-library.
        boolean api =
                handsOut(jk, exporting) || !jk.dependencies().of(Scope.EXPORT).isEmpty();
        sb.append(api ? "    `java-library`\n" : "    java\n");
        List<String> own = kotlinNames(jk);
        for (String name : exporting.root() ? exporting.kotlin().keySet() : own) {
            sb.append("    kotlin(\"").append(name).append("\")");
            if (exporting.root()) {
                sb.append(" version \"")
                        .append(kEsc(exporting.kotlin().get(name)))
                        .append('"');
                if (!own.contains(name)) sb.append(" apply false");
            }
            sb.append('\n');
        }
        ExportProcessors processors = ExportProcessors.of(jk, exporting.found());
        boolean ksp = GradleCompiles.ksp(jk, processors);
        if (ksp || exporting.root() && !exporting.ksp().isEmpty()) {
            sb.append("    id(\"").append(GradleCompiles.KSP).append("\")");
            if (exporting.root()) {
                sb.append(" version \"").append(kEsc(exporting.ksp())).append('"');
                if (!ksp) sb.append(" apply false");
            }
            sb.append('\n');
        }
        if (p.isGroovy()) sb.append("    groovy\n");
        if (p.isScala()) sb.append("    scala\n");
        if (jk.build().war() != null) sb.append("    war\n");
        if (app) sb.append("    application\n");
        // Quarkus's test runner asks its Gradle plugin for the application; the two share the BOM's version.
        for (Dependency d : jk.dependencies().of(Scope.PLATFORM)) {
            if (!d.module().equals(QUARKUS_BOM)) continue;
            sb.append("    id(\"io.quarkus\") version \"")
                    .append(kEsc(GRADLE.version(d, exporting.locked(), ImportReport.builder())))
                    .append("\"\n");
        }
        // Map jk assemble packaging onto Gradle's Shadow plugin (export only).
        if (assembly)
            sb.append("    id(\"com.gradleup.shadow\") version \"")
                    .append(SHADOW)
                    .append("\"\n");
        if (nativeImg)
            sb.append("    id(\"org.graalvm.buildtools.native\") version \"")
                    .append(NATIVE)
                    .append("\"\n");
        sb.append("}\n\n");

        sb.append("group = \"").append(kEsc(p.group())).append("\"\n");
        sb.append("version = \"").append(kEsc(p.version())).append("\"\n");
        if (p.description() != null) {
            sb.append("description = \"").append(kEsc(p.description())).append("\"\n");
        }
        String path = exporting.projectPaths().get(p.group() + ":" + p.name());
        if (path != null && !path.equals(":" + p.name())) {
            sb.append("base.archivesName = \"").append(kEsc(p.name())).append("\"\n");
        }
        sb.append('\n');

        appendRepositories(sb, jk.repositories());
        appendOptional(sb, jk);
        appendDependencies(sb, jk, processors, exporting);
        appendToolchain(sb, jk);
        GradleCompiles.appendCompile(sb, jk, older(jk));
        GradleCompiles.appendProcessorSearch(sb, processors);
        if (ksp) GradleCompiles.appendKspOptions(sb, jk.build().kspOptions());
        VersionSelector scala = p.scala();
        if (scala != null) {
            sb.append("\nscala {\n    scalaVersion = \"")
                    .append(kEsc(GRADLE.version(scala, "scala", report)))
                    .append("\"\n}\n");
        }
        if (kotlin) appendKotlin(sb, jk, ExportKotlin.of(jk));
        appendSourceSets(sb, layout, p);
        if (app) {
            sb.append("\napplication {\n    mainClass = \"")
                    .append(kEsc(jk.mainClass()))
                    .append("\"\n");
            if (!jk.applicationJvmArgs().isEmpty()) {
                sb.append("    applicationDefaultJvmArgs = ")
                        .append(listOf(jk.applicationJvmArgs()))
                        .append('\n');
            }
            sb.append("}\n");
        }
        appendTest(sb, ExportTests.of(jk, report));
        appendManifest(sb, jk.manifest());
        if (assembly) sb.append(SHADOW_JAR);
        GRADLE.warnDropped(jk, processors, report);
        return sb.toString();
    }

    private static void appendRepositories(StringBuilder sb, List<RepositorySpec> repos) {
        sb.append("repositories {\n");
        // A repository of the build's own named central stands in for Maven Central, as in jk.
        boolean moved = repos.stream()
                .anyMatch(r -> r.name().equals(RepositorySpec.CENTRAL)
                        && !RepositorySpec.isCentralHost(r.url().getHost()));
        if (!moved) sb.append("    mavenCentral()\n");
        for (RepositorySpec r : repos) {
            if (r.blocked() || RepositorySpec.isCentralHost(r.url().getHost())) continue;
            List<String> body = new ArrayList<>();
            body.add("url = uri(\"" + kEsc(SafeUri.withoutUserInfo(r.url().toString())) + "\")");
            if (r.allowInsecure()) body.add("isAllowInsecureProtocol = true");
            if (!r.snapshots()) body.add("mavenContent { releasesOnly() }");
            if (!r.releases()) body.add("mavenContent { snapshotsOnly() }");
            sb.append("    maven { ").append(String.join("; ", body)).append(" }\n");
        }
        sb.append("}\n\n");
    }

    /** The scopes a program ships. */
    private static final List<Scope> SHIPPED = List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME);

    /** Whether {@code d}, in {@code scope}, is on the class paths of its own module alone. */
    private static boolean optional(Scope scope, Dependency d) {
        return d.optional() && SHIPPED.contains(scope);
    }

    /** The configurations of {@code optional = true}, which Gradle has none of: no dependent sees what is in them. */
    private static void appendOptional(StringBuilder sb, JkBuild jk) {
        JkBuild.Dependencies deps = jk.dependencies();
        boolean main = deps.of(Scope.EXPORT).stream().anyMatch(Dependency::optional)
                || deps.of(Scope.MAIN).stream().anyMatch(Dependency::optional);
        boolean runtime = deps.of(Scope.RUNTIME).stream().anyMatch(Dependency::optional);
        if (main) {
            appendOptional(
                    sb,
                    "optional",
                    List.of("compileClasspath", "runtimeClasspath", "testCompileClasspath", "testRuntimeClasspath"));
        }
        if (runtime) appendOptional(sb, "optionalRuntime", List.of("runtimeClasspath", "testRuntimeClasspath"));
    }

    private static void appendOptional(StringBuilder sb, String name, List<String> classpaths) {
        sb.append("// On this project's own class paths, and on no dependent's.\n");
        sb.append("val ").append(name).append(" by configurations.creating {\n");
        sb.append("    isCanBeConsumed = false\n    isCanBeResolved = false\n}\n");
        for (String classpath : classpaths) {
            sb.append("configurations.").append(classpath).append(" { extendsFrom(");
            sb.append(name).append(") }\n");
        }
        sb.append('\n');
    }

    private static void appendDependencies(
            StringBuilder sb, JkBuild jk, ExportProcessors processors, Exporting exporting) {
        Map<String, String> locked = exporting.locked();
        ImportReport.Builder report = exporting.report();
        // jk scope → Gradle configuration (inverse of GradleImporter.mapConfiguration).
        record Pair(Scope scope, String config) {}
        // A framework that runs its own program does so with what is provided; its war leaves that out.
        String runs = !runsProvided(jk) ? null : jk.build().war() != null ? "providedCompile" : "implementation";
        Pair[] order = {
            new Pair(Scope.EXPORT, "api"),
            // jk, like Maven, compiles a member against what the members it names compile against.
            new Pair(Scope.MAIN, handsOut(jk, exporting) ? "api" : "implementation"),
            new Pair(Scope.PROVIDED, "compileOnly"),
            new Pair(Scope.PROVIDED, "testImplementation"), // jk's tests, like Maven's, have what is provided
            new Pair(Scope.RUNTIME, "runtimeOnly"),
            new Pair(Scope.PROCESSOR, "annotationProcessor"),
            new Pair(Scope.TEST_PROCESSOR, "testAnnotationProcessor"),
            new Pair(Scope.TEST, "testImplementation"),
        };
        sb.append("dependencies {\n");
        for (Dependency d : jk.dependencies().of(Scope.PLATFORM)) {
            if (GRADLE.dropped(d, report)) continue;
            sb.append("    implementation(platform(\"")
                    .append(kEsc(gav(d, locked, report)))
                    .append("\"))\n");
        }
        for (Pair pr : order) {
            List<Dependency> declared = new ArrayList<>();
            // Gradle keeps a processor path a compile; jk's tests run the main compile's processors too.
            if (pr.scope() == Scope.TEST_PROCESSOR && jk.dependencies().testProcessorsInherit()) {
                declared.addAll(jk.dependencies().of(Scope.PROCESSOR));
            }
            declared.addAll(jk.dependencies().of(pr.scope()));
            for (Dependency d : declared) {
                if (GRADLE.dropped(d, report)) continue;
                boolean brought = pr.scope() == Scope.PROVIDED && runs != null && !d.optional();
                // On the tests' class path by the configuration it is in.
                if (brought && pr.config().equals("testImplementation")) continue;
                String projectPath = exporting.projectPaths().get(d.module());
                if (projectPath != null) GRADLE.warnTests(d, report);
                String notation = projectPath != null
                        ? "project(\"" + kEsc(projectPath) + "\")"
                        : "\"" + kEsc(gav(d, locked, report)) + "\"";
                String config = !optional(pr.scope(), d)
                        ? brought && runs != null ? runs : pr.config()
                        : pr.scope() == Scope.RUNTIME ? "optionalRuntime" : "optional";
                List<String> configs = pr.scope() == Scope.PROCESSOR || pr.scope() == Scope.TEST_PROCESSOR
                        ? GradleCompiles.processorConfigurations(config, d, jk, processors)
                        : List.of(config);
                for (String each : configs) {
                    sb.append("    ").append(each).append('(').append(notation).append(')');
                    sb.append(excludeBlock(d.exclusions())).append('\n');
                }
            }
        }
        // [java.managed-dependencies] are Gradle's constraints, strict ones: jk's pin holds where a library
        // asks for a newer version too, which a plain constraint gives way to.
        List<Dependency> managed = new ArrayList<>(jk.dependencies().of(Scope.MANAGED));
        for (Dependency d : managed) {
            if (d.exclusions().isEmpty()) continue;
            report.warning(d.module() + ": exclusions " + String.join(", ", d.exclusions())
                    + " dropped; add them where the dependency is declared");
        }
        managed.removeIf(Dependency::isPlatformManaged);
        if (!managed.isEmpty()) {
            sb.append("    constraints {\n");
            // A processor path is resolved apart from the class paths, and a managed version holds on both.
            List<String> paths = new ArrayList<>(List.of("implementation"));
            if (!jk.dependencies().of(Scope.PROCESSOR).isEmpty()) paths.add("annotationProcessor");
            if (!jk.dependencies().of(Scope.TEST_PROCESSOR).isEmpty()
                    || paths.size() > 1 && jk.dependencies().testProcessorsInherit()) {
                paths.add("testAnnotationProcessor");
            }
            if (processors.ksp(jk, jk.dependencies().of(Scope.PROCESSOR))) paths.add("ksp");
            if (processors.ksp(jk, ExportProcessors.testPath(jk))) paths.add("kspTest");
            boolean one = paths.size() == 1;
            if (!one) {
                sb.append("        for (path in ").append(listOf(paths)).append(") {\n");
            }
            for (Dependency d : managed) {
                if (GRADLE.dropped(d, report)) continue;
                sb.append(one ? "        implementation(\"" : "            path(\"")
                        .append(kEsc(d.module()))
                        .append("\") { version { strictly(\"")
                        .append(kEsc(GRADLE.version(d, locked, report)))
                        .append("\") } }\n");
            }
            if (!one) sb.append("        }\n");
            sb.append("    }\n");
        }
        sb.append("}\n");
        appendLeftOut(sb, jk, exporting);
        if (jk.build().war() != null && !warHasOptional(jk, locked)) appendWarClasspath(sb, jk, exporting);
    }

    /** Whether the project's framework runs its program with what is provided, as Spring Boot and Grails do. */
    private static boolean runsProvided(JkBuild jk) {
        return jk.pluginConfig("spring-boot").isPresent()
                || jk.pluginConfig("grails").isPresent();
    }

    /**
     * What is provided and nothing else of the project's own declares, off the runtime class path:
     * Gradle's {@code compileOnly} leaves there what another dependency brings.
     */
    private static void appendLeftOut(StringBuilder sb, JkBuild jk, Exporting exporting) {
        List<Dependency> left = jk.dependencies().of(Scope.PROVIDED).stream()
                .filter(d -> d.optional() || !runsProvided(jk))
                .toList();
        String excludes = excludes(left, true, jk, exporting);
        if (excludes.isEmpty()) return;
        sb.append("\n// Where the program runs brings these, so it ships none of them.\n");
        sb.append("configurations.runtimeClasspath {\n").append(excludes).append("}\n");
    }

    /** Whether the war of {@code jk} holds what is optional: Spring Boot's does below 4.0, no other. */
    private static boolean warHasOptional(JkBuild jk, Map<String, String> locked) {
        String boot = locked.get("org.springframework.boot:spring-boot");
        return runsProvided(jk) && boot != null && Versions.compare(boot, "4.0") < 0;
    }

    /**
     * A class path of the war's own, without what is optional and what that alone brings, as jk's war
     * and Maven's have it: Gradle's war holds the whole runtime class path. The versions are that path's.
     */
    private static void appendWarClasspath(StringBuilder sb, JkBuild jk, Exporting exporting) {
        List<Dependency> optional = new ArrayList<>();
        for (Scope scope : SHIPPED) {
            for (Dependency d : jk.dependencies().of(scope)) if (d.optional()) optional.add(d);
        }
        if (optional.isEmpty()) return;
        optional.addAll(jk.dependencies().of(Scope.PROVIDED));
        sb.append("\n// The war holds nothing that is optional: that is on this project's own class paths alone.\n")
                .append("val warClasspath = configurations.create(\"warClasspath\") {\n")
                .append("    isCanBeConsumed = false\n")
                .append("    extendsFrom(configurations.implementation.get(), configurations.runtimeOnly.get())\n")
                .append("    attributes.attribute(Usage.USAGE_ATTRIBUTE, objects.named(Usage.JAVA_RUNTIME))\n")
                .append("    attributes.attribute(LibraryElements.LIBRARY_ELEMENTS_ATTRIBUTE, ")
                .append("objects.named(LibraryElements.JAR))\n")
                .append("    shouldResolveConsistentlyWith(configurations.runtimeClasspath.get())\n")
                .append(excludes(optional, false, jk, exporting))
                .append("}\n")
                .append("tasks.war { setClasspath(sourceSets.main.get().output + warClasspath) }\n");
    }

    /** An {@code exclude} for each of {@code left} that {@code jk} does not declare elsewhere to ship. */
    private static String excludes(List<Dependency> left, boolean optionalShips, JkBuild jk, Exporting exporting) {
        Set<String> modules = new LinkedHashSet<>();
        for (Dependency d : left) if (!GRADLE.dropped(d, exporting.report())) modules.add(d.module());
        for (Scope scope : SHIPPED) {
            for (Dependency d : jk.dependencies().of(scope)) {
                if (optionalShips || !d.optional()) modules.remove(d.module());
            }
        }
        StringBuilder sb = new StringBuilder();
        for (String module : modules) {
            int colon = module.indexOf(':');
            // Gradle knows a project by its name in the build, which is its path's last part.
            String path = exporting.projectPaths().get(module);
            String name = path == null ? module.substring(colon + 1) : path.substring(path.lastIndexOf(':') + 1);
            sb.append("    exclude(group = \"").append(kEsc(module.substring(0, colon)));
            sb.append("\", module = \"").append(kEsc(name)).append("\")\n");
        }
        return sb.toString();
    }

    /**
     * The exclusions of one dependency as its declaration's block: {@code exclude(group = …, module
     * = …)} per {@code group:artifact}, a {@code *} side left out, and {@code *:*} — the whole
     * subtree — as {@code isTransitive = false}. Empty when the edge prunes nothing.
     */
    static String excludeBlock(List<String> exclusions) {
        if (exclusions.isEmpty()) return "";
        StringBuilder sb = new StringBuilder(" {\n");
        for (String exclusion : exclusions) {
            int colon = exclusion.indexOf(':');
            String group = colon < 0 ? exclusion : exclusion.substring(0, colon);
            String module = colon < 0 ? "*" : exclusion.substring(colon + 1);
            if ("*".equals(group) && "*".equals(module)) {
                sb.append("        isTransitive = false\n");
                continue;
            }
            List<String> args = new ArrayList<>(2);
            if (!"*".equals(group)) args.add("group = \"" + kEsc(group) + "\"");
            if (!"*".equals(module)) args.add("module = \"" + kEsc(module) + "\"");
            sb.append("        exclude(").append(String.join(", ", args)).append(")\n");
        }
        return sb.append("    }").toString();
    }

    /**
     * jk's {@link Layout#SIMPLE} layout is Mill-like ({@code ./src}, {@code ./test/src},
     * {@code ./resources}, {@code ./test/resources}) where Gradle defaults to {@code src/main/java}.
     * Remap the source sets so the exported build compiles the same files.
     */
    private static void appendSourceSets(StringBuilder sb, Layout layout, Project p) {
        if (layout != Layout.SIMPLE) return;
        sb.append("\nsourceSets {\n");
        appendSourceSet(sb, "main", "src", "resources", p);
        appendSourceSet(sb, "test", "test/src", "test/resources", p);
        sb.append("}\n");
    }

    private static void appendSourceSet(StringBuilder sb, String set, String sources, String resources, Project p) {
        sb.append("    ").append(set).append(" {\n");
        sb.append("        java.setSrcDirs(listOf(\"").append(sources).append("\"))\n");
        List<String> joint = new ArrayList<>();
        if (p.isGroovy()) joint.add("groovy");
        if (p.isScala()) joint.add("scala");
        if (p.kotlin() != null) {
            sb.append("        kotlin.setSrcDirs(listOf(\"").append(sources).append("\"))\n");
        }
        for (String language : joint) {
            sb.append("        ").append(language).append(".setSrcDirs(listOf(\"");
            sb.append(sources).append("\"))\n");
            // Its compiler takes the Java files of its directories too, which compileJava has.
            sb.append("        ").append(language).append(".exclude(\"**/*.java\")\n");
        }
        sb.append("        resources.setSrcDirs(listOf(\"").append(resources).append("\"))\n");
        sb.append("    }\n");
    }

    /**
     * The JDK Gradle compiles and tests with: the one {@code jk} names, else its Java level's, the
     * tests' when that is higher. A level JUnit does not run on is compiled for by the current LTS, as
     * jk does.
     */
    private static int toolchain(JkBuild jk) {
        Project p = jk.project();
        if (p.jdkMajor() > 0) return p.jdkMajor();
        boolean old = p.javaRelease() > 0 && p.javaRelease() < JUNIT_JAVA;
        return old ? JdkLts.OFFLINE_LATEST_LTS : jk.build().javac().testRelease(p.javaRelease());
    }

    private static void appendToolchain(StringBuilder sb, JkBuild jk) {
        int major = toolchain(jk);
        if (major <= 0) return;
        sb.append("\njava {\n    toolchain {\n        languageVersion = JavaLanguageVersion.of(")
                .append(major)
                .append(")\n    }\n");
        // Gradle refuses a library newer than the Java level; jk asks what the JDK that runs it can load.
        if (older(jk)) sb.append("    disableAutoTargetJvm()\n");
        sb.append("}\n");
    }

    /** Whether another member compiles against {@code jk}. */
    private static boolean handsOut(JkBuild jk, Exporting exporting) {
        return exporting
                .used()
                .contains(jk.project().group() + ":" + jk.project().name());
    }

    /** Whether {@code jk} compiles for a Java older than its JDK's. */
    private static boolean older(JkBuild jk) {
        int release = jk.project().javaRelease();
        return release > 0 && toolchain(jk) > release;
    }

    /** kotlinc's own options, when any is off its default. */
    private static void appendKotlin(StringBuilder sb, JkBuild jk, ExportKotlin kotlinc) {
        if (!older(jk) && !kotlinc.javaParameters() && kotlinc.args().isEmpty()) return;
        sb.append("\nkotlin {\n    compilerOptions {\n");
        if (older(jk)) {
            sb.append("        jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.fromTarget(\"")
                    .append(ExportTarget.level(jk.project().javaRelease()))
                    .append("\")\n");
        }
        if (kotlinc.javaParameters()) sb.append("        javaParameters = true\n");
        if (!kotlinc.args().isEmpty()) {
            sb.append("        freeCompilerArgs.addAll(")
                    .append(strings(kotlinc.args()))
                    .append(")\n");
        }
        sb.append("    }\n}\n");
    }

    /** The test task on the JUnit Platform, over the classes and tags of jk's default suite. */
    private static void appendTest(StringBuilder sb, ExportTests tests) {
        sb.append("\ntasks.test {\n    useJUnitPlatform {\n        excludeTags(")
                .append(strings(tests.excludedTags()))
                .append(")\n    }\n");
        for (String glob : tests.includes()) {
            sb.append("    include(\"").append(kEsc(glob + ".class")).append("\")\n");
        }
        for (String glob : tests.excludes()) {
            sb.append("    exclude(")
                    .append(strings(List.of(glob + ".class", glob + "$*.class")))
                    .append(")\n");
        }
        if (!tests.jvmArgs().isEmpty()) {
            sb.append("    jvmArgs(").append(strings(tests.jvmArgs())).append(")\n");
        }
        tests.systemProperties()
                .forEach((k, v) -> sb.append("    systemProperty(")
                        .append(strings(List.of(k, v)))
                        .append(")\n"));
        tests.env()
                .forEach((k, v) -> sb.append("    environment(")
                        .append(strings(List.of(k, v)))
                        .append(")\n"));
        sb.append("}\n");
    }

    static String listOf(List<String> values) {
        return "listOf(" + strings(values) + ")";
    }

    private static String strings(List<String> values) {
        List<String> quoted = new ArrayList<>(values.size());
        for (String v : values) quoted.add("\"" + kEsc(v) + "\"");
        return String.join(", ", quoted);
    }

    private static void appendManifest(StringBuilder sb, Map<String, String> manifest) {
        if (manifest.isEmpty()) return;
        sb.append("\ntasks.jar {\n    manifest {\n        attributes(mapOf(\n");
        int i = 0;
        for (Map.Entry<String, String> e : manifest.entrySet()) {
            sb.append("            \"")
                    .append(kEsc(e.getKey()))
                    .append("\" to \"")
                    .append(kEsc(e.getValue()))
                    .append('"');
            sb.append(++i < manifest.size() ? ",\n" : "\n");
        }
        sb.append("        ))\n    }\n}\n");
    }

    /**
     * {@code group:artifact:version}, plus {@code :classifier} for a classified or tests-kind edge.
     * Lock rows key on the package id ({@code g:a:jar:classifier}); a bare {@code group:artifact}
     * key is read when no row matches.
     */
    private static String gav(Dependency d, Map<String, String> locked, ImportReport.Builder report) {
        String v = GRADLE.version(d, locked, report);
        String classifier = d.isTestsKind() ? PackageId.TESTS_CLASSIFIER : d.classifier();
        return d.module() + ":" + v + (classifier == null || classifier.isBlank() ? "" : ":" + classifier);
    }

    /** Escape a Kotlin string literal: {@code \}, {@code "}, the template {@code $}, line breaks and tabs. */
    static String kEsc(@Nullable String s) {
        if (s == null) return "";
        StringBuilder out = new StringBuilder(s.length());
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '\\' -> out.append("\\\\");
                case '"' -> out.append("\\\"");
                case '$' -> out.append("\\$");
                case '\n' -> out.append("\\n");
                case '\r' -> out.append("\\r");
                case '\t' -> out.append("\\t");
                default -> out.append(c);
            }
        }
        return out.toString();
    }
}
