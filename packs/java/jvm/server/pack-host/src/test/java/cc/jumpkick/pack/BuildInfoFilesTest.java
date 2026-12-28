// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.GitCommand;
import cc.jumpkick.host.Processes;
import java.io.IOException;
import java.io.StringReader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** {@code [java.build-info]}: what the plan writes among the classes, and what makes it write anew. */
class BuildInfoFilesTest {

    private static final String BOOT = "META-INF/build-info.properties";
    private static final String TABLES = "[java.build-info]\n[java.spring-boot]\nversion = \"3.5.5\"\n";

    @TempDir
    Path dir;

    private final List<Object> diags = new ArrayList<>();
    private final Planner.Picked picked = new Planner.Picked(TestPick.of(Map.of()), diags);

    @Test
    void aBootApplicationCarriesTheCommitAndItsTime() throws Exception {
        commit("one", "2026-05-06T07:08:09+02:00");
        git("tag", "v1");

        Map<String, String> files = files(TABLES);

        Properties boot = properties(files, BOOT);
        assertThat(boot)
                .containsEntry("build.artifact", "app")
                .containsEntry("build.name", "app")
                .containsEntry("build.group", "com.ex")
                .containsEntry("build.time", "2026-05-06T05:08:09+0000");
        assertThat(boot.getProperty("build.version")).startsWith("1.2.3");
        Properties git = properties(files, "git.properties");
        assertThat(git)
                .containsEntry("git.branch", "main")
                .containsEntry("git.commit.time", "2026-05-06T05:08:09+0000")
                .containsEntry("git.closest.tag.name", "v1")
                .containsEntry("git.commit.id", head())
                .containsEntry("git.commit.id.abbrev", head().substring(0, 7));
        assertThat(diags).isEmpty();
    }

    @Test
    void theSameCommitIsTheSameTextAndANewOneIsNot() throws Exception {
        commit("one", "2026-05-06T07:08:09Z");
        Map<String, String> first = files(TABLES);
        Files.writeString(dir.resolve("uncommitted.txt"), "x");

        assertThat(files(TABLES)).isEqualTo(first);

        commit("two", "2026-05-07T07:08:09Z");
        picked.checkouts.clear();
        assertThat(files(TABLES)).isNotEqualTo(first);
    }

    @Test
    void whatACommitMovesIsReadByThePlan() throws Exception {
        commit("one", "2026-05-06T07:08:09Z");

        files(TABLES);

        Path git = dir.toRealPath().resolve(".git");
        assertThat(picked.readFiles.stream().map(BuildInfoFilesTest::real))
                .contains(git.resolve("HEAD"), git.resolve("refs/heads/main"), git.resolve("packed-refs"));
        assertThat(picked.readTrees.stream().map(BuildInfoFilesTest::real)).contains(git.resolve("refs/tags"));
    }

    @Test
    void aBootApplicationInNoCheckoutHasItsFileWithoutATime() throws Exception {
        Map<String, String> files = files(TABLES);

        assertThat(files).containsOnlyKeys(BOOT);
        assertThat(properties(files, BOOT))
                .containsEntry("build.artifact", "app")
                .doesNotContainKey("build.time");
        assertThat(J.maps(J.obj("diags", diags), "diags"))
                .singleElement()
                .satisfies(d -> assertThat(d).containsEntry("severity", "info"));
    }

    @Test
    void aLibraryThatIsNoCommitYetIsToldSoAndNotWarned() throws Exception {
        assertThat(files("[java.build-info]\n")).isEmpty();
        assertThat(J.maps(J.obj("diags", diags), "diags"))
                .singleElement()
                .satisfies(d -> assertThat(d)
                        .containsEntry("severity", "info")
                        .extractingByKey("message")
                        .asString()
                        .contains("wrote no git.properties", "in no git checkout"));
        diags.clear();
        git("init", "-q", "-b", "main");

        assertThat(files("[java.build-info]\n")).isEmpty();

        assertThat(J.maps(J.obj("diags", diags), "diags"))
                .singleElement()
                .satisfies(d -> assertThat(d)
                        .containsEntry("severity", "info")
                        .extractingByKey("message")
                        .asString()
                        .contains("wrote no git.properties", "no commit"));
    }

