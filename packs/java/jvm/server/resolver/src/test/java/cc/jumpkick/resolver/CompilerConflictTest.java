// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.catchThrowableOfType;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LanguageRuntimeInject.ToolVersions;
import cc.jumpkick.resolver.pubgrub.UnsatisfiableException;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A graph whose libraries were built with a newer Kotlin than the module compiles with: the error
 * names {@code kotlin} of {@code [java]} and the version that locks, the newest any dependency needs,
 * and no constraint on a library nobody wrote.
 */
class CompilerConflictTest {

    private static final String KOTLIN = "org.jetbrains.kotlin";

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @TempDir
    Path dir;

    @BeforeEach
    void serve() throws Exception {
        upstream.metadata(KOTLIN, "kotlin-stdlib", "2.4.10", "2.4.20", "2.4.21", "2.5.0", "2.5.20-Beta1");
        for (String v : List.of("2.4.10", "2.4.20", "2.4.21", "2.5.0")) {
            upstream.leaf(KOTLIN, "kotlin-stdlib", v);
        }
        // app-lib needs 2.4.20, and behind it reactive needs 2.4.21.
        upstream.metadata("com.acme", "app-lib", "1.0");
        upstream.pom(
                "com.acme",
                "app-lib",
                "1.0",
                pom("app-lib", KOTLIN + ":kotlin-stdlib:2.4.20", "com.acme:reactive:3.0"));
        upstream.jar("com.acme", "app-lib", "1.0");
        upstream.metadata("com.acme", "reactive", "3.0");
        upstream.pom("com.acme", "reactive", "3.0", pom("reactive", KOTLIN + ":kotlin-stdlib:2.4.21"));
        upstream.jar("com.acme", "reactive", "3.0");
        Files.createDirectories(dir.resolve("src/main/kotlin"));
        Files.writeString(dir.resolve("src/main/kotlin/K.kt"), "class K");
    }

    @Test
    void the_version_every_dependency_can_be_locked_with_is_the_one_named() throws Exception {
        assertThat(failure("kotlin = \"2.4.10\"\n", "2.4.10"))
                .isEqualTo("Kotlin 2.4.10 is older than the dependencies need: com.acme:reactive 3.0 needs"
                        + " org.jetbrains.kotlin:kotlin-stdlib 2.4.21 or later. Set kotlin = \"2.4.21\" in [java]");
    }

    @Test
    void a_project_that_names_no_kotlin_is_told_to_add_it() throws Exception {
        assertThat(failure("", "2.4.20")).endsWith("Add kotlin = \"2.4.21\" to [java]");
    }

    @Test
    void a_kotlin_nobody_released_is_said_as_that() throws Exception {
        assertThat(failure("kotlin = \"2.9.9\"\n", "2.9.9"))
                .isEqualTo("no repository has Kotlin 2.9.9 (org.jetbrains.kotlin:kotlin-stdlib); the newest is 2.5.0."
                        + " Set kotlin = \"2.5.0\" in [java]");
    }

    @Test
    void a_conflict_over_another_library_keeps_its_own_words() throws Exception {
        upstream.metadata("com.acme", "reactive", "3.0", "4.0");
        assertThat(failure("kotlin = \"2.5.0\"\n", "2.5.0", "reactive = \"com.acme:reactive:9.0\"\n"))
                .contains("Cannot resolve dependencies")
                .doesNotContain("[java]");
    }

    @Test
    void a_version_cut_short_is_answered_with_the_range_it_was_meant_as() throws Exception {
        assertThat(failure("kotlin = \"2.5.0\"\n", "2.5.0", "reactive = \"com.acme:reactive:3\"\n"))
                .contains("Write \"^3\" for the newest 3.x of com.acme:reactive: \"3\" is that very version");
    }

    private String failure(String kotlin, String compiler) throws Exception {
        return failure(kotlin, compiler, "");
    }

    private String failure(String kotlin, String compiler, String more) throws Exception {
        JkBuild build = JkBuildParser.parse("name = \"n\"\nversion = \"1\"\n\n[java]\ngroup = \"g\"\n" + kotlin
                + "\n[java.dependencies]\napp-lib = \"com.acme:app-lib:1.0\"\n" + more);
        ToolVersions tools = new ToolVersions(compiler, null, null);
        UnsatisfiableException failed = catchThrowableOfType(UnsatisfiableException.class, () -> lock(build, tools));
        RuntimeException said =
                CompilerConflict.explained(failed, tools, build.project(), raised -> lock(build, raised));
        return String.valueOf(said.getMessage());
    }

    private void lock(JkBuild build, ToolVersions tools) throws IOException, InterruptedException {
        MavenRepo repo = new MavenRepo("local", http.base(), new Http(), new Cas(dir.resolve("cache")));
        new LockOrchestrator(RepoGroup.of(repo))
                .withProjectDir(dir)
                .withToolVersions(tools)
                .lock(build, List.of(), true, ResolveObserver.NOOP);
    }

    private static String pom(String artifact, String... deps) {
        StringBuilder out = new StringBuilder("<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId>"
                + "<artifactId>" + artifact + "</artifactId><version>" + (artifact.equals("reactive") ? "3.0" : "1.0")
                + "</version><dependencies>");
        for (String dep : deps) {
            String[] c = dep.split(":");
            out.append("<dependency><groupId>")
                    .append(c[0])
                    .append("</groupId><artifactId>")
                    .append(c[1])
                    .append("</artifactId><version>")
                    .append(c[2])
                    .append("</version></dependency>");
        }
        return out.append("</dependencies></project>").toString();
    }
}
