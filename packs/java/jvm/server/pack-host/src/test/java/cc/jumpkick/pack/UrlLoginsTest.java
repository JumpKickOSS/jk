// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.WrapperDistribution;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.gradle.GradleExporter;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.mvn.PomExporter;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;

/**
 * The places of the pack that store, send or say a URL a person, a build file or a settings file
 * gave: none of them has its login ({@link SafeUri} is what takes it out). What an import writes is
 * {@code ImportSecretsTest}'s.
 */
class UrlLoginsTest {

    private static final String URL = "https://bob:zqxlogin@repo.example/m2/x.zip";
    private static final Path WRAPPER = Path.of("gradle-wrapper.properties");

    private static final JkBuild BUILD = JkBuildParser.parse("""
            name = "app"
            version = "1"

            [java]
            group = "a"
            version = 25

            [java.repositories]
            corp = "https://bob:zqxlogin@repo.example/m2/"
            """);

    interface Said {
        Object what() throws Exception;
    }

    record Place(String name, Said said) {
        @Override
        public String toString() {
            return name;
        }
    }

    static List<Place> places() {
        return List.of(
                new Place("jk export maven", () -> PomExporter.export(BUILD).xml()),
                new Place(
                        "jk export gradle",
                        () -> GradleExporter.export(BUILD, Map.of()).buildFiles()),
                new Place("the lock's row of a tool at a URL", () -> ToolEntry.atUrl(URL, "ab".repeat(32))),
                new Place(
                        "a plan's repository rows",
                        () -> RepositoryRows.of(List.of(new RepositorySpec("corp", URI.create(URL))))),
                new Place("a wrapper's distribution", () -> WrapperDistribution.secureUrl(URL, WRAPPER)),
                new Place(
                        "a wrapper's plain http",
                        () -> failure(() -> WrapperDistribution.secureUrl(URL.replace("https", "http"), WRAPPER))),
                new Place(
                        "a wrapper's other scheme",
                        () -> failure(() -> WrapperDistribution.secureUrl(URL.replace("https", "ftp"), WRAPPER))),
                new Place(
                        "a wrapper's URL that is none",
                        () -> failure(() -> WrapperDistribution.secureUrl(URL.replace("m2", "m 2"), WRAPPER))),
                new Place(
                        "a request's failure",
                        () -> answered(() -> {
                            throw new IOException("could not fetch " + URL + ": no route");
                        })),
                new Place("a request's defect", () -> answered(() -> URI.create(URL + " x"))));
    }

    @ParameterizedTest
    @MethodSource("places")
    void a_url_has_no_login(Place place) throws Exception {
        assertThat(String.valueOf(place.said().what()))
                .contains("repo.example")
                .doesNotContain("zqxlogin")
                .doesNotContain("bob");
    }

    @Test
    void an_export_says_where_the_other_tool_reads_a_login_from() throws Exception {
        assertThat(messages(PomExporter.export(BUILD).report()))
                .contains("repository corp is written without the login in its URL; Maven reads one from the <server>"
                        + " of that id in ~/.m2/settings.xml");
    }

    @Test
    void a_tool_is_found_by_its_url_with_or_without_the_login() {
        List<ToolEntry> rows = List.of(ToolEntry.atUrl(URL, "ab".repeat(32)));
        assertThat(ToolEntry.urlSha256In(rows, URL)).isEqualTo("ab".repeat(32));
        assertThat(ToolEntry.urlSha256In(rows, SafeUri.withoutUserInfo(URL))).isEqualTo("ab".repeat(32));
    }

    private static List<String> messages(ImportReport report) {
        return report.issues().stream().map(ImportReport.Issue::message).toList();
    }

    private static String failure(Said said) {
        try {
            return "no failure: " + said.what();
        } catch (Exception e) {
            return e.getClass().getSimpleName() + ": " + e.getMessage();
        }
    }

    /** What the host writes jkd for a request whose handler is {@code handler}. */
    private static String answered(Said handler) throws Exception {
        byte[] ask = (MiniJson.write(J.obj("jsonrpc", "2.0", "id", 1, "method", "x/y")) + "\n")
                .getBytes(StandardCharsets.UTF_8);
        ByteArrayOutputStream wire = new ByteArrayOutputStream();
        Rpc rpc = new Rpc(
                new ByteArrayInputStream(ask),
                wire,
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        rpc.on("x/y", (params, call) -> handler.what());
        rpc.serve();
        return wire.toString(StandardCharsets.UTF_8);
    }
}
