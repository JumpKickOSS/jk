// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static cc.jumpkick.compat.ExportTarget.MAVEN;

import cc.jumpkick.compat.ExportTarget;
import cc.jumpkick.compat.ExportTests;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Layout;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.pom.PomXml;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Renders a {@link JkBuild} as a Maven {@code pom.xml} (companion to {@code PomImporter}).
 * Platform → dependencyManagement import; processor → annotationProcessorPaths; workspace root →
 * packaging pom + modules; a workspace sibling → its coordinate, at {@code ${project.version}} when
 * it shares the module's version. Features, profiles and the dev tables are dropped with a report
 * row; floating selectors collapse with a warning.
 */
public final class PomExporter {

    public record Result(String xml, ImportReport report) {}

    private PomExporter() {}

    /** Export with traditional (Maven) source dirs and no locked versions (collapses selectors). */
    public static Result export(JkBuild jkBuild) {
        return export(jkBuild, Layout.TRADITIONAL, Map.of());
    }

    /** Export with traditional (Maven) source dirs. */
    public static Result export(JkBuild jkBuild, Map<String, String> locked) {
        return export(jkBuild, Layout.TRADITIONAL, locked);
    }

    /**
     * Export as {@code pom.xml}. {@code locked} module→version uses exact pins when present;
     * otherwise selectors collapse with a warning. {@code SIMPLE} emits flat source dirs.
     */
    public static Result export(JkBuild jkBuild, Layout layout, Map<String, String> locked) {
        return export(jkBuild, layout, locked, Set.of());
    }

    /**
     * Export one member of a workspace: its {@code workspace = true} edges name the sibling's
     * coordinate or the root's {@code [workspace.java.dependencies]} entry.
     */
    public static Result export(
            JkBuild root, JkBuild member, Collection<JkBuild> members, Layout layout, Map<String, String> locked) {
        Set<String> siblings = new HashSet<>();
        for (JkBuild m : members)
            siblings.add(m.project().group() + ":" + m.project().name());
        return export(WorkspaceMerge.resolveSiblingCoordinates(root, member, members), layout, locked, siblings);
    }

    /** {@code siblings} holds the {@code group:artifact} of every workspace member. */
    private static Result export(JkBuild jkBuild, Layout layout, Map<String, String> locked, Set<String> siblings) {
        if (locked == null) locked = Map.of();
        if (layout == null) layout = Layout.TRADITIONAL;
        ImportReport.Builder report = ImportReport.builder();
        StringBuilder sb = new StringBuilder(1024);
        PomXml.appendPreamble(sb);

        Project p = jkBuild.project();
        appendCoords(sb, p, packaging(jkBuild));
        appendProperties(sb, jkBuild);
        appendModules(sb, jkBuild);
        appendRepositories(sb, jkBuild.repositories());
        appendDependencyManagement(
                sb,
                jkBuild.dependencies().of(Scope.PLATFORM),
                jkBuild.dependencies().of(Scope.MANAGED),
                locked,
                report);
        appendDependencies(sb, p, jkBuild.dependencies(), jkBuild.build().war() != null, siblings, locked, report);
        appendBuild(sb, jkBuild, layout, locked, report);
        MAVEN.warnDropped(jkBuild, report);
        if (!jkBuild.applicationJvmArgs().isEmpty()) report.warning("[java.application] jvm-args dropped");

        sb.append("</project>\n");
        return new Result(sb.toString(), report.build());
    }

    /** {@code pom} for a workspace root, {@code war} for a module with a {@code [java.war]} table, else {@code jar}. */
    private static String packaging(JkBuild jkBuild) {
        if (jkBuild.isWorkspaceRoot()) return "pom";
        return jkBuild.build().war() != null ? "war" : "jar";
    }

    private static void appendCoords(StringBuilder sb, Project p, String packaging) {
        sb.append("  <groupId>").append(PomXml.escape(p.group())).append("</groupId>\n");
        sb.append("  <artifactId>").append(PomXml.escape(p.name())).append("</artifactId>\n");
        sb.append("  <version>").append(PomXml.escape(p.version())).append("</version>\n");
        sb.append("  <packaging>").append(packaging).append("</packaging>\n");
        if (p.description() != null) {
            sb.append("  <description>").append(PomXml.escape(p.description())).append("</description>\n");
        }
    }

