// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * The report command hands JaCoCo only the class and source directories that exist and asks for the
 * XML the guard reads and the HTML beside it.
 */
class CoverageToolsTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    @Test
    void the_report_command_names_existing_class_dirs_the_xml_and_the_html(@TempDir Path tmp) throws Exception {
        Path main = Files.createDirectories(tmp.resolve("classes/main"));
        Path kotlin = tmp.resolve("classes/kotlin"); // never compiled: absent
        Path src = Files.createDirectories(tmp.resolve("src"));
        Path srcKotlin = tmp.resolve("src/main/kotlin"); // absent
        Path xml = tmp.resolve("reports/jacoco.xml");
        Path html = tmp.resolve("reports/coverage");

        List<String> cmd = CoverageTools.reportCommand(
                tmp.resolve("jdk"),
                tmp.resolve("cli.jar"),
                tmp.resolve("jacoco.exec"),
                List.of(main, kotlin),
                List.of(src, srcKotlin),
                xml,
                html,
                "g:a");

        assertThat(cmd)
                .containsSubsequence(
                        "-jar",
                        tmp.resolve("cli.jar").toString(),
                        "report",
                        tmp.resolve("jacoco.exec").toString());
        assertThat(cmd).containsSequence("--classfiles", main.toString());
        assertThat(cmd).doesNotContain(kotlin.toString(), srcKotlin.toString());
        assertThat(cmd).containsSequence("--sourcefiles", src.toString());
        assertThat(cmd)
                .containsSequence("--xml", xml.toString())
                .containsSequence("--html", html.toString())
                .containsSequence("--name", "g:a");
        assertThat(cmd.get(0)).startsWith(tmp.resolve("jdk").resolve("bin").toString());
    }

    @Test
    void jacoco_is_one_release_by_digest_and_other_bytes_are_refused(@TempDir Path tmp) throws Exception {
        MavenStub stub = new MavenStub(http);
        for (String v : List.of(CoverageTools.VERSION, "99.0")) {
            for (CoverageTools.Pinned jar : List.of(CoverageTools.AGENT, CoverageTools.CLI)) {
                Coordinate c = jar.coordinate();
                stub.leaf(c.group(), c.artifact(), v)
                        .bytes(
                                MavenStub.path(c.group(), c.artifact(), v, "-" + c.classifier() + ".jar"),
                                MavenStub.EMPTY_JAR);
            }
        }
        RepoGroup repos = RepoGroup.of(new MavenRepo("stub", http.base(), new Http(), new Cas(tmp.resolve("cas"))));

        assertThatThrownBy(() -> CoverageTools.resolve(repos)).isInstanceOf(IOException.class);
        assertThat(http.requested())
                .anyMatch(p -> p.contains("org.jacoco.agent-" + CoverageTools.VERSION + "-runtime.jar"))
                .noneMatch(p -> p.contains("99.0") || p.endsWith("maven-metadata.xml"));

        String sha = Hashing.sha256Hex(MavenStub.EMPTY_JAR);
        CoverageTools.Jacoco j = CoverageTools.resolve(
                repos,
                new CoverageTools.Pinned(CoverageTools.AGENT.coordinate(), sha),
                new CoverageTools.Pinned(CoverageTools.CLI.coordinate(), sha));
        assertThat(j.version()).isEqualTo(CoverageTools.VERSION);
        assertThat(j.agentJar()).hasBinaryContent(MavenStub.EMPTY_JAR);
    }

    @Test
    void without_execution_data_the_report_is_refused_before_any_tool_runs(@TempDir Path tmp) {
        var tools = new CoverageTools.Jacoco("0.8.13", tmp.resolve("agent.jar"), tmp.resolve("cli.jar"));
        assertThatThrownBy(() -> CoverageTools.writeReport(
                        tmp.resolve("jdk"),
                        tools,
                        tmp.resolve("missing.exec"),
                        List.of(),
                        List.of(),
                        tmp.resolve("jacoco.xml"),
                        tmp.resolve("coverage"),
                        "g:a"))
                .hasMessageContaining("no coverage data at");
    }
}
