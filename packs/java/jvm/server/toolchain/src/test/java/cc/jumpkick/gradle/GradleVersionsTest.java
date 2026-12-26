// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** Gradle's version forms that are no version: none is written as an exact pin, and each is a row. */
class GradleVersionsTest {

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            value = {
                "1.+|[1,2)|dynamic",
                "1.2.+|[1.2,1.3)|dynamic",
                "+|latest|dynamic",
                "latest.release|latest|dynamic",
                "latest.integration|latest|dynamic",
                "1.0@aar|1.0|artifact type aar",
                "1.0!!|1.0|strict",
                "[1.0,2.0)!!1.5|1.5|strict"
            })
    void a_form_jk_has_not_is_written_as_what_it_means(String declared, String written, String said) {
        ImportReport.Builder report = ImportReport.builder();

        assertThat(GradleVersions.selector("g:a", declared, report)).isEqualTo(VersionSelector.parse(written));
        assertThat(report.build().issues())
                .extracting(ImportReport.Issue::message)
                .singleElement()
                .asString()
                .startsWith("g:a")
                .contains(said);
    }

    @Test
    void a_version_is_a_pin_and_no_row() {
        ImportReport.Builder report = ImportReport.builder();

        assertThat(GradleVersions.selector("g:a", "33.7.1-jre", report)).isEqualTo(VersionSelector.parse("33.7.1-jre"));
        assertThat(report.build().issues()).isEmpty();
    }

    @Test
    void the_script_scanner_reads_them_so() {
        GradleImporter.Result result = GradleImporter.importFromString("""
                plugins { java }
                dependencies {
                    implementation("org.demo:one:1.+")
                    implementation("org.demo:two:latest.release")
                    implementation("org.demo:three:1.0@aar")
                    implementation("org.demo:four:1.0!!")
                    implementation("org.demo:five:1.0:linux@zip")
                }
                """, "app");

        List<Dependency> main = result.jkBuild().dependencies().of(Scope.MAIN);
        assertThat(main).extracting(d -> d.version().raw()).containsExactly("[1,2)", "latest", "1.0", "1.0", "1.0");
        assertThat(main.get(4).classifier()).isEqualTo("linux");
        assertThat(result.report().issues())
                .extracting(ImportReport.Issue::message)
                .anyMatch(m -> m.startsWith("org.demo:one 1.+ is dynamic"))
                .anyMatch(m -> m.startsWith("org.demo:two latest.release is dynamic"))
                .anyMatch(m -> m.startsWith("org.demo:three: artifact type aar"))
                .anyMatch(m -> m.startsWith("org.demo:four 1.0!! is strict"))
                .anyMatch(m -> m.startsWith("org.demo:five: artifact type zip"));
    }
}
