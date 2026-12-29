// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static cc.jumpkick.mvn.TestImporters.importXml;
import static cc.jumpkick.mvn.TestImporters.messages;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A POM that names no processor path has Maven's javac run every processor on the class path, and one
 * that switches the search off, or runs on a JDK whose javac does not search, has none run. One
 * processor written to the table would end jk's own search for the others.
 */
class PomProcessorSearchImportTest {

    private static final String DEPENDENCIES = """
            <dependencies>
              <dependency><groupId>org.projectlombok</groupId><artifactId>lombok</artifactId>
                <version>1.18.42</version><scope>provided</scope></dependency>
              <dependency><groupId>com.google.auto.service</groupId><artifactId>auto-service</artifactId>
                <version>1.1.1</version><scope>provided</scope></dependency>
              <dependency><groupId>com.ex</groupId><artifactId>brings-one-of-its-own</artifactId>
                <version>1</version></dependency>
            </dependencies>
            """;

    private static PomImporter.Result read(Path tmp, int release, String properties, String compiler) throws Exception {
        Path sources = Files.createDirectories(tmp.resolve("project/src/main/java"));
        Files.writeString(sources.resolve("A.java"), "class A {}\n");
        return importXml(tmp, """
                <project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>p</artifactId><version>1</version>
                <properties><maven.compiler.release>%d</maven.compiler.release>%s</properties>
                %s
                <build><plugins><plugin><groupId>org.apache.maven.plugins</groupId>
                  <artifactId>maven-compiler-plugin</artifactId><version>3.14.0</version>%s</plugin></plugins></build>
                </project>
                """.formatted(release, properties, DEPENDENCIES, compiler));
    }

    private static List<String> args(PomImporter.Result result, boolean tests) {
        JkBuild build = result.jkBuild();
        return tests
                ? build.build().javac().forTests().args()
                : build.build().javac().args();
    }

    @Test
    void no_processor_of_the_class_path_is_named_so_all_of_them_are_searched_for(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = read(tmp, 17, "", "");
        assertThat(result.jkBuild().dependencies().of(Scope.PROCESSOR)).isEmpty();
        assertThat(args(result, false)).isEmpty();
        assertThat(messages(result)).noneMatch(m -> m.contains("processor"));
    }

    @Test
    void a_build_on_a_jdk_that_does_not_search_runs_none(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = read(tmp, 25, "", "");
        assertThat(args(result, false)).containsExactly("-proc:none");
        assertThat(args(result, true)).containsExactly("-proc:none");
        assertThat(messages(result))
                .anyMatch(m -> m.startsWith("the POM names no annotation processor and is built on JDK 25")
                        && m.contains("-proc:none"));
    }

    @Test
    void a_build_on_such_a_jdk_that_asks_for_the_search_has_it(@TempDir Path tmp) throws Exception {
        assertThat(args(
                        read(tmp.resolve("property"), 25, "<maven.compiler.proc>full</maven.compiler.proc>", ""),
                        false))
                .containsExactly("-proc:full");
        assertThat(args(
                        read(tmp.resolve("element"), 25, "", "<configuration><proc>full</proc></configuration>"),
                        false))
                .containsExactly("-proc:full");
    }

    @Test
    void processors_named_by_class_are_the_only_ones(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = read(tmp, 25, "", """
                <configuration><annotationProcessors>
                  <annotationProcessor>lombok.launch.AnnotationProcessorHider$AnnotationProcessor</annotationProcessor>
                  <annotationProcessor>com.ex.Own</annotationProcessor>
                </annotationProcessors></configuration>""");
        assertThat(args(result, false))
                .containsExactly("-processor", "lombok.launch.AnnotationProcessorHider$AnnotationProcessor,com.ex.Own");
        assertThat(args(result, true)).isEqualTo(args(result, false));
    }

    @Test
    void a_profile_that_is_on_gives_its_processor_path(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = importXml(tmp, """
                <project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>p</artifactId><version>1</version>
                <profiles><profile><id>on</id><activation><activeByDefault>true</activeByDefault></activation>
                <build><plugins><plugin><groupId>org.apache.maven.plugins</groupId>
                  <artifactId>maven-compiler-plugin</artifactId><version>3.14.0</version><configuration>
                  <annotationProcessorPaths><path><groupId>com.ex</groupId><artifactId>own</artifactId><version>1</version></path>
                  </annotationProcessorPaths></configuration></plugin></plugins></build></profile></profiles>
                </project>
                """);
        assertThat(result.jkBuild().dependencies().of(Scope.PROCESSOR))
                .extracting(Dependency::module)
                .containsExactly("com.ex:own");
    }

    @Test
    void what_kapt_runs_is_written_and_said(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = importXml(tmp, """
                <project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>p</artifactId><version>1</version>
                <build><plugins><plugin><groupId>org.jetbrains.kotlin</groupId>
                  <artifactId>kotlin-maven-plugin</artifactId><version>2.4.21</version><executions><execution>
                  <id>kapt</id><goals><goal>kapt</goal></goals><configuration><annotationProcessorPaths>
                    <annotationProcessorPath><groupId>org.mapstruct</groupId><artifactId>mapstruct-processor</artifactId>
                    <version>1.6.3</version></annotationProcessorPath></annotationProcessorPaths></configuration>
                </execution></executions></plugin></plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().dependencies().of(Scope.PROCESSOR))
                .extracting(Dependency::module)
                .containsExactly("org.mapstruct:mapstruct-processor");
        assertThat(messages(result))
                .anyMatch(m -> m.contains("kapt") && m.contains("org.mapstruct:mapstruct-processor"));
    }
}