    private static void appendProperties(StringBuilder sb, JkBuild jkBuild) {
        Project p = jkBuild.project();
        sb.append('\n');
        sb.append("  <properties>\n");
        sb.append("    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>\n");
        appendLevel(sb, "    ", "maven.compiler.", ExportTarget.sourceTarget(jkBuild), p.javaRelease());
        sb.append("  </properties>\n");
    }

    /** The Java level as the compiler's {@code release}, or as its {@code source} and {@code target}. */
    private static void appendLevel(StringBuilder sb, String indent, String prefix, boolean sourceTarget, int release) {
        String form = sourceTarget
                ? "%1$s<%2$ssource>%3$s</%2$ssource>\n%1$s<%2$starget>%3$s</%2$starget>\n"
                : "%1$s<%2$srelease>%3$s</%2$srelease>\n";
        // javac's --release takes 8, where its -source and -target took 1.8 first.
        String level = sourceTarget ? ExportTarget.level(release) : String.valueOf(release);
        sb.append(form.formatted(indent, prefix, level));
    }

    private static void appendModules(StringBuilder sb, JkBuild jkBuild) {
        if (!jkBuild.isWorkspaceRoot()) return;
        sb.append('\n');
        sb.append("  <modules>\n");
        for (String module : Objects.requireNonNull(jkBuild.workspace()).modules()) {
            sb.append("    <module>").append(PomXml.escape(module)).append("</module>\n");
        }
        sb.append("  </modules>\n");
    }

    private static void appendRepositories(StringBuilder sb, List<RepositorySpec> declared) {
        List<RepositorySpec> repos = declared.stream().filter(r -> !r.blocked()).toList();
        if (repos.isEmpty()) return;
        sb.append('\n');
        sb.append("  <repositories>\n");
        for (RepositorySpec r : repos) {
            sb.append("    <repository>\n");
            sb.append("      <id>").append(PomXml.escape(r.name())).append("</id>\n");
            sb.append("      <url>").append(PomXml.escape(r.url().toString())).append("</url>\n");
            if (!r.releases()) sb.append("      <releases><enabled>false</enabled></releases>\n");
            if (!r.snapshots()) sb.append("      <snapshots><enabled>false</enabled></snapshots>\n");
            sb.append("    </repository>\n");
        }
        sb.append("  </repositories>\n");
    }

    /**
     * BOM imports, then one plain managed {@code <dependency>} per {@code [java.managed-dependencies]}
     * entry, its exclusions included.
     */
    private static void appendDependencyManagement(
            StringBuilder sb,
            List<Dependency> platforms,
            List<Dependency> managed,
            Map<String, String> locked,
            ImportReport.Builder report) {
        if (platforms.isEmpty() && managed.isEmpty()) return;
        sb.append('\n'); // export POM separates sections with a blank line (publish POM does not)
        List<Dependency> mappable = new ArrayList<>(managed.size());
        for (Dependency d : managed) {
            if (!MAVEN.dropped(d, report)) mappable.add(d);
        }
        PomXml.appendManagedDependencies(sb, platforms, d -> MAVEN.version(d, locked, report), mappable);
    }

    private static void appendDependencies(
            StringBuilder sb,
            Project p,
            JkBuild.Dependencies deps,
            boolean war,
            Set<String> siblings,
            Map<String, String> locked,
            ImportReport.Builder report) {
        // Maven emits compile / runtime / provided / test under <dependencies>; export and main are
        // both compile scope. Platform and processor are handled elsewhere.
        Scope[] order = {Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.TEST};
        boolean any = false;
        for (Scope s : order) {
            if (!deps.of(s).isEmpty()) {
                any = true;
                break;
            }
        }
        if (!any) return;

        sb.append('\n');
        sb.append("  <dependencies>\n");
        for (Scope s : order) {
            for (Dependency d : deps.of(s)) {
                if (MAVEN.dropped(d, report)) continue;
                if (siblings.contains(d.module())) MAVEN.warnTests(d, report);
                String version = siblings.contains(d.module())
                                && d.version() instanceof VersionSelector.Exact e
                                && e.version().equals(p.version())
                        ? "${project.version}"
                        : MAVEN.version(d, locked, report);
                // The war plugin leaves a war's own optional dependencies out of it; jk's war has them.
                PomXml.appendDependency(sb, war ? d.withOptional(false) : d, version, PomXml.mavenScope(s));
            }
        }
        sb.append("  </dependencies>\n");
    }

