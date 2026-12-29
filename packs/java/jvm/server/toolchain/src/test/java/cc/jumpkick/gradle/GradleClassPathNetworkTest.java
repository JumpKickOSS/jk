// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What a real Gradle build does to its class paths beside declaring libraries, each written or named. */
@Tag("network")
class GradleClassPathNetworkTest {

    /** The import of the build whose files are {@code files}, path then text. */
    private static GradleBuildImport.Result imported(Path tmp, String... files) throws Exception {
        Path root = Files.createDirectories(tmp.resolve("p"));
        write(
                root,
                "gradle/wrapper/gradle-wrapper.properties",
                "distributionUrl=https\\://services.gradle.org/distributions/gradle-" + GradleResolver.DEFAULT_VERSION
                        + "-bin.zip\n");
        write(root, "settings.gradle", "rootProject.name = 'p'\n");
        for (int i = 0; i < files.length; i += 2) write(root, files[i], files[i + 1]);
        GradleBuildImport.Result r = GradleBuildImport.withModel(GradleModelQueryNetworkTest.query(tmp))
                .importBuild(root.resolve("settings.gradle"), ImportProgress.NONE);
        assertThat(r.report().hasErrors()).as(rows(r).toString()).isFalse();
        return r;
    }

    private static void write(Path root, String file, String text) throws Exception {
        Path at = root.resolve(file);
        Files.createDirectories(Objects.requireNonNull(at.getParent()));
        Files.writeString(at, text);
    }

    private static List<String> rows(GradleBuildImport.Result r) {
        return r.report().issues().stream().map(ImportReport.Issue::message).toList();
    }

    /** Each dependency of {@code scope} by its artifact (its handle is the catalog's to choose), a member by its name, with what it leaves out. */
    private static Map<String, List<String>> excluded(JkBuild build, Scope scope) {
        Map<String, List<String>> out = new LinkedHashMap<>();
        for (Dependency d : build.dependencies().of(scope))
            out.put(
                    d.isWorkspace()
                            ? d.library()
                            : d.module().substring(d.module().indexOf(':') + 1),
                    d.exclusions().stream().sorted().toList());
        return out;
    }

    /** A Boot application on Log4j2: with both loggers in the jar it does not start. */
    @Test
    void a_boot_application_leaves_out_the_logging_it_excludes(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, "build.gradle", """
                plugins {
                    id 'java'
                    id 'org.springframework.boot' version '3.5.8'
                    id 'io.spring.dependency-management' version '1.1.7'
                }
                repositories { mavenCentral() }
                configurations { all { exclude group: 'org.springframework.boot', module: 'spring-boot-starter-logging' } }
                dependencies {
                    implementation 'org.springframework.boot:spring-boot-starter-json'
                    implementation 'org.springframework.boot:spring-boot-starter-log4j2'
                }
                """);

