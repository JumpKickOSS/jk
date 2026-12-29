// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ProjectImport;
import cc.jumpkick.mvn.TestImporters;
import cc.jumpkick.testing.LoopbackHttp;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/** A version a Gradle build gives over its BOM's: {@code ext['tomcat.version']}, a {@code bomProperty}, a rule of its own. */
class GradleManagedVersionsTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    /**
     * The plugin manages tomcat over the BOM's version, extra where the BOM says nothing, and same as the
     * BOM does; Gradle takes raised higher than it is managed, and written is the script's own version.
     */
    @Test
    void what_the_plugin_manages_otherwise_than_the_bom_is_written(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("settings.gradle"), "rootProject.name = 'app'\n");
        Files.writeString(root.resolve("build.gradle"), "plugins { id 'java' }\n");
        StringBuilder managed = new StringBuilder();
        for (String a : new String[] {"tomcat", "same", "raised", "written"})
            managed.append("<dependency><groupId>org.ex</groupId><artifactId>" + a
                    + "</artifactId><version>10</version></dependency>");
        http.serve(
                TestImporters.pomPath("org.ex", "bom", "1"),
                "<project><modelVersion>4.0.0</modelVersion><groupId>org.ex</groupId><artifactId>bom</artifactId>"
                        + "<version>1</version><packaging>pom</packaging><dependencyManagement><dependencies>" + managed
                        + "</dependencies></dependencyManagement></project>");
        String model = """
                {"gradle":"9.7.1","rootName":"app","projects":[
                  {"path":":","projectName":"app","dir":"","group":"g","version":"1",
                   "plugins":["java","io.spring.dependency-management"],"importedBoms":["org.ex:bom:1"],
                   "managedVersions":{"org.ex:tomcat":"11","org.ex:extra":"3","org.ex:same":"10","org.ex:raised":"9","org.ex:written":"11"},
                   "managedExclusions":{"org.ex:extra":["org.ex:noise"]},
                   "resolved":["org.ex:tomcat@11","org.ex:extra@3","org.ex:same@10","org.ex:raised@12","org.ex:written@11"],
                   "configurations":[{"name":"implementation","dependencies":[
                       {"kind":"module","group":"org.ex","artifact":"tomcat"},
                       {"kind":"module","group":"org.ex","artifact":"written","version":"11"}],"constraints":[]}],
                   "tasks":[]}]}
                """;

        ProjectImport.Outcome outcome = ProjectImport.run(
                TestImporters.over(root.resolve("importer"), http.base()),
                GradleBuildImport.withModel((dir, plugins, progress) -> model),
                root.resolve("build.gradle"),
                root.resolve("jk.toml"),
                root,
                null,
                false,
                false,
                null,
                ImportProgress.NONE,
                ProjectImport.PinRaise.NONE);

        assertThat(outcome.exit()).as(String.valueOf(outcome.error())).isZero();
        assertThat(Files.readString(root.resolve("jk.toml")))
                .contains(
                        "[java.managed-dependencies]\nextra = { group = \"org.ex\", version = \"3\", exclude = [\"org.ex:noise\"] }\ntomcat = \"org.ex:tomcat:11\"\n")
                .contains("tomcat = \"org.ex:tomcat\"")
                .doesNotContain("same")
                .doesNotContain("raised");
        assertThat(outcome.issues())
                .anyMatch(i -> i.contains("versions the build sets over those of its parent or BOM, kept as"
                        + " org.ex:extra 3, org.ex:tomcat 11 (over 10) in"));
    }
}