    /** A checkout git cannot read is something to mend. */
    @Test
    void aCheckoutGitCannotReadIsWarnedOf() throws Exception {
        Files.writeString(dir.resolve(".git"), "gitdir: nowhere\n");

        assertThat(files("[java.build-info]\n")).isEmpty();
        assertThat(J.maps(J.obj("diags", diags), "diags"))
                .singleElement()
                .satisfies(d -> assertThat(d).containsEntry("severity", "warning"));
    }

    @Test
    void aModuleWithoutTheTableWritesNothing() throws Exception {
        assertThat(files("[java.spring-boot]\nversion = \"3.5.5\"\n")).isEmpty();
    }

    /** The compile lays them over a resource of the same name, never through a link to its source. */
    @Test
    void theCompileWritesThemAmongTheClasses() throws Exception {
        Path source = Files.writeString(dir.resolve("git.properties"), "mine\n");
        Path classes = Files.createDirectories(dir.resolve("classes"));
        Files.createLink(classes.resolve("git.properties"), source);

        PackWorkerMain.writeFiles(J.obj("writtenFiles", J.obj("git.properties", "a=b\n", BOOT, "c=d\n")), classes);

        assertThat(classes.resolve("git.properties")).hasContent("a=b");
        assertThat(classes.resolve(BOOT)).hasContent("c=d");
        assertThat(source).hasContent("mine");
    }

    private Map<String, String> files(String tables) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"),
                "name = \"app\"\nversion = \"1.2.3\"\n[java]\ngroup = \"com.ex\"\nversion = 21\n" + tables);
        Members members = new Members(() -> Long.toString(System.identityHashCode(new Object())));
        members.read(J.obj(
                "member",
                ".",
                "dir",
                dir.toString(),
                "version",
                "1.2.3",
                "workspace",
                List.of(J.obj("member", ".", "name", "app", "packs", List.of("java")))));
        Members.Member m = members.get(".");
        assertThat(m).isNotNull();
        return BuildInfoFiles.of(m, picked, diags);
    }

    private static Properties properties(Map<String, String> files, String name) throws Exception {
        Properties out = new Properties();
        out.load(new StringReader(files.get(name)));
        return out;
    }

    private static Path real(String path) {
        Path p = Path.of(path);
        try {
            return p.getParent().toRealPath().resolve(p.getFileName());
        } catch (IOException absent) {
            return p;
        }
    }

    private String head() throws Exception {
        return git("rev-parse", "HEAD").strip();
    }

    private void commit(String message, String date) throws Exception {
        if (!Files.exists(dir.resolve(".git"))) git("init", "-q", "-b", "main");
        ProcessBuilder pb = new ProcessBuilder(GitCommand.of(
                        "-c",
                        "user.name=t",
                        "-c",
                        "user.email=t@example.com",
                        "-c",
                        "commit.gpgsign=false",
                        "commit",
                        "-q",
                        "--allow-empty",
                        "-m",
                        message))
                .directory(dir.toFile());
        pb.environment().put("GIT_COMMITTER_DATE", date);
        pb.environment().put("GIT_AUTHOR_DATE", date);
        run(pb);
    }

    private String git(String... args) throws Exception {
        return run(new ProcessBuilder(GitCommand.of(args)).directory(dir.toFile()));
    }

    private static String run(ProcessBuilder pb) throws Exception {
        Processes.Captured ran = Processes.capture(pb, Duration.ofSeconds(60));
        assertThat(ran.ok()).as(ran.error()).isTrue();
        return ran.output();
    }
}