    // Plugin coordinates baked into exported POMs — bump as upstreams release.
    private static final String TOOLCHAINS_PLUGIN = "4.5.0"; // org.mvnsearch:toolchains-maven-plugin (foojay)
    private static final String SHADE_PLUGIN = "3.6.2"; // org.apache.maven.plugins:maven-shade-plugin
    private static final String NATIVE_PLUGIN = "1.1.21"; // org.graalvm.buildtools:native-maven-plugin
    private static final String WAR_PLUGIN = "3.5.1"; // org.apache.maven.plugins:maven-war-plugin
    private static final String JAR_PLUGIN = "3.5.1"; // org.apache.maven.plugins:maven-jar-plugin
    private static final String SUREFIRE_PLUGIN = "3.5.6"; // org.apache.maven.plugins:maven-surefire-plugin
    private static final String COMPILER_PLUGIN = "3.16.0"; // org.apache.maven.plugins:maven-compiler-plugin

    private static void appendBuild(
            StringBuilder sb, JkBuild jkBuild, Layout layout, Map<String, String> locked, ImportReport.Builder report) {
        Project p = jkBuild.project();
        List<Dependency> processors = jkBuild.dependencies().of(Scope.PROCESSOR);
        List<Dependency> testProcessors = jkBuild.dependencies().of(Scope.TEST_PROCESSOR);
        // Every module pins the compiler plugin: the one an older Maven binds by default predates
        // <release> and would compile without --release. A workspace root is pom packaging and
        // compiles nothing.
        boolean compiler = !jkBuild.isWorkspaceRoot();
        boolean kotlin = p.kotlin() != null;
        boolean toolchain = p.jdk() != null && !p.jdk().isBlank();
        boolean assembly = jkBuild.assembly();
        boolean nativeImg = jkBuild.nativeMode() == JkBuild.NativeMode.ALWAYS;
        boolean jarManifest = jkBuild.mainClass() != null || !jkBuild.manifest().isEmpty();
        boolean anyPlugin = compiler || kotlin || toolchain || assembly || nativeImg || jarManifest;
        boolean simple = layout == Layout.SIMPLE;
        if (!anyPlugin && !simple) return;

        sb.append('\n').append("  <build>\n");
        // jk's simple Mill-like layout (./src + ./test/src) → Maven's source/test dirs.
        if (simple) {
            sb.append("    <sourceDirectory>src</sourceDirectory>\n");
            sb.append("    <testSourceDirectory>test/src</testSourceDirectory>\n");
            sb.append("    <resources><resource><directory>resources</directory></resource></resources>\n");
            sb.append("    <testResources><testResource><directory>test/resources</directory>")
                    .append("</testResource></testResources>\n");
        }
        if (anyPlugin) {
            sb.append("    <plugins>\n");
            if (compiler) PomLanguages.append(sb, jkBuild, simple, report);
            if (compiler) {
                appendCompilerPlugin(
                        sb,
                        processors,
                        testProcessors,
                        jkBuild.dependencies().testProcessorsInherit(),
                        ExportTarget.sourceTarget(jkBuild),
                        p.javaRelease(),
                        jkBuild.build().javac().args(),
                        locked,
                        report);
                appendSurefirePlugin(sb, ExportTests.of(jkBuild, report));
            }
            if (compiler) PomTransforms.append(sb, jkBuild, report);
            if (toolchain) appendToolchainsPlugin(sb, p);
            if (jarManifest) appendJarPlugin(sb, jkBuild.mainClass(), jkBuild.manifest());
            if (packaging(jkBuild).equals("war")) sb.append(WAR);
            // Map jk assemble packaging onto maven-shade-plugin (export only).
            if (assembly) {
                sb.append(SHADE);
                warnUnmerged(jkBuild, report);
            }
            if (nativeImg) appendNativePlugin(sb, jkBuild);
            sb.append("    </plugins>\n");
        }
        sb.append("  </build>\n");
    }

