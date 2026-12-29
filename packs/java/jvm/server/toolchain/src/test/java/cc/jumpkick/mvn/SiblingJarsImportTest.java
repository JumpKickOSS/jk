// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The jar of a module of the build that another asks for by classifier: its tests jar, or one jk does not build. */
class SiblingJarsImportTest {

    private static PomImporter.WorkspaceImportResult read(Path root, String more) throws Exception {
        String parent = "<parent><groupId>g</groupId><artifactId>root</artifactId><version>1</version></parent>";
        write(root, "pom.xml", """
                <project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>root</artifactId>
                <version>1</version><packaging>pom</packaging><modules><module>a</module><module>b</module></modules></project>
                """);
        write(
                root,
                "a/pom.xml",
                "<project><modelVersion>4.0.0</modelVersion>" + parent + "<artifactId>a</artifactId></project>");
        write(
                root,
                "b/pom.xml",
                "<project><modelVersion>4.0.0</modelVersion>" + parent
                        + "<artifactId>b</artifactId><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId>"
                        + "<version>1</version>" + more + "</dependency></dependencies></project>");
        return TestImporters.offline(root).importWorkspace(root.resolve("pom.xml"));
    }

    private static void write(Path root, String file, String text) throws Exception {
        Path at = root.resolve(file);
        Files.createDirectories(requireNonNull(at.getParent()));
        Files.writeString(at, text);
    }

    private static List<String> rows(PomImporter.WorkspaceImportResult r) {
        return r.report().issues().stream().map(ImportReport.Issue::message).toList();
    }

    /** feign-jaxrs3 runs feign-jaxrs2's tests, which it names with the classifier. */
    @Test
    void the_classifier_tests_is_the_tests_jar(@TempDir Path root) throws Exception {
        PomImporter.WorkspaceImportResult r = read(root, "<classifier>tests</classifier><scope>test</scope>");
        JkBuild b = requireNonNull(r.modules().get("b"));
        assertThat(b.dependencies().of(Scope.TEST)).singleElement().satisfies(d -> {
            assertThat(d.isWorkspace()).isTrue();
            assertThat(d.workspaceName()).isEqualTo("a");
            assertThat(d.kind()).isEqualTo(DependencyKind.TESTS);
        });
        assertThat(rows(r)).noneMatch(m -> m.contains("g:a"));
    }

    @Test
    void a_tests_jar_the_main_sources_ask_for_is_moved_and_said(@TempDir Path root) throws Exception {
        PomImporter.WorkspaceImportResult r = read(root, "<classifier>tests</classifier>");
        JkBuild b = requireNonNull(r.modules().get("b"));
        assertThat(b.dependencies().of(Scope.MAIN)).isEmpty();
        assertThat(b.dependencies().of(Scope.TEST)).extracting(Dependency::kind).containsExactly(DependencyKind.TESTS);
        assertThat(rows(r)).contains("b: g:a: tests jar in [java.dependencies] moved to [java.test-dependencies]");
    }

    @Test
    void another_classifier_of_a_module_is_said(@TempDir Path root) throws Exception {
        PomImporter.WorkspaceImportResult r = read(root, "<classifier>shaded</classifier>");
        JkBuild b = requireNonNull(r.modules().get("b"));
        assertThat(b.dependencies().of(Scope.MAIN)).extracting(Dependency::kind).containsExactly(DependencyKind.MAIN);
        assertThat(rows(r))
                .anyMatch(m -> m.startsWith("b: g:a: classifier shaded names a jar of a module of this build"));
    }
}
