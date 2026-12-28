// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ProjectImport;
import cc.jumpkick.gradle.GradleBuildImport;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A pin below what another dependency of the POM needs is said at import, where Maven builds and jk refuses. */
class PinFloorsTest {

    private static String dependency(String artifact, String version, String more) {
        return "<dependency><groupId>g</groupId><artifactId>" + artifact + "</artifactId><version>" + version
                + "</version>" + more + "</dependency>";
    }

    private static void served(Path repo, String artifact, String version, String dependencies) throws Exception {
        Path pom = repo.resolve(TestImporters.pomPath("g", artifact, version).substring(1));
        Files.createDirectories(Objects.requireNonNull(pom.getParent()));
        Files.writeString(
                pom,
                "<project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>" + artifact
                        + "</artifactId><version>" + version + "</version><dependencies>" + dependencies
                        + "</dependencies></project>");
        Files.writeString(
                repo.resolve("g/" + artifact + "/maven-metadata.xml"),
                "<metadata><groupId>g</groupId><artifactId>" + artifact + "</artifactId><versioning><versions><version>"
                        + version + "</version></versions></versioning></metadata>");
    }

    private static List<String> rows(Path tmp, Path repo, String dependencies) throws Exception {
        Path project = Files.createDirectories(tmp.resolve("p"));
        Path pom = Files.writeString(
                project.resolve("pom.xml"),
                "<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>p</artifactId>"
                        + "<version>1</version><dependencies>" + dependencies + "</dependencies></project>");
        ProjectImport.Outcome outcome = ProjectImport.run(
                TestImporters.over(tmp, repo.toUri()),
                GradleBuildImport.scannerOnly(),
                pom,
                pom.resolveSibling("jk.toml"),
                project,
                null,
                true,
                true,
                null,
                ImportProgress.NONE,
                ProjectImport.PinRaise.NONE);
        assertThat(outcome.exit()).as(String.valueOf(outcome.error())).isZero();
        return outcome.issues().stream()
                .filter(m -> !m.startsWith("evaluated as"))
                .toList();
    }

    @Test
    void a_pin_below_what_another_dependency_needs_names_both(@TempDir Path tmp) throws Exception {
        Path repo = tmp.resolve("repo");
        served(
                repo,
                "text",
                "1.12.0",
                dependency("lang", "3.14.0", "")
                        + dependency("opt", "9", "<optional>true</optional>")
                        + dependency("tests", "9", "<scope>test</scope>"));
        served(repo, "lang", "3.12.0", "");
        served(repo, "opt", "1", "");
        served(repo, "tests", "1", "");
        assertThat(rows(
                        tmp,
                        repo,
                        dependency("text", "1.12.0", "")
                                + dependency("lang", "3.12.0", "")
                                + dependency("opt", "1", "")
                                + dependency("tests", "1", "")))
                .containsExactly("g:lang is pinned at 3.12.0, and g:text 1.12.0 needs 3.14.0: Maven runs on the older"
                        + " one, jk lock refuses it. Write g:lang 3.14.0");
    }

    @Test
    void a_pin_that_reaches_or_is_excluded_is_no_row(@TempDir Path tmp) throws Exception {
        Path repo = tmp.resolve("repo");
        served(repo, "text", "1.12.0", dependency("lang", "3.12.0", "") + dependency("io", "2.0", ""));
        served(repo, "lang", "3.12.0", "");
        served(repo, "io", "1.0", "");
        String without =
                "<exclusions><exclusion><groupId>g</groupId><artifactId>io</artifactId></exclusion></exclusions>";
        assertThat(rows(
                        tmp,
                        repo,
                        dependency("text", "1.12.0", without)
                                + dependency("lang", "3.12.0", "")
                                + dependency("io", "1.0", "")))
                .isEmpty();
    }

    /** Lombok 1.18.36, which Boot 3.4.1 manages, does not start on the JDK jk compiles with. */
    @Test
    void a_lombok_older_than_the_jdk_is_a_row(@TempDir Path tmp) throws Exception {
        String lombok = """
                <project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>p</artifactId>
                <version>1</version><dependencies><dependency><groupId>org.projectlombok</groupId>
                <artifactId>lombok</artifactId><version>%s</version></dependency></dependencies></project>
                """;
        assertThat(TestImporters.messages(TestImporters.importXml(tmp.resolve("old"), lombok.formatted("1.18.36"))))
                .anyMatch(m -> m.startsWith("Lombok 1.18.36 does not run in the javac of JDK 25"));
        assertThat(TestImporters.messages(TestImporters.importXml(tmp.resolve("new"), lombok.formatted("1.18.42"))))
                .noneMatch(m -> m.startsWith("Lombok 1"));
    }
}
