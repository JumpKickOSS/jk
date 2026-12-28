// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** record-builder is on Jupiter 5.5.2, whose Platform has none of the listeners jk's runner is written to. */
class ImportedJUnitTest {

    @ParameterizedTest
    @CsvSource({
        "org.junit.jupiter:junit-jupiter, 5.5.2, true",
        "org.junit.jupiter:junit-jupiter-engine, 5.7.2, true",
        "org.junit.platform:junit-platform-launcher, 1.7.2, true",
        "org.junit.jupiter:junit-jupiter, 5.8.0, false",
        "org.junit.jupiter:junit-jupiter, 6.1.3, false",
        "org.junit.platform:junit-platform-launcher, 1.8.0, false",
        "junit:junit, 4.13.2, false",
        "'org.junit.jupiter:junit-jupiter', '[5,6)', false"
    })
    void a_junit_older_than_the_runner_is_a_row(String module, String version, boolean said) {
        ImportReport.Builder report = ImportReport.builder();
        ImportedJUnit.tooOld(
                Map.of(Scope.TEST, List.of(Dependency.of("j", module, VersionSelector.parse(version)))),
                Map.of(),
                report);
        assertThat(report.build().issues())
                .extracting(ImportReport.Issue::message)
                .hasSize(said ? 1 : 0)
                .allMatch(m -> m.equals(module + " " + version
                        + ": jk test needs JUnit Jupiter 5.8 or later; raise it before the tests can run"));
    }

    /** A dependency a BOM manages has no version of its own to judge: the resolved one is, or the BOM's. */
    @ParameterizedTest
    @CsvSource({
        "'', '', ''",
        "6.1.3, '', ''",
        "5.7.2, '', 5.7.2",
        "'', 5.10.0, ''",
        "'', 5.6.0, 5.6.0",
        "5.10.0, 5.6.0, ''"
    })
    void a_managed_junit_is_judged_by_the_version_it_is_managed_at(String resolved, String bom, String said) {
        String module = "org.junit.jupiter:junit-jupiter";
        Map<Scope, List<Dependency>> deps = new EnumMap<>(Scope.class);
        deps.put(Scope.TEST, List.of(Dependency.platformManaged("junit-jupiter", module)));
        if (!bom.isEmpty()) {
            deps.put(
                    Scope.PLATFORM,
                    List.of(Dependency.of("junit-bom", "org.junit:junit-bom", VersionSelector.parse(bom))));
        }
        ImportReport.Builder report = ImportReport.builder();
        ImportedJUnit.tooOld(deps, resolved.isEmpty() ? Map.of() : Map.of(module, resolved), report);
        assertThat(report.build().issues())
                .extracting(ImportReport.Issue::message)
                .hasSize(said.isEmpty() ? 0 : 1)
                .allMatch(m -> m.startsWith(module + " " + said + ": jk test needs JUnit Jupiter"));
    }
}