    /**
     * Surefire at a version that runs the JUnit Platform, over every class of the test sources (its
     * own default reads four name patterns, where jk asks the engines), less what jk's default
     * suite leaves out.
     */
    private static void appendSurefirePlugin(StringBuilder sb, ExportTests tests) {
        sb.append("      <plugin>\n");
        sb.append("        <groupId>org.apache.maven.plugins</groupId>\n");
        sb.append("        <artifactId>maven-surefire-plugin</artifactId>\n");
        sb.append("        <version>").append(SUREFIRE_PLUGIN).append("</version>\n");
        sb.append("        <configuration>\n");
        List<String> includes = tests.includes().isEmpty() ? List.of("**/*") : tests.includes();
        sb.append("          <includes>\n");
        for (String glob : includes) element(sb, "            ", "include", glob + ".class");
        sb.append("          </includes>\n");
        if (!tests.excludes().isEmpty()) {
            sb.append("          <excludes>\n");
            element(sb, "            ", "exclude", "**/*$*"); // Surefire's own default, which this list replaces
            for (String glob : tests.excludes()) element(sb, "            ", "exclude", glob + ".class");
            sb.append("          </excludes>\n");
        }
        element(sb, "          ", "excludedGroups", String.join(",", tests.excludedTags()));
        if (!tests.jvmArgs().isEmpty()) {
            List<String> args = new ArrayList<>();
            for (String arg : tests.jvmArgs()) args.add(arg.contains(" ") ? "\"" + arg + "\"" : arg);
            element(sb, "          ", "argLine", String.join(" ", args));
        }
        appendMap(sb, "systemPropertyVariables", tests.systemProperties());
        appendMap(sb, "environmentVariables", tests.env());
        sb.append("        </configuration>\n");
        sb.append("      </plugin>\n");
    }

    private static void appendMap(StringBuilder sb, String name, Map<String, String> values) {
        if (values.isEmpty()) return;
        sb.append("          <").append(name).append(">\n");
        values.forEach((key, value) -> element(sb, "            ", key, value));
        sb.append("          </").append(name).append(">\n");
    }

    static void element(StringBuilder sb, String indent, String name, String text) {
        sb.append(indent).append('<').append(name).append('>').append(PomXml.escape(text));
        sb.append("</").append(name).append(">\n");
    }

    /**
     * The compiler plugin at a pinned version that reads {@code <release>}, with
     * {@code [java.processor-dependencies]} as the plugin's own {@code <annotationProcessorPaths>}, which
     * reach both compiles; {@code [java.test-processor-dependencies]} as a {@code testCompile} execution
     * whose paths replace the plugin's with the shared list plus its own, so compile-test alone
     * runs them. Under {@code inherit = false} the execution's paths are the test table alone, an
     * empty list when the table names none, which leaves testCompile discovering processors on its
     * classpath as jk's compile-test then does.
     */
    private static void appendCompilerPlugin(
            StringBuilder sb,
            List<Dependency> processors,
            List<Dependency> testProcessors,
            boolean inherit,
            boolean sourceTarget,
            int release,
            List<String> args,
            Map<String, String> locked,
            ImportReport.Builder report) {
        sb.append("      <plugin>\n");
        sb.append("        <groupId>org.apache.maven.plugins</groupId>\n");
        sb.append("        <artifactId>maven-compiler-plugin</artifactId>\n");
        sb.append("        <version>").append(COMPILER_PLUGIN).append("</version>\n");
        sb.append("        <configuration>\n");
        appendLevel(sb, "          ", "", sourceTarget, release);
        if (!args.isEmpty()) {
            sb.append("          <compilerArgs>\n");
            for (String arg : args) element(sb, "            ", "arg", arg);
            sb.append("          </compilerArgs>\n");
        }
        if (!processors.isEmpty()) appendProcessorPaths(sb, processors, "          ", false, locked, report);
        if (!processors.isEmpty() || !testProcessors.isEmpty()) {
            // What a processor brings is at the managed version too, as on the class path.
            element(sb, "          ", "annotationProcessorPathsUseDepMgmt", "true");
        }
        sb.append("        </configuration>\n");
        if (!testProcessors.isEmpty() || (!inherit && !processors.isEmpty())) {
            List<Dependency> all = new ArrayList<>(inherit ? processors : List.of());
            all.addAll(testProcessors);
            sb.append("        <executions>\n");
            sb.append("          <execution>\n");
            sb.append("            <id>default-testCompile</id>\n");
            sb.append("            <goals><goal>testCompile</goal></goals>\n");
            sb.append("            <configuration>\n");
            appendProcessorPaths(sb, all, "              ", true, locked, report);
            sb.append("            </configuration>\n");
            sb.append("          </execution>\n");
            sb.append("        </executions>\n");
        }
        sb.append("      </plugin>\n");
    }