        assertThat(excluded(r.root(), Scope.MAIN))
                .isEqualTo(Map.of(
                        "spring-boot-starter-json",
                        List.of("org.springframework.boot:spring-boot-starter-logging"),
                        "spring-boot-starter-log4j2",
                        List.of()));
        assertThat(rows(r)).isEmpty();
    }

    /** consistent-versions' shape: the root, no platform, has the versions, which no table of a manifest is. */
    @Test
    void a_version_the_root_project_gives_is_written(@TempDir Path tmp) throws Exception {
        write(
                tmp,
                "p/repo/org/ex/lib/2.0/lib-2.0.pom",
                "<project><modelVersion>4.0.0</modelVersion><groupId>org.ex</groupId><artifactId>lib</artifactId>"
                        + "<version>2.0</version></project>");
        write(tmp, "p/repo/org/ex/lib/2.0/lib-2.0.jar", "");
        GradleBuildImport.Result r = imported(
                tmp,
                "settings.gradle",
                "rootProject.name = 'p'\ninclude 'lib'\n",
                "build.gradle",
                """
                configurations { versions { canBeResolved = false; canBeConsumed = true; attributes {
                    attribute(Category.CATEGORY_ATTRIBUTE, objects.named(Category, Category.REGULAR_PLATFORM))
                    attribute(Usage.USAGE_ATTRIBUTE, objects.named(Usage, Usage.JAVA_RUNTIME)) } } }
                dependencies { constraints { versions 'org.ex:lib:2.0' } }
                """,
                "lib/build.gradle",
                """
                plugins { id 'java' }
                repositories { maven { url = uri('../repo') } }
                dependencies {
                    implementation platform(project(':'))
                    implementation 'org.ex:lib'
                }
                """);

        assertThat(Objects.requireNonNull(r.modules().get("lib")).dependencies().of(Scope.MAIN))
                .extracting(d -> d.module() + " " + d.version().raw())
                .containsExactly("org.ex:lib 2.0");
    }

    /** The versions are above and below the BOM's, of libraries declared and not; the import compares them with it. */
    @Test
    void the_versions_managed_beside_a_bom_are_read(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, "build.gradle", """
                plugins {
                    id 'java'
                    id 'org.springframework.boot' version '3.5.8'
                    id 'io.spring.dependency-management' version '1.1.7'
                }
                repositories { mavenCentral() }
                ext['log4j2.version'] = '2.25.2'
                dependencyManagement { dependencies {
                    dependency 'commons-codec:commons-codec:1.15'
                    dependency('org.apache.httpcomponents:httpclient:4.5.13') { exclude 'commons-logging:commons-logging' }
                } }
                dependencies {
                    implementation 'org.apache.logging.log4j:log4j-to-slf4j'
                    implementation 'org.apache.httpcomponents:httpclient'
                }
                """);

        assertThat(Objects.requireNonNull(r.managed().get("")).versions())
                .containsEntry("org.apache.logging.log4j:log4j-to-slf4j", "2.25.2")
                .containsEntry("org.apache.logging.log4j:log4j-api", "2.25.2")
                .containsEntry("commons-codec:commons-codec", "1.15");
        assertThat(r.root().dependencies().of(Scope.MANAGED))
                .as("the versions are written by the comparison with the BOM")
                .allMatch(Dependency::isPlatformManaged);
        assertThat(excluded(r.root(), Scope.MANAGED))
                .containsEntry("httpclient", List.of("commons-logging:commons-logging"));
    }

    @Test
    void the_versions_dependency_management_gives_without_a_bom_are_managed(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, "build.gradle", """
                plugins {
                    id 'java'
                    id 'io.spring.dependency-management' version '1.1.7'
                }
                repositories { mavenCentral() }
                dependencyManagement { dependencies { dependency 'commons-codec:commons-codec:1.15' } }
                dependencies { implementation 'org.apache.httpcomponents:httpclient:4.5.13' }
                """);

        assertThat(r.root().dependencies().of(Scope.MANAGED))
                .extracting(d -> d.module() + ":" + d.version().raw())
                .containsExactly("commons-codec:commons-codec:1.15");
        assertThat(rows(r)).anyMatch(m -> m.startsWith("dependencyManagement { } gives commons-codec:"));
    }

    @Test
    void what_a_configuration_excludes_is_left_out_where_a_dependency_brings_it(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, "build.gradle", """
                plugins { id 'java' }
                repositories { mavenCentral() }
                configurations {
                    all { exclude module: 'commons-logging' }
                    implementation { exclude group: 'org.slf4j' }
                    testImplementation { exclude group: 'org.hamcrest', module: 'hamcrest-core' }
                }
                dependencies {
                    implementation 'org.apache.httpcomponents:httpclient:4.5.13'
                    implementation 'com.google.code.gson:gson:2.11.0'
                    implementation 'org.slf4j:slf4j-api:2.0.9'
                    testImplementation 'junit:junit:4.13.2'
                    testImplementation 'org.slf4j:jcl-over-slf4j:2.0.9'
                }
                """);

        assertThat(excluded(r.root(), Scope.MAIN))
                .as("the pattern of the module alone, only where the library comes in, and slf4j-api not at all")
                .isEqualTo(Map.of("httpclient", List.of("*:commons-logging"), "gson", List.of()));
        assertThat(excluded(r.root(), Scope.TEST).values()).containsExactly(List.of("org.hamcrest:hamcrest-core"));
        assertThat(rows(r))
                .contains(
                        "org.slf4j:slf4j-api (implementation), which exclude org.slf4j:* leaves out of every class"
                                + " path: not imported",
                        "org.slf4j:jcl-over-slf4j (testImplementation), which exclude org.slf4j:* leaves out of every"
                                + " class path: not imported");
    }

    @Test
    void an_exclude_of_some_class_paths_alone_is_a_row_where_the_others_have_the_library(@TempDir Path tmp)
            throws Exception {
        GradleBuildImport.Result r = imported(tmp, "build.gradle", """
                plugins { id 'java' }
                repositories { mavenCentral() }
                configurations { testImplementation { exclude module: 'commons-codec' } }
                dependencies { implementation 'org.apache.httpcomponents:httpclient:4.5.13' }
                """);

        assertThat(excluded(r.root(), Scope.MAIN)).isEqualTo(Map.of("httpclient", List.of()));
        assertThat(rows(r))
                .containsExactly("exclude *:commons-codec on testCompileClasspath, testRuntimeClasspath, where"
                        + " org.apache.httpcomponents:httpclient brings it; exclude in jk.toml would leave it out of"
                        + " compileClasspath, runtimeClasspath too: not imported");
    }

    @Test
    void a_project_dependency_keeps_what_it_excludes(@TempDir Path tmp) throws Exception {
        String java = "plugins { id 'java-library' }\nrepositories { mavenCentral() }\n";
        GradleBuildImport.Result r = imported(
                tmp,
                "settings.gradle",
                "rootProject.name = 'p'\ninclude 'core', 'lib', 'app', 'thin'\n",
                "build.gradle",
                "allprojects { group = 'x'; version = '1' }\n",
                "core/build.gradle",
                java + "base { archivesName = 'the-core' }\n",
                "lib/build.gradle",
                java + "dependencies { api project(':core'); api 'org.apache.httpcomponents:httpclient:4.5.13' }\n",
                "app/build.gradle",
                java + """
                configurations.all { exclude module: 'commons-logging' }
                dependencies { implementation(project(':lib')) { exclude group: 'commons-codec'; exclude module: 'core' } }
                """,
                "thin/build.gradle",
                java + """
                dependencies {
                    implementation(project(':lib')) { transitive = false }
                    implementation 'com.google.inject:guice:7.0.0@jar'
                }
                """);

        assertThat(excluded(Objects.requireNonNull(r.modules().get("app")), Scope.MAIN))
                .isEqualTo(Map.of("lib", List.of("*:commons-logging", "*:core", "*:the-core", "commons-codec:*")));
        assertThat(excluded(Objects.requireNonNull(r.modules().get("thin")), Scope.MAIN))
                .isEqualTo(Map.of("lib", List.of("*:*"), "guice", List.of("*:*")));
    }

    @Test
    void a_version_held_below_what_a_library_needs_is_managed(@TempDir Path tmp) throws Exception {
        String on = "=compileClasspath,runtimeClasspath,testCompileClasspath,testRuntimeClasspath\n";
        GradleBuildImport.Result r = imported(
                tmp,
                "build.gradle",
                """
                plugins { id 'java' }
                repositories { mavenCentral() }
                dependencyLocking { lockAllConfigurations() }
                dependencies {
                    implementation 'org.slf4j:jcl-over-slf4j:2.0.9'
                    implementation('org.slf4j:slf4j-api') { version { strictly '1.7.36' } }
                    implementation 'org.apache.httpcomponents:httpclient:4.5.13'
                }
                """,
                "gradle.lockfile",
                "commons-codec:commons-codec:1.13" + on + "commons-logging:commons-logging:1.2" + on
                        + "org.apache.httpcomponents:httpclient:4.5.13" + on
                        + "org.apache.httpcomponents:httpcore:4.4.13" + on + "org.slf4j:jcl-over-slf4j:2.0.9" + on
                        + "org.slf4j:slf4j-api:1.7.36" + on + "empty=annotationProcessor,testAnnotationProcessor\n");

        assertThat(r.root().dependencies().of(Scope.MANAGED))
                .extracting(d -> d.module() + ":" + d.version().raw())
                .containsExactlyInAnyOrder("commons-codec:commons-codec:1.13", "org.slf4j:slf4j-api:1.7.36");
        assertThat(rows(r))
                .contains("Gradle holds org.slf4j:slf4j-api at 1.7.36, where a library asks for 2.0.9: written to"
                        + " [java.managed-dependencies]");
    }

    @Test
    void what_changes_a_class_path_and_has_no_key_is_named(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(
                tmp,
                "settings.gradle",
                "rootProject.name = 'p'\ninclude 'lib', 'app'\n",
                "build.gradle",
                "allprojects { group = 'x'; version = '1' }\n",
                "lib/build.gradle",
                "plugins { id 'java-library' }\nconfigurations { extras { canBeConsumed = true } }\n",
                "app/build.gradle",
                """
                plugins { id 'java' }
                repositories { mavenCentral() }
                configurations {
                    ownTool
                    implementation.withDependencies { it.add(project.dependencies.create('commons-io:commons-io:2.11.0')) }
                    all { resolutionStrategy {
                        dependencySubstitution { substitute project(':lib') using module('commons-lang:commons-lang:2.6') }
                        capabilitiesResolution.withCapability('x:logging') { select('org.slf4j:jcl-over-slf4j:2.0.9') }
                    } }
                }
                dependencies {
                    components {
                        for (m in ['org.slf4j:jcl-over-slf4j', 'commons-logging:commons-logging']) {
                            withModule(m) { allVariants { withCapabilities { addCapability('x', 'logging', '1') } } }
                        }
                    }
                    implementation project(':lib')
                    testImplementation project(path: ':lib', configuration: 'extras')
                    implementation 'org.slf4j:jcl-over-slf4j:2.0.9'
                    implementation('org.apache.httpcomponents:httpclient:4.5.13') {
                        attributes { attribute(Attribute.of('x.kind', String), 'thin') }
                    }
                    ownTool('commons-io:commons-io:2.11.0') { attributes { attribute(Attribute.of('x.tool', String), 'y') } }
                    testImplementation platform('org.apache.logging.log4j:log4j-bom:2.24.3')
                    testImplementation platform('org.springframework.boot:spring-boot-dependencies:3.5.8')
                }
                """);

        assertThat(excluded(Objects.requireNonNull(r.modules().get("app")), Scope.MAIN))
                .as("what withDependencies { } adds is there once the configuration is resolved")
                .containsKey("commons-io");
        assertThat(rows(r)).as("a tool's own configuration is on no class path").noneMatch(m -> m.contains("x.tool"));
        assertThat(rows(r))
                .anyMatch(m -> m.contains("Gradle puts commons-lang:commons-lang 2.6 in the place of project :lib"
                        + " (a substitution rule)"))
                .anyMatch(m -> m.contains("in the place of commons-logging:commons-logging (one capability"))
                .anyMatch(m -> m.contains("what components { } changes in the libraries' own metadata"))
                .anyMatch(m -> m.contains("the configuration extras asked of :lib"))
                .anyMatch(m -> m.contains("the attribute x.kind asked of org.apache.httpcomponents:httpclient"))
                .anyMatch(m -> m.contains("that only the tests take the platform")
                        && m.contains("commons-codec:commons-codec 1.18.0 for 1.11"));
    }

    @Test
    void the_programs_jvm_arguments_are_the_applications(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, "build.gradle", """
                plugins { id 'application' }
                application {
                    mainClass = 'a.A'
                    applicationDefaultJvmArgs = ['-Xmx77m', "-Dhere=$projectDir/data"]
                }
                run { jvmArgs '-Ddev=1'; systemProperty 'k', 'v' }
                """);

        assertThat(Objects.requireNonNull(r.root().application()).jvmArgs()).containsExactly("-Xmx77m", "-Dhere=data");
        assertThat(rows(r))
                .containsExactlyInAnyOrder(
                        "applicationDefaultJvmArgs -Dhere=data: written from the module's directory; start the program"
                                + " there, for its paths are read from where jk run is called",
                        "task run's jvmArgs -Ddev=1: not imported",
                        "task run's system properties k: not imported");
    }

    /** No JDK is fetched to read one: 22 is not on the machine, and the request says it. */
    @Test
    void the_jdks_of_the_tests_are_read_from_a_convention_plugin_and_a_launcher(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(
                tmp,
                "settings.gradle",
                "rootProject.name = 'p'\ninclude 'lib', 'app', 'plain'\n",
                "buildSrc/build.gradle",
                "plugins { id 'groovy-gradle-plugin' }\n",
                "buildSrc/src/main/groovy/house.gradle",
                """
                plugins { id 'java' }
                java { toolchain { languageVersion = JavaLanguageVersion.of(21); vendor = JvmVendorSpec.AMAZON } }
                tasks.withType(JavaCompile).configureEach { options.release = 8 }
                """,
                "lib/build.gradle",
                "plugins { id 'house' }\n",
                "lib/src/test/java/A.java",
                "class A {}\n",
                "app/build.gradle",
                """
                plugins { id 'java' }
                java { sourceCompatibility = 17; targetCompatibility = 17 }
                test { javaLauncher = javaToolchains.launcherFor { languageVersion = JavaLanguageVersion.of(22) } }
                """,
                "app/src/test/java/A.java",
                "class A {}\n",
                "plain/build.gradle",
                "plugins { id 'java' }\njava { sourceCompatibility = 17; targetCompatibility = 17 }\n",
                "plain/src/test/java/A.java",
                "class A {}\n");

        assertThat(r.root().project().jdk()).isEqualTo("corretto-21");
        assertThat(Objects.requireNonNull(r.modules().get("app")).build().testJdk())
                .isEqualTo("22");
        assertThat(rows(r)).noneMatch(m -> m.contains("could not read"));
    }
}
