// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ExportProcessors.Found;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.DomXml;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Layout;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.w3c.dom.Document;

class PomExporterTest {

    private static JkBuild parse(String toml) {
        return JkBuildParser.parse(toml);
    }

    @Test
    void a_fat_jar_merges_service_files_and_leaves_signatures_out() throws Exception {
        PomExporter.Result r = PomExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.application]
                main = "a.Main"
                assembly = true

                [java.dependencies]
                log4j-core = { group = "org.apache.logging.log4j", name = "log4j-core", version = "2.25.0" }
                """));

        assertThat(DomXml.parse(r.xml())).isNotNull();
        assertThat(r.xml())
                .contains("<transformer implementation=\"org.apache.maven.plugins.shade.resource."
                        + "ServicesResourceTransformer\"/>")
                .contains("<exclude>META-INF/*.RSA</exclude>")
                .contains("<shadedClassifierName>all</shadedClassifierName>");
        assertThat(r.report().issues())
                .extracting(ImportReport.Issue::message)
                .contains("[java.application] assembly: Log4j's Log4j2Plugins.dat not merged in Maven's fat jar");
    }

    /** Maven's war plugin leaves a war's own optional jars out, as jk does, and asks for a web.xml. */
    @Test
    void a_war_keeps_what_is_optional_and_needs_no_web_xml() {
        String toml = """
                name  = "web"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                a = { group = "com.x", name = "a", version = "1.0", optional = true }
                """;

        assertThat(PomExporter.export(parse(toml)).xml())
                .contains("<optional>true</optional>")
                .doesNotContain("failOnMissingWebXml");
        assertThat(PomExporter.export(parse(toml + "\n[java.war]\n")).xml())
                .contains("<failOnMissingWebXml>false</failOnMissingWebXml>")
                .contains("<optional>true</optional>");
    }

    @Test
    void tests_kind_exports_maven_test_jar() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.test-dependencies]
                helpers = { group = "com.acme", name = "helpers", version = "1.2.3", kind = "tests" }
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml)
                .contains("<artifactId>helpers</artifactId>")
                .contains("<type>test-jar</type>")
                .contains("<classifier>tests</classifier>")
                .contains("<scope>test</scope>");
    }

    /** Without a compiler for them the sources are skipped, and the build is green with no tests. */
    @Test
    void groovy_and_scala_sources_have_their_compilers() {
        String groovy = PomExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 17
                jdk = { version = "25" }
                groovy = "6.0.2"

                [java.javac]
                args = ["-parameters"]
                """)).xml();
        assertThat(groovy)
                .contains("<artifactId>gmavenplus-plugin</artifactId>")
                .contains("<goal>compileTests</goal>")
                .contains("<targetBytecode>17</targetBytecode>")
                .contains("<parameters>true</parameters>");

        String scala = PomExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                scala = "3.10.1"
                """)).xml();
        assertThat(scala)
                .contains("<artifactId>scala-maven-plugin</artifactId>")
                .contains("<scalaVersion>3.10.1</scalaVersion>")
                .contains("<goal>testCompile</goal>");
    }

    @Test
    void a_release_of_java_8_is_written_as_8() {
        String xml = PomExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 8
                """)).xml();
        assertThat(xml).contains("<release>8</release>").contains("<maven.compiler.release>8</maven.compiler.release>");
    }

    /** javac refuses to open a package of the JDK beside --release. */
    @Test
    void options_that_open_the_jdk_are_compiled_by_source_and_target() {
        String built = PomExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 11
                jdk = { version = "25" }

                [java.javac]
                args = ["--add-exports", "java.base/sun.reflect.annotation=ALL-UNNAMED"]
                """)).xml();
        assertThat(built)
                .contains("<source>11</source>")
                .contains("<target>11</target>")
                .contains("<maven.compiler.source>11</maven.compiler.source>")
                .doesNotContain("release>");
    }

    @Test
    void managed_dependencies_export_as_plain_dependency_management_entries() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.managed-dependencies]
                commons-io = "commons-io:commons-io:2.16.1"
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml)
                .contains("<dependencyManagement>")
                .contains("<artifactId>commons-io</artifactId>")
                .contains("<version>2.16.1</version>")
                .doesNotContain("<scope>import</scope>");
        assertThat(xml.substring(xml.indexOf("</dependencyManagement>")))
                .as("a managed entry is a constraint, not a dependency")
                .doesNotContain("commons-io");
    }

    @Test
    void a_managed_entry_that_only_excludes_exports_without_a_version() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.managed-dependencies]
                commons-io = { group = "commons-io", exclude = ["org.example:noise"] }
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml).containsSubsequence("<dependencyManagement>", "<exclusion>", "<groupId>org.example</groupId>");
        assertThat(xml.substring(xml.indexOf("<dependencyManagement>"), xml.indexOf("</dependencyManagement>")))
                .doesNotContain("<version>");
    }

    @Test
    void fixtures_are_not_a_published_artifact() {
        JkBuild producer = parse("""
                name  = "helpers"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.test]
                fixtures = true
                """);
        String producerXml = PomExporter.export(producer).xml();
        assertThat(producerXml)
                .doesNotContain("test-fixtures")
                .doesNotContain("testFixtures")
                .doesNotContain("<classifier>fixtures</classifier>");

        JkBuild consumer = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.test-dependencies]
                helpers = { group = "com.acme", name = "helpers", version = "1.2.3" }
                """);
        String consumerXml = PomExporter.export(consumer).xml();
        assertThat(consumerXml)
                .contains("<artifactId>helpers</artifactId>")
                .doesNotContain("<type>test-jar</type>")
                .doesNotContain("<classifier>tests</classifier>")
                .doesNotContain("<classifier>fixtures</classifier>");
    }

    @Test
    void coords_release_and_dependency() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.2.3"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "33.0.0-jre" }
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml).contains("<groupId>com.example</groupId>");
        assertThat(xml).contains("<artifactId>app</artifactId>");
        assertThat(xml).contains("<version>1.2.3</version>");
        assertThat(xml).contains("<maven.compiler.release>25</maven.compiler.release>");
        assertThat(xml).contains("<artifactId>guava</artifactId>");
    }

    @Test
    void older_language_levels_17_and_21_still_export() {
        // Compat: defaults are newest stable, but java=17 / java=21 remain valid floors.
        for (int release : new int[] {17, 21}) {
            JkBuild b = parse("""
                    name  = "app"
                    version = "1.0.0"

                    [java]
                    group = "com.example"
                    version = %d
                    """.formatted(release));
            assertThat(PomExporter.export(b).xml())
                    .contains("<maven.compiler.release>" + release + "</maven.compiler.release>");
        }
    }

    @Test
    void locked_version_wins_over_selector() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "^33.0.0-jre" }
                """);

        String xml = PomExporter.export(b, Map.of("com.google.guava:guava", "33.4.0-jre"))
                .xml();

        assertThat(xml).contains("<version>33.4.0-jre</version>");
        assertThat(xml).doesNotContain("33.0.0-jre");
    }

    @Test
    void locked_version_matches_full_package_keys_for_plain_and_tests_kind() {
        // The engine's lock map keys on the full package id (g:a:type:classifier) — the
        // exporter must hit it for the plain jar AND the tests-kind test-jar edge.
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "^33.0.0-jre" }

                [java.test-dependencies]
                helpers = { group = "com.acme", name = "helpers", version = "^1.0.0", kind = "tests" }
                """);

        PomExporter.Result result = PomExporter.export(
                b,
                Map.of(
                        "com.google.guava:guava:jar:", "33.4.0-jre",
                        "com.acme:helpers:jar:tests", "1.2.3"));

        assertThat(result.xml()).contains("<version>33.4.0-jre</version>");
        assertThat(result.xml()).contains("<version>1.2.3</version>");
        assertThat(result.xml()).doesNotContain("33.0.0-jre");
        // The collapsed-selector fallback warning fires only when genuinely unlocked.
        assertThat(result.report().issues()).noneMatch(i -> i.message().contains("caret"));
    }

    @Test
    void jdk_emits_toolchains_plugin_and_main_emits_jar_plugin() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk  = { version = "25" }
                version = 25

                [java.application]
                main = "com.example.Main"
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml).contains("<artifactId>toolchains-maven-plugin</artifactId>");
        assertThat(xml).contains("<artifactId>maven-jar-plugin</artifactId>");
        assertThat(xml).contains("<mainClass>com.example.Main</mainClass>");
    }

    @Test
    void kotlin_shadow_and_native_emit_plugins() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                kotlin = "2.5.0"

                [java.application]
                main       = "com.example.Main"
                assembly = true

                [java.native]
                enabled = "always"
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml).contains("<artifactId>kotlin-maven-plugin</artifactId>");
        assertThat(xml).contains("<artifactId>maven-shade-plugin</artifactId>");
        assertThat(xml).contains("<artifactId>native-maven-plugin</artifactId>");
    }

    @Test
    void kotlinc_s_arguments_are_the_plugin_s() {
        String xml = PomExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                kotlin = "2.5.0"

                [java.kotlinc]
                args = ["-opt-in=a.B", "-Werror"]
                """)).xml();
        assertThat(xml.replaceAll(">\\s+<", "><")).contains("<args><arg>-opt-in=a.B</arg><arg>-Werror</arg></args>");
    }

    /**
     * Regression: plugin executions must use Maven's OWN element vocabulary —
     * {@code <phase>}/{@code <goals>}/{@code <goal>}. A domain-vocabulary rename once rewrote
     * these literals to {@code <step>}/{@code <pipelines>}, producing poms Maven rejects with
     * "Unrecognised tag".
     */
    @Test
    void executions_use_maven_element_vocabulary_and_parse_as_xml() throws Exception {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                version = 25
                kotlin = "2.5.0"

                [java.application]
                main       = "com.example.Main"
                assembly = true
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml)
                .contains("<phase>process-sources</phase>", "<goals><goal>compile</goal></goals>")
                .contains("<goals><goal>toolchain</goal></goals>")
                .contains("<phase>package</phase>", "<goals><goal>shade</goal></goals>")
                .doesNotContain("<step>", "<pipelines>", "<pipeline>");

        // The whole document must be well-formed XML (what mvn's parser sees first).
        Document doc = DomXml.parse(xml);
        assertThat(doc.getElementsByTagName("goals").getLength()).isGreaterThanOrEqualTo(3);
        assertThat(doc.getElementsByTagName("step").getLength()).isZero();
    }

    @Test
    void processor_scope_becomes_annotation_processor_path() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.processor-dependencies]
                mapstruct-ap = { group = "org.mapstruct", name = "mapstruct-processor", version = "1.6.3" }
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml).contains("<annotationProcessorPaths>");
        assertThat(xml).contains("<annotationProcessorPathsUseDepMgmt>true</annotationProcessorPathsUseDepMgmt>");
        assertThat(xml).contains("<artifactId>mapstruct-processor</artifactId>");
    }

    @Test
    void test_processors_become_a_testCompile_execution_beside_the_shared_paths() throws Exception {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.processor-dependencies]
                lombok = { group = "org.projectlombok", name = "lombok", version = "1.18.42" }

                [java.test-processor-dependencies]
                mapstruct-ap = { group = "org.mapstruct", name = "mapstruct-processor", version = "1.6.3" }
                """);

        String xml = PomExporter.export(b).xml();
        Document doc = DomXml.parse(xml);
        assertThat(doc.getElementsByTagName("execution").getLength()).isEqualTo(1);

        int plugin = xml.indexOf("<configuration>");
        int execution = xml.indexOf("<execution>");
        assertThat(xml.substring(plugin, execution))
                .as("the plugin's own paths: the shared table alone")
                .contains("<artifactId>lombok</artifactId>")
                .doesNotContain("mapstruct-processor");
        assertThat(xml.substring(execution))
                .as("the testCompile execution replaces the list with the shared table plus its own")
                .contains("<goal>testCompile</goal>")
                .contains("<annotationProcessorPaths combine.self=\"override\">")
                .contains("<artifactId>lombok</artifactId>")
                .contains("<artifactId>mapstruct-processor</artifactId>");
    }

    @Test
    void a_non_inheriting_test_table_is_the_testCompile_executions_whole_list() {
        String head = """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.processor-dependencies]
                lombok = { group = "org.projectlombok", name = "lombok", version = "1.18.42" }

                [java.test-processor-dependencies]
                inherit = false
                """;
        String own = PomExporter.export(
                        parse(
                                head
                                        + "mapstruct-ap = { group = \"org.mapstruct\", name = \"mapstruct-processor\", version = \"1.6.3\" }\n"))
                .xml();
        assertThat(own.substring(own.indexOf("<execution>")))
                .contains("<artifactId>mapstruct-processor</artifactId>")
                .doesNotContain("lombok");

        String none = PomExporter.export(parse(head)).xml();
        assertThat(none.substring(none.indexOf("<execution>")))
                .as("no test processors: an empty list, so testCompile discovers as compile-test does")
                .contains("<annotationProcessorPaths combine.self=\"override\">\n")
                .doesNotContain("<path>");
    }

    @Test
    void exclusions_are_written_on_dependencies_and_managed_entries() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                kafka = { group = "org.apache.kafka", name = "kafka-clients", version = "4.1.0", exclude = ["org.slf4j:slf4j-api", "com.github.luben:*"] }

                [java.managed-dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "33.5.0-jre", exclude = ["*:listenablefuture"] }
                """);

        String xml = PomExporter.export(b).xml();

        String managed = xml.substring(xml.indexOf("<dependencyManagement>"), xml.indexOf("</dependencyManagement>"));
        assertThat(managed)
                .contains("<artifactId>guava</artifactId>")
                .contains(
                        "<exclusion>\n            <groupId>*</groupId>\n            <artifactId>listenablefuture</artifactId>");
        String deps = xml.substring(xml.indexOf("<dependencies>", xml.indexOf("</dependencyManagement>")));
        assertThat(deps)
                .contains("<artifactId>kafka-clients</artifactId>")
                .contains("<exclusions>")
                .contains("<groupId>org.slf4j</groupId>\n          <artifactId>slf4j-api</artifactId>")
                .contains("<groupId>com.github.luben</groupId>\n          <artifactId>*</artifactId>");
    }

    @Test
    void workspace_root_is_pom_packaging_with_modules() {
        JkBuild root = parse("""
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["mod-a", "mod-b"]
                """);

        String xml = PomExporter.export(root).xml();

        assertThat(xml).contains("<packaging>pom</packaging>");
        assertThat(xml).contains("<module>mod-a</module>");
        assertThat(xml).contains("<module>mod-b</module>");
    }

    @Test
    void export_dependencies_are_compile_scope_dependencies() {
        JkBuild b = parse("""
                name  = "lib"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.export-dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "33.5.0-jre" }
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml)
                .contains("  <dependencies>\n    <dependency>\n      <groupId>com.google.guava</groupId>\n"
                        + "      <artifactId>guava</artifactId>\n      <version>33.5.0-jre</version>\n"
                        + "    </dependency>\n  </dependencies>\n");
    }

    @Test
    void the_compiler_plugin_carries_a_version() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.processor-dependencies]
                lombok = { group = "org.projectlombok", name = "lombok", version = "1.18.42" }
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml)
                .containsPattern("<artifactId>maven-compiler-plugin</artifactId>\n"
                        + " *<version>3\\.\\d+\\.\\d+</version>\n *<configuration>\n *<release>25</release>");
    }

    @Test
    void a_module_without_processors_pins_the_compiler_plugin_that_reads_release() {
        // A Maven older than 3.9 binds a compiler plugin that predates <release>, so the property
        // alone would leave --release unset there.
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml)
                .containsPattern("<artifactId>maven-compiler-plugin</artifactId>\n"
                        + " *<version>3\\.\\d+\\.\\d+</version>\n *<configuration>\n *<release>21</release>\n"
                        + " *</configuration>\n *</plugin>")
                .doesNotContain("annotationProcessorPaths");
    }

    @Test
    void a_workspace_root_compiles_nothing_and_pins_no_compiler_plugin() {
        JkBuild root = parse("""
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["mod-a"]
                """);

        assertThat(PomExporter.export(root).xml()).doesNotContain("maven-compiler-plugin");
    }

    @Test
    void git_dependency_warns() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                acme = { git = "https://example.com/acme.git", tag = "v1.0" }
                """);

        PomExporter.Result r = PomExporter.export(b);

        assertThat(r.report().issues()).anyMatch(i -> i.message().toLowerCase().contains("git"));
    }

    @Test
    void a_workspace_sibling_is_written_at_the_project_version() {
        JkBuild root = parse("""
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["core", "util", "app"]

                [workspace.java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "33.5.0-jre" }
                """);
        JkBuild core = parse("""
                name  = "core"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                """);
        JkBuild util = parse("""
                name  = "util"
                version = "2.0.0"

                [java]
                group = "com.example"
                version = 25
                """);
        JkBuild app = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                core = { workspace = true }
                util = { workspace = true }
                guava = { workspace = true }
                """);

        String xml = PomExporter.export(root, app, List.of(core, util, app), Layout.TRADITIONAL, Map.of())
                .xml();

        assertThat(xml)
                .contains("      <groupId>com.example</groupId>\n      <artifactId>core</artifactId>\n"
                        + "      <version>${project.version}</version>\n");
        assertThat(xml)
                .contains("      <groupId>com.example</groupId>\n      <artifactId>util</artifactId>\n"
                        + "      <version>2.0.0</version>\n");
        assertThat(xml)
                .contains("      <groupId>com.google.guava</groupId>\n      <artifactId>guava</artifactId>\n"
                        + "      <version>33.5.0-jre</version>\n");
        assertThat(xml).doesNotContain("workspace");
    }

    @Test
    void a_war_module_is_war_packaging_and_dev_dependencies_are_dropped() {
        JkBuild b = parse("""
                name  = "web"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.war]

                [java.test-dev-dependencies]
                devtools = { group = "org.springframework.boot", name = "spring-boot-devtools", version = "4.0.0" }
                """);

        PomExporter.Result r = PomExporter.export(b);

        assertThat(r.xml()).contains("<packaging>war</packaging>").doesNotContain("devtools");
        assertThat(r.report().issues()).anyMatch(i -> i.message().equals("[java.test-dev-dependencies] dropped"));
    }

    /** Kotlin first, over both languages' sources, at the module's level; the tests jk runs, by Surefire. */
    @Test
    void kotlin_reads_its_sources_and_surefire_runs_what_jk_test_runs() throws Exception {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                kotlin = "2.5.0"

                [java.javac]
                args = ["-parameters"]

                [java.test]
                exclude-classes = ["*PerfTest", "com.example.slow.*"]
                jvm-args = ["-Xmx256m"]
                system-properties = { mode = "test" }

                [test]
                env = [{ TZ = "UTC" }]
                """);

        String xml = PomExporter.export(b).xml();

        assertThat(xml)
                .contains(
                        "<sourceDir>src/main/kotlin</sourceDir>\n                <sourceDir>src/main/java</sourceDir>")
                .contains("<sourceDir>src/test/kotlin</sourceDir>")
                .contains("<phase>process-sources</phase>")
                .contains("<jvmTarget>21</jvmTarget>")
                .contains("<arg>-parameters</arg>")
                .contains("<include>**/*.class</include>")
                .contains("<exclude>**/*$*</exclude>")
                .contains("<exclude>**/*PerfTest.class</exclude>")
                .contains("<exclude>com/example/slow/**/*.class</exclude>")
                .contains("<excludedGroups>integration</excludedGroups>")
                .contains("<argLine>-Xmx256m</argLine>")
                .contains("<mode>test</mode>")
                .contains("<TZ>UTC</TZ>");
    }

    @Test
    void what_maven_is_not_told_is_a_warning_naming_it() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.nullness]

                [java.build]
                extra-src = ["gen"]

                [image]
                registry = "r.example"
                """);

        assertThat(PomExporter.export(b).report().issues())
                .extracting(i -> i.message())
                .contains(
                        "[java.nullness]: its checks are dropped", "[java.build] extra-src dropped", "[image] dropped");
    }

    private static final String APP = """
            name  = "app"
            version = "1.0.0"

            [java]
            group = "com.example"
            version = 21
            """;
    private static final Found ON_BOTH = new Found(true, true, false, Set.of(), "2.3.16");
    private static final String FULL = "<maven.compiler.proc>full</maven.compiler.proc>";

    private static String pom(String manifest, Found found) {
        return PomExporter.export(parse(manifest), Layout.TRADITIONAL, Map.of(), found)
                .xml();
    }

    /** From JDK 23 on javac asks to be told; the JDK that runs Maven is known only when the POM names one. */
    @Test
    void a_compile_that_declares_no_processor_runs_those_of_its_class_path_on_every_jdk() throws Exception {
        String profile = "<activation><jdk>[23,)</jdk></activation>";
        assertThat(pom(APP, ON_BOTH)).contains(profile, FULL);
        DomXml.parse(pom(APP, ON_BOTH));
        assertThat(pom(APP + "jdk = { version = \"21\" }\n", ON_BOTH)).doesNotContain("<profile>", FULL);
        assertThat(pom(APP + "jdk = { version = \"25\" }\n", ON_BOTH))
                .contains(FULL)
                .doesNotContain("<profile>");
        assertThat(pom(APP, Found.NOTHING)).doesNotContain("<profile>", FULL);

        String declared = APP + "[java.processor-dependencies]\nlombok = \"1.18.48\"\n";
        assertThat(pom(declared, ON_BOTH)).doesNotContain(FULL);
        assertThat(pom(declared + "[java.test-processor-dependencies]\ninherit = false\n", ON_BOTH))
                .contains(FULL);
        String off = APP + "[java.javac]\nargs = [\"-proc:none\"]\n";
        assertThat(pom(off, ON_BOTH)).contains("<proc>none</proc>").doesNotContain(FULL, "-proc:none", "<execution>");
    }

    @Test
    void the_tests_own_compiler_arguments_reach_their_compile_alone() throws Exception {
        String xml = pom(APP + """
                [java.javac]
                args = ["-parameters"]

                [java.javac.test]
                args = ["-proc:none", "-Xlint:all"]
                release = 25
                """, ON_BOTH);
        DomXml.parse(xml);
        int execution = xml.indexOf("<id>default-testCompile</id>");
        assertThat(xml.substring(0, execution))
                .contains("<arg>-parameters</arg>")
                .doesNotContain("<proc>");
        assertThat(xml.substring(execution))
                .contains(
                        "<compilerArgs combine.self=\"override\">",
                        "<arg>-Xlint:all</arg>",
                        "<proc>none</proc>",
                        "<testRelease>25</testRelease>",
                        FULL);

        String main = pom(APP + "[java.javac]\nargs = [\"-proc:none\"]\n[java.javac.test]\nargs = []\n", ON_BOTH);
        assertThat(main).contains("<id>default-compile</id>", FULL).doesNotContain("<id>default-testCompile</id>");
        assertThat(main.substring(0, main.indexOf("<execution>"))).doesNotContain("<proc>");
    }

    /** Its registration is among its classes, where javac would look for the class it is about to compile. */
    @Test
    void a_module_that_registers_a_processor_does_not_look_for_it_in_its_own_compile() {
        String alone = pom(APP, new Found(false, true, true, Set.of(), ""));
        assertThat(alone).contains("<id>default-compile</id>", "<proc>none</proc>", FULL);

        String beside = pom(
                APP + "[java.dependencies]\nauto = \"com.google.auto.service:auto-service:1.1.1\"\n",
                new Found(true, true, true, Set.of(), ""));
        int tests = beside.indexOf("<id>default-testCompile</id>");
        assertThat(beside.substring(beside.indexOf("<annotationProcessorPaths>"), tests))
                .contains("<artifactId>auto-service</artifactId>");
        assertThat(beside.substring(tests)).doesNotContain("auto-service").contains(FULL);
    }

    @Test
    void a_processor_path_keeps_the_classifier_and_the_exclusions() {
        assertThat(pom(APP + """
                [java.processor-dependencies]
                jpa = { group = "com.querydsl", name = "querydsl-apt", version = "5.1.0", classifier = "jakarta", exclude = ["a:b"] }
                """, ON_BOTH))
                .contains("<version>5.1.0</version>\n              <classifier>jakarta</classifier>\n"
                        + "              <exclusions>\n");
    }

    /** Of two entries for one library Maven reads the last, so a test one would take it from the main compile. */
    @Test
    void a_library_of_two_scopes_is_written_once_at_the_scope_that_covers_both() {
        String pom = pom(APP + """
                [java.provided-dependencies]
                auto = "com.example:auto:1.0"
                both = "com.example:both:1.0"

                [java.runtime-dependencies]
                both = "com.example:both:1.0"

                [java.test-dependencies]
                auto = "com.example:auto:1.0"
                """, ON_BOTH);
        assertThat(pom)
                .containsOnlyOnce("<artifactId>auto</artifactId>")
                .containsOnlyOnce("<artifactId>both</artifactId>");
        assertThat(pom)
                .contains("<artifactId>auto</artifactId>\n      <version>1.0</version>\n      <scope>provided</scope>");
        assertThat(pom).contains("<artifactId>both</artifactId>\n      <version>1.0</version>\n    </dependency>");
    }

    @Test
    void a_ksp_processor_is_said_to_be_left_out() {
        Found found = new Found(true, true, false, Set.of("com.squareup.moshi:moshi-kotlin-codegen"), "2.3.16");
        String moshi = "[java.processor-dependencies]\nmoshi = \"com.squareup.moshi:moshi-kotlin-codegen:1.15.2\"\n";
        assertThat(PomExporter.export(parse(APP + "kotlin = \"2.4.20\"\n" + moshi), Layout.TRADITIONAL, Map.of(), found)
                        .report()
                        .issues())
                .extracting(ImportReport.Issue::message)
                .containsExactly("com.squareup.moshi:moshi-kotlin-codegen: KSP runs it, which has no Maven plugin;"
                        + " what it generates dropped");
    }
}