    /** One {@code <path>} per processor; {@code override} makes the list replace the plugin's own. */
    private static void appendProcessorPaths(
            StringBuilder sb,
            List<Dependency> processors,
            String indent,
            boolean override,
            Map<String, String> locked,
            ImportReport.Builder report) {
        sb.append(indent)
                .append(
                        override
                                ? "<annotationProcessorPaths combine.self=\"override\">"
                                : "<annotationProcessorPaths>")
                .append('\n');
        for (Dependency d : processors) {
            sb.append(indent).append("  <path>\n");
            sb.append(indent)
                    .append("    <groupId>")
                    .append(PomXml.escape(d.group()))
                    .append("</groupId>\n");
            sb.append(indent)
                    .append("    <artifactId>")
                    .append(PomXml.escape(d.name()))
                    .append("</artifactId>\n");
            sb.append(indent)
                    .append("    <version>")
                    .append(PomXml.escape(MAVEN.version(d, locked, report)))
                    .append("</version>\n");
            sb.append(indent).append("  </path>\n");
        }
        sb.append(indent).append("</annotationProcessorPaths>\n");
    }

    /**
     * Foojay-backed toolchains plugin — auto-downloads the project's JDK (the Maven analog of
     * Gradle's foojay-resolver), so `project.jdk` reproduces jk's JDK auto-provisioning rather than
     * requiring a hand-edited toolchains.xml.
     */
    private static void appendToolchainsPlugin(StringBuilder sb, Project p) {
        int major = p.jdkMajor();
        sb.append("      <plugin>\n");
        sb.append("        <groupId>org.mvnsearch</groupId>\n");
        sb.append("        <artifactId>toolchains-maven-plugin</artifactId>\n");
        sb.append("        <version>").append(TOOLCHAINS_PLUGIN).append("</version>\n");
        sb.append("        <executions><execution><goals><goal>toolchain</goal></goals></execution></executions>\n");
        sb.append("        <configuration>\n          <toolchains>\n            <jdk>\n");
        sb.append("              <version>")
                .append(major > 0 ? major : p.javaRelease())
                .append("</version>\n");
        sb.append("            </jdk>\n          </toolchains>\n        </configuration>\n");
        sb.append("      </plugin>\n");
    }

    private static void appendJarPlugin(StringBuilder sb, @Nullable String mainClass, Map<String, String> manifest) {
        sb.append("      <plugin>\n");
        sb.append("        <groupId>org.apache.maven.plugins</groupId>\n");
        sb.append("        <artifactId>maven-jar-plugin</artifactId>\n");
        sb.append("        <version>").append(JAR_PLUGIN).append("</version>\n");
        sb.append("        <configuration>\n          <archive>\n            <manifest>\n");
        if (mainClass != null) {
            sb.append("              <mainClass>")
                    .append(PomXml.escape(mainClass))
                    .append("</mainClass>\n");
        }
        if (!manifest.isEmpty()) {
            sb.append("            </manifest>\n            <manifestEntries>\n");
            for (Map.Entry<String, String> e : manifest.entrySet()) {
                sb.append("              <")
                        .append(PomXml.escape(e.getKey()))
                        .append('>')
                        .append(PomXml.escape(e.getValue()))
                        .append("</")
                        .append(PomXml.escape(e.getKey()))
                        .append(">\n");
            }
            sb.append("            </manifestEntries>\n");
        } else {
            sb.append("            </manifest>\n");
        }
        sb.append("          </archive>\n        </configuration>\n");
        sb.append("      </plugin>\n");
    }

