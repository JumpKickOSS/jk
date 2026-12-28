// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Arrays;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The rows of a test classpath only the test platform jk adds reaches ({@link
 * ClasspathResolver#testRunnerOnlyRows}): what jk's runner loads apart from the tests, as
 * Surefire's JUnit 4 and TestNG providers never put the JUnit Platform before them.
 */
class TestRunnerOnlyRowsTest {

    private static final String SHA = "ee2c14648ac8fd2e172f08523926f62acaf06768c8f3808357914dab231ec461";

    private static final String LAUNCHER = "org.junit.platform:junit-platform-launcher:jar:";
    private static final String PLATFORM = "org.junit.platform:junit-platform-engine:jar:";
    private static final String COMMONS = "org.junit.platform:junit-platform-commons:jar:";
    private static final String OPENTEST4J = "org.opentest4j:opentest4j:jar:";
    private static final String VINTAGE = "org.junit.vintage:junit-vintage-engine:jar:";
    private static final String JUNIT4 = "junit:junit:jar:";
    private static final String HAMCREST = "org.hamcrest:hamcrest-core:jar:";
    private static final String JUPITER = "org.junit.jupiter:junit-jupiter:jar:";
    private static final String JUPITER_API = "org.junit.jupiter:junit-jupiter-api:jar:";
    private static final String JUPITER_ENGINE = "org.junit.jupiter:junit-jupiter-engine:jar:";

    @TempDir
    Path tmp;

    @Test
    void aJUnit4SuiteKeepsItsOwnAndLeavesThePlatformToTheRunner() throws Exception {
        Path app = project("""
                [java.test-dependencies]
                junit = { group = "junit", version = "4.13.2" }
                """);
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        Lockfile lock = lock(
                row(JUNIT4, HAMCREST),
                row(HAMCREST),
                row(LAUNCHER, PLATFORM),
                row(VINTAGE, PLATFORM, JUNIT4),
                row(PLATFORM, COMMONS, OPENTEST4J),
                row(COMMONS),
                row(OPENTEST4J));
        assertThat(ClasspathResolver.testRunnerOnlyRows(lock, build, app))
                .containsExactlyInAnyOrder(LAUNCHER, VINTAGE, PLATFORM, COMMONS, OPENTEST4J);
    }

    @Test
    void aRowTheModuleDeclaresOrReachesStaysTheTests() throws Exception {
        Path app = project("""
                [java.test-dependencies]
                junit = { group = "junit", version = "4.13.2" }
                opentest4j = { group = "org.opentest4j", version = "1.3.0" }
                """);
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        Lockfile lock = lock(
                row(JUNIT4, HAMCREST),
                row(HAMCREST),
                row(LAUNCHER, PLATFORM),
                row(VINTAGE, PLATFORM, JUNIT4),
                row(PLATFORM, COMMONS, OPENTEST4J),
                row(COMMONS),
                row(OPENTEST4J));
        assertThat(ClasspathResolver.testRunnerOnlyRows(lock, build, app))
                .containsExactlyInAnyOrder(LAUNCHER, VINTAGE, PLATFORM, COMMONS);
    }

    @Test
    void theJupiterJkAddsToAModuleWithoutTestDependenciesIsTheTests() throws Exception {
        Path app = project("");
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        Lockfile lock = lock(
                row(JUPITER, JUPITER_API, JUPITER_ENGINE),
                row(JUPITER_API, COMMONS, OPENTEST4J),
                row(JUPITER_ENGINE, JUPITER_API, PLATFORM),
                row(LAUNCHER, PLATFORM),
                row(PLATFORM, COMMONS, OPENTEST4J),
                row(COMMONS),
                row(OPENTEST4J));
        assertThat(ClasspathResolver.testRunnerOnlyRows(lock, build, app))
                .as(
                        "the launcher alone: the tests compile against the Jupiter jk added, its engine and platform with it")
                .containsExactly(LAUNCHER);
    }

