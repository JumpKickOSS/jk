// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.tomlj.Toml;

/** Every place of a {@code jk.toml} the evaluated build may put a secret of the person's settings in. */
class ImportSecretsTest {

    @TempDir
    Path dir;

    private ImportSecrets secrets;
    private final ImportReport.Builder report = ImportReport.builder();

    @BeforeEach
    void settings() throws Exception {
        Files.writeString(dir.resolve("gradle.properties"), """
                nexusUser=robert
                nexusPassword=zqxgradle1
                shortPin=zq7x1k
                publicUrl=https://bob:zqxurl22@h.example/
                org.gradle.jvmargs=-Xmx1g
                """);
        Path settings = Files.writeString(dir.resolve("settings.xml"), """
                <settings xmlns="http://maven.apache.org/SETTINGS/1.0.0">
                  <servers><server><id>corp</id><username>robert</username><password>zqxserver3</password>
                    <configuration><httpHeaders><property><name>Private-Token</name><value>zqxheader4</value></property>
                    </httpHeaders></configuration></server></servers>
                  <profiles><profile><id>p</id><properties><nexus.pw>zqxprofile5</nexus.pw><level>verbose</level>
                  </properties></profile></profiles>
                </settings>
                """);
        secrets = ImportSecrets.of(Map.of("CORP_TOKEN", "zqxenv/66", "EDITOR", "vimvimvim"), dir, List.of(settings));
    }

    @ParameterizedTest(name = "{0}")
    @CsvSource(delimiter = '|', quoteCharacter = '`', textBlock = """
            java.test.env        | [java.test.env]\\nA = "zqxgradle1"\\nB = "b"                   | [java.test.env]\\nB = "b"
            java.manifest        | [java.manifest]\\n"X-Key" = "a:zqxserver3"\\nT = 'x'            | [java.manifest]\\nT = 'x'
            java.javac.args      | [java.javac]\\nargs = ["-Akey=zqxheader4", "-Xlint"]           | [java.javac]\\nargs = [ "-Xlint"]
            java.javac.args last | [java.javac]\\nargs = ["-Xlint", "-Akey=zqxheader4"]           | [java.javac]\\nargs = ["-Xlint"]
            an option's value    | [java.javac]\\nargs = ["-g", "-Akey", "zqxprofile5"]           | [java.javac]\\nargs = ["-g"]
            the only argument    | [java.run]\\njvm-args = ["-Dk=zqxgradle1"]\\nmain = "a.B"        | [java.run]\\nmain = "a.B"
            a command            | c = [["a", "zqxgradle1"], ["b"]]                              | c = [ ["b"]]
            an inline table      | t = { a = "zqxgradle1", b = 1 }\\n                             | t = { b = 1 }\\n
            an inline table last | t = { b = 1, a = "zqxgradle1" }\\n                             | t = { b = 1 }\\n
            a repository's URL   | [java.repositories]\\nn = "https://h/zqxgradle1/"\\nm = "https://h/m" | [java.repositories]\\nm = "https://h/m"
            its table form       | [java.repositories]\\nn = { url = "https://h/zqxgradle1/", optional = true }\\nm = "https://h/m" | [java.repositories]\\nm = "https://h/m"
            a login in a URL     | [java.repositories]\\nn = "https://bob:zqxgradle1@h/m/"         | [java.repositories]\\nn = "https://h/m/"
            someone else's login | [java.publish]\\nrepository = "https://zqxeve:zqxother@h/m/"          | [java.publish]\\nrepository = "https://h/m/"
            a URL's own password | a = "zqxurl22"\\nb = 1                                          | b = 1
            an escaped value     | a = "zqxenv%2F66"\\nb = 1                                       | b = 1
            a header             | a = "Basic cm9iZXJ0OnpxeGdyYWRsZTE="\\nb = 1                    | b = 1
            a script             | a = '''\\nx\\ncurl zqxgradle1\\n'''\\nb = 1                       | b = 1
            a short one          | a = "x zq7x1k"\\nb = "azq7x1k"                                  | b = "azq7x1k"
            """)
    void a_secret_reaches_no_manifest(String place, String toml, String want) {
        String got = secrets.without(toml.replace("\\n", "\n"), "jk.toml", report);
        assertThat(got).isEqualTo(want.replace("\\n", "\n"));
        assertThat(Toml.parse(got).errors()).isEmpty();
        assertThat(report.build().issues()).hasSize(1);
        assertThat(report.build().issues().toString()).doesNotContain("zq", "bob");
    }

    @ParameterizedTest
    @CsvSource(quoteCharacter = '`', textBlock = """
            [java.test.env]\\nUSER = "robert"
            a = "verbose"
            a = "vimvimvim -Xmx1g"
            [java.dependencies]\\n"zqxgradle1" = "zqxgradle1:zqxgradle1:1"
            [project]\\nname = "zqxgradle1"
            a = 1979-05-27 # c
            """)
    void an_ordinary_value_is_imported(String toml) {
        String text = toml.replace("\\n", "\n");
        assertThat(secrets.without(text, "jk.toml", report)).isEqualTo(text);
        assertThat(report.build().issues()).isEmpty();
    }

    @Test
    void the_report_names_what_is_left_out_and_the_remedy() {
        secrets.without("[java.test.env]\nA = \"zqxgradle1\"\n", "app/jk.toml", report);
        secrets.without("[java.repositories]\nnexus = \"https://bob:pw@h/m/\"\n", "jk.toml", report);
        assertThat(report.build().issues().stream().map(ImportReport.Issue::message))
                .containsExactly(
                        "app/jk.toml: java.test.env.A is left out: it holds nexusPassword of gradle.properties,"
                                + " and jk.toml holds no secret",
                        "repository nexus is written without the login in its URL;"
                                + " `jk repo login nexus --url https://h/m/` stores one");
    }

    @Test
    void a_message_says_no_secret() {
        assertThat(secrets.shown("bad: zqxgradle1, https://a:b@h/x and zqxserver3; robert"))
                .isEqualTo("bad: ***, https://h/x and ***; robert");
    }

    @Test
    void a_repository_url_that_is_none_but_for_its_login() {
        assertThat(RepositoryUrls.read("corp", "https://bob:${nexus.pw}@h.example/m/", report))
                .isEqualTo(URI.create("https://h.example/m/"));
        assertThat(RepositoryUrls.read("none", "${nexus.url}/m", report)).isNull();
        assertThat(report.build().issues().stream().map(ImportReport.Issue::message))
                .containsExactly(
                        "repository corp at https://h.example/m/ is written without the login in its URL: ${nexus.pw} has no"
                                + " value here; `jk repo login corp --url https://h.example/m/` stores one",
                        "repository URL ${nexus.url}/m is not a valid URI; skipped: ${nexus.url} has no value here");
    }
}
