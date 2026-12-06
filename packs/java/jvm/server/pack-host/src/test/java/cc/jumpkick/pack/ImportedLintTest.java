// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The [java.lint] table an import leaves out when this pack does not build it. */
class ImportedLintTest {

    /** commons-text's import: [java.lint] between [java]'s keys and [java.manifest], an array over lines. */
    private static final String IMPORTED = """
            name     = "commons-text"
            version  = "1.15.0"

            [java]
            sources  = "always"

            [java.lint]
            checkstyle-version = "12.1.2"
            exclude = [
              "**/generated/**.java",
            ]
            spotbugs = true

            [java.lint.pmd]
            ruleset = "x.xml"

            [java.manifest]
            "Automatic-Module-Name" = "org.apache.commons.text"

            [java.dependencies]
            commons-lang3 = "3.20.0"
            """;

    @Test
    void lint_tables_go_and_every_other_table_stays() {
        assertThat(ImportedLint.without(IMPORTED)).isEqualTo("""
                name     = "commons-text"
                version  = "1.15.0"

                [java]
                sources  = "always"

                [java.manifest]
                "Automatic-Module-Name" = "org.apache.commons.text"

                [java.dependencies]
                commons-lang3 = "3.20.0"
                """);
    }

    /** Where jk's reading builds the table (a lint plugin installed), the import keeps it. */
    @Test
    void a_table_the_reading_accepts_stays(@TempDir Path dir) throws Exception {
        Path m = dir.resolve("jk.toml");
        Files.writeString(m, IMPORTED, StandardCharsets.UTF_8);
        List<String> issues = List.of(ImportedLint.IMPORTER_ROW + "; fail-on sets it");
        assertThat(ImportedLint.drop(List.of(m), issues, (path, text) -> false))
                .containsExactly(issues.getFirst(), ImportedLint.RUNS_UNDER_GUARD);
        assertThat(Files.readString(m, StandardCharsets.UTF_8)).isEqualTo(IMPORTED);
    }

    /** The line on where the table runs comes once, however many modules' rows the importer wrote. */
    @Test
    void the_report_says_once_that_lint_runs_under_guard(@TempDir Path dir) throws Exception {
        Path a = dir.resolve("a.toml");
        Path b = dir.resolve("b.toml");
        Files.writeString(a, IMPORTED, StandardCharsets.UTF_8);
        Files.writeString(b, IMPORTED, StandardCharsets.UTF_8);
        String row = ImportedLint.IMPORTER_ROW + "; fail-on sets it";
        assertThat(ImportedLint.drop(List.of(a, b), List.of(row, row), (path, text) -> false))
                .containsExactly(row, row, ImportedLint.RUNS_UNDER_GUARD);
        assertThat(ImportedLint.drop(List.of(), List.of("x not imported"), (path, text) -> false))
                .containsExactly("x not imported");
    }

    @Test
    void a_manifest_without_lint_is_unchanged() {
        String toml = "name = \"a\"\n\n[java.lint-config]\nx = 1\n\n[[java.repositories]]\nurl = \"https://e\"\n";
        assertThat(ImportedLint.without(toml)).isEqualTo(toml);
    }

    @Test
    void the_import_says_what_it_left_out_in_place_of_the_importers_row(@TempDir Path dir) throws Exception {
        Path m = dir.resolve("jk.toml");
        Files.writeString(m, IMPORTED, StandardCharsets.UTF_8);
        List<String> issues = ImportedLint.drop(
                List.of(m),
                List.of("maven-enforcer-plugin not imported", ImportedLint.IMPORTER_ROW + "; fail-on sets it"),
                (path, text) -> true);
        assertThat(Files.readString(m, StandardCharsets.UTF_8))
                .doesNotContain("[java.lint")
                .contains("[java.manifest]");
        assertThat(issues)
                .containsExactly(
                        "maven-enforcer-plugin not imported",
                        "lint plugins (Checkstyle, SpotBugs, PMD): [java.lint] not written; jk's lint plugin is not laid down"
                                + " beside the Java pack, and a build would refuse the table. Their configuration stays in"
                                + " the build file");
    }
}