    /**
     * jk's fat jar: {@code <name>-<version>-all.jar} beside the plain one, the files several jars have
     * merged, and the signatures left out, which no merged jar satisfies.
     */
    private static final String SHADE = """
                  <plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-shade-plugin</artifactId>
                    <version>%s</version>
                    <executions><execution><phase>package</phase><goals><goal>shade</goal></goals></execution></executions>
                    <configuration>
                      <shadedArtifactAttached>true</shadedArtifactAttached>
                      <shadedClassifierName>all</shadedClassifierName>
                      <createDependencyReducedPom>false</createDependencyReducedPom>
                      <transformers>
                        <transformer implementation="%2$s.ServicesResourceTransformer"/>
                        <transformer implementation="%2$s.ManifestResourceTransformer">
                          <manifestEntries><Multi-Release>true</Multi-Release></manifestEntries>
                        </transformer>
                        <transformer implementation="%2$s.AppendingTransformer">
                          <resource>reference.conf</resource>
                        </transformer>
                        <transformer implementation="%2$s.AppendingTransformer">
                          <resource>META-INF/spring.handlers</resource>
                        </transformer>
                        <transformer implementation="%2$s.AppendingTransformer">
                          <resource>META-INF/spring.schemas</resource>
                        </transformer>
                        <transformer implementation="%2$s.AppendingTransformer">
                          <resource>META-INF/spring/org.springframework.boot.autoconfigure.AutoConfiguration.imports</resource>
                        </transformer>
                      </transformers>
                      <filters>
                        <filter>
                          <artifact>*:*</artifact>
                          <excludes>
                            <exclude>META-INF/*.SF</exclude>
                            <exclude>META-INF/*.DSA</exclude>
                            <exclude>META-INF/*.RSA</exclude>
                            <exclude>META-INF/*.EC</exclude>
                            <exclude>META-INF/SIG-*</exclude>
                            <exclude>META-INF/INDEX.LIST</exclude>
                            <exclude>META-INF/maven/**</exclude>
                            <exclude>**/module-info.class</exclude>
                          </excludes>
                        </filter>
                      </filters>
                    </configuration>
                  </plugin>
            """.formatted(SHADE_PLUGIN, "org.apache.maven.plugins.shade.resource");

    /** A servlet program needs no web.xml; the war plugin asks for one where it sees no servlet API. */
    private static final String WAR = """
                  <plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-war-plugin</artifactId>
                    <version>%s</version>
                    <configuration>
                      <failOnMissingWebXml>false</failOnMissingWebXml>
                    </configuration>
                  </plugin>
            """.formatted(WAR_PLUGIN);

    /** Warns of the files jk's fat jar merges and no transformer of the shade plugin's own does. */
    private static void warnUnmerged(JkBuild jkBuild, ImportReport.Builder report) {
        Set<String> groups = new HashSet<>();
        for (Scope s : List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)) {
            for (Dependency d : jkBuild.dependencies().of(s)) groups.add(d.group());
        }
        if (groups.stream().anyMatch(g -> g.startsWith("org.springframework"))) {
            report.warning("[java.application] assembly: META-INF/spring.factories not merged in Maven's fat jar");
        }
        if (groups.contains("org.apache.logging.log4j")) {
            report.warning("[java.application] assembly: Log4j's Log4j2Plugins.dat not merged in Maven's fat jar");
        }
    }

    private static void appendNativePlugin(StringBuilder sb, JkBuild jkBuild) {
        String main =
                jkBuild.nativeConfigOpt().map(JkBuild.NativeConfig::mainClass).orElseGet(jkBuild::mainClass);
        sb.append("      <plugin>\n");
        sb.append("        <groupId>org.graalvm.buildtools</groupId>\n");
        sb.append("        <artifactId>native-maven-plugin</artifactId>\n");
        sb.append("        <version>").append(NATIVE_PLUGIN).append("</version>\n");
        sb.append("        <extensions>true</extensions>\n");
        if (main != null && !main.isBlank()) {
            sb.append("        <configuration><mainClass>")
                    .append(PomXml.escape(main))
                    .append("</mainClass></configuration>\n");
        }
        sb.append("      </plugin>\n");
    }
}
