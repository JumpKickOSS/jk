// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;

/**
 * mockito-core's build registers two output directories: main's, filled by a Copy of one compiled
 * class renamed to {@code inject-MockMethodDispatcher.raw} (the inline mock maker loads it), and
 * test's, filled by a task whose own code writes it. The first imports as {@code [resources]
 * from-classes} and leaves the task list; the second is named, with the directory, as not in jk's
 * build.
 */
class GradleOutputDirsTest {

    private static final String MOCKITO = """
            {"gradle":"8.14.3","rootName":"mockito","settingsRepositories":[],"projects":[
              {"path":":","projectName":"mockito","dir":"","group":"org.mockito","version":"5.20.0","plugins":[],"pluginClasses":[],
               "pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
              {"path":":mockito-core","projectName":"mockito-core","dir":"mockito-core","group":"org.mockito","version":"5.20.0",
               "plugins":["java","java-library"],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],
               "sourceSets":[
                 {"name":"main","java":["src/main/java"],"resources":["src/main/resources"],"kotlin":[],
                  "classes":["build/classes/java/main"],
                  "outputs":[{"dir":"build/generated/resources/inline/java","copies":[
                    {"task":"copyMockMethodDispatcher","into":"build/generated/resources/inline/java/org/mockito/internal/creation/bytebuddy",
                     "from":["build/classes/java/main/org/mockito/internal/creation/bytebuddy/inject/MockMethodDispatcher.class"],
                     "renames":[{"pattern":".*","replacement":"inject-MockMethodDispatcher.raw"}]}],"tasks":[]}]},
                 {"name":"test","java":["src/test/java"],"resources":["src/test/resources"],"kotlin":[],
                  "classes":["build/classes/java/test"],
                  "outputs":[{"dir":"build/generated/resources/ext-config/test","copies":[],
                    "tasks":[{"task":"createTestResources","type":"org.gradle.api.DefaultTask"}]}]}],
               "configurations":[],
               "tasks":[{"name":"copyMockMethodDispatcher","type":"org.gradle.api.tasks.Copy","group":""},
                        {"name":"createTestResources","type":"org.gradle.api.DefaultTask","group":""}]}
            ]}
            """;

    @Test
    void aCopyOfAMainClassIntoMainsOutputIsCarriedAndATaskWritingTestsIsNamed() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(MOCKITO, Path.of("/tmp/mockito"), RefreshVersions.NONE);
        JkBuild core = Objects.requireNonNull(result.modules().get("mockito-core"));
        assertThat(core.build().resources().fromClasses())
                .containsExactly(new BuildBlock.ClassResource(
                        "org/mockito/internal/creation/bytebuddy/inject/MockMethodDispatcher.class",
                        "org/mockito/internal/creation/bytebuddy/inject-MockMethodDispatcher.raw"));

        List<String> rows = result.report().issues().stream()
                .map(ImportReport.Issue::message)
                .toList();
        assertThat(rows)
                .anyMatch(m ->
                        m.contains("task copyMockMethodDispatcher (Copy) carried as [java.resources] from-classes"))
                .noneMatch(m -> m.contains("copyMockMethodDispatcher (Copy) not translated"))
                .anyMatch(m -> m.contains("test's output build/generated/resources/ext-config/test is filled by task"
                        + " createTestResources (DefaultTask), whose code jk does not run"));

        JkBuild reparsed = ManifestTranslation.parse(JkBuildRenderer.render(core));
        assertThat(reparsed.build().resources().fromClasses())
                .isEqualTo(core.build().resources().fromClasses());
    }

    @Test
    void aCopyOfAnythingButMainsOwnClassesIsNamedNotCarried() {
        String other = MOCKITO.replace(
                "build/classes/java/main/org/mockito/internal/creation/bytebuddy/inject/MockMethodDispatcher.class",
                "src/main/templates/x.txt");
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(other, Path.of("/tmp/mockito"), RefreshVersions.NONE);
        JkBuild core = Objects.requireNonNull(result.modules().get("mockito-core"));
        assertThat(core.build().resources().fromClasses()).isEmpty();
        assertThat(result.report().issues().stream().map(ImportReport.Issue::message))
                .anyMatch(m -> m.contains("main's output build/generated/resources/inline/java is filled by task"
                        + " copyMockMethodDispatcher (Copy), not carried: it copies src/main/templates/x.txt, not a file"
                        + " of the main classes"));
    }
}