    @Test
    void theJupiterJkAddsBesideATestLibraryIsTheTests() throws Exception {
        Path app = project("""
                [java.test-dependencies]
                mockito-core = { group = "org.mockito", version = "5.20.0" }
                """);
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        Lockfile lock = lock(
                row("org.mockito:mockito-core:jar:"),
                row(JUPITER, JUPITER_API, JUPITER_ENGINE),
                row(JUPITER_API, COMMONS, OPENTEST4J),
                row(JUPITER_ENGINE, JUPITER_API, PLATFORM),
                row(LAUNCHER, PLATFORM),
                row(PLATFORM, COMMONS, OPENTEST4J),
                row(COMMONS),
                row(OPENTEST4J));

        assertThat(ClasspathResolver.testRunnerOnlyRows(lock, build, app)).containsExactly(LAUNCHER);
        assertThat(ClasspathResolver.moduleRows(lock, ClasspathResolver.TEST, build, app))
                .extracting(Lockfile.Artifact::name)
                .contains(JUPITER, JUPITER_API, "org.mockito:mockito-core:jar:");
        assertThat(ClasspathResolver.addedTests(lock, build, app)).contains("org.junit.jupiter:junit-jupiter");
    }

    @Test
    void aFrameworkASiblingPassesOnLeavesNoJupiterAdded() throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "root"
                version = "0.1.0"

                [workspace]
                members = ["app", "support"]

                [java]
                group = "com.example"
                version = 25
                """);
        Path support = Files.createDirectories(tmp.resolve("support"));
        Files.writeString(support.resolve("jk.toml"), """
                name = "support"

                [java.dependencies]
                junit-jupiter-api = { group = "org.junit.jupiter", version = "5.13.4" }
                """);
        Path app = project("""
                [java.test-dependencies]
                support.workspace = true
                """);
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        Lockfile lock = lock(row(JUPITER_API, COMMONS), row(JUPITER, JUPITER_API), row(COMMONS));

        assertThat(ClasspathResolver.addedTests(lock, build, app)).doesNotContain("org.junit.jupiter:junit-jupiter");
    }

    @Test
    void anEngineTheModuleDeclaresStaysTheTests() throws Exception {
        // mockito-junit-jupiter: its tests start a launcher of their own, which must find the
        // engine the module declares on their class path (jk adds that engine as well).
        Path app = project("""
                [java.test-dependencies]
                junit-jupiter-api = { group = "org.junit.jupiter", version = "5.13.4" }
                junit-jupiter-engine = { group = "org.junit.jupiter", version = "5.13.4" }
                """);
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        Lockfile lock = lock(
                row(JUPITER_API, COMMONS, OPENTEST4J),
                row(JUPITER_ENGINE, JUPITER_API, PLATFORM),
                row(LAUNCHER, PLATFORM),
                row(PLATFORM, COMMONS, OPENTEST4J),
                row(COMMONS),
                row(OPENTEST4J));
        assertThat(ClasspathResolver.testRunnerOnlyRows(lock, build, app))
                .as("the launcher jk adds alone; the declared engine and its platform are the tests'")
                .containsExactly(LAUNCHER);
    }

    @Test
    void aLauncherTheModuleDeclaresStaysTheTests() throws Exception {
        Path app = project("""
                [java.test-dependencies]
                junit-jupiter-api = { group = "org.junit.jupiter", version = "5.13.4" }
                junit-jupiter-engine = { group = "org.junit.jupiter", version = "5.13.4" }
                junit-platform-launcher = { group = "org.junit.platform", version = "1.13.4" }
                """);
        JkBuild build = JkBuildParser.parse(app.resolve("jk.toml"));
        Lockfile lock = lock(
                row(JUPITER_API, COMMONS, OPENTEST4J),
                row(JUPITER_ENGINE, JUPITER_API, PLATFORM),
                row(LAUNCHER, PLATFORM),
                row(PLATFORM, COMMONS, OPENTEST4J),
                row(COMMONS),
                row(OPENTEST4J));
        assertThat(ClasspathResolver.testRunnerOnlyRows(lock, build, app)).isEmpty();
    }

    private Path project(String tables) throws Exception {
        Path dir = Files.createDirectories(tmp.resolve("app"));
        Files.writeString(dir.resolve("jk.toml"), """
                name = "app"
                version = "0.1.0"

                [java]
                group = "com.example"
                version = 25

                %s""".formatted(tables));
        return dir;
    }

    private static Lockfile lock(Lockfile.Artifact... rows) {
        return new Lockfile(List.of(rows));
    }

    private static Lockfile.Artifact row(String name, String... deps) {
        List<String> edges = Arrays.stream(deps).map(d -> d + "@1.0").toList();
        return new Lockfile.Artifact(
                name,
                "1.0",
                "central+https://repo.maven.apache.org/maven2/",
                "sha256:" + SHA,
                null,
                List.of(Scope.TEST),
                edges);
    }
}
