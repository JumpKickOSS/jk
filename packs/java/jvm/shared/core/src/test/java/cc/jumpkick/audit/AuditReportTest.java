// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.audit;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.audit.AuditReport.Finding;
import cc.jumpkick.audit.AuditReport.Severity;
import cc.jumpkick.model.BuildBlock;
import java.time.LocalDate;
import java.util.List;
import org.junit.jupiter.api.Test;

/** The ignore filter: which findings an {@code [audit] ignore} entry keeps out of the gate, and for how long. */
class AuditReportTest {

    private static final LocalDate TODAY = LocalDate.of(2026, 9, 11);

    private static Finding finding(String id, Severity severity) {
        return new Finding("g:a", "1.0", id, "summary of " + id, severity, null);
    }

    @Test
    void an_entry_naming_the_advisory_ignores_it_and_the_first_match_wins() {
        List<BuildBlock.AuditIgnore> ignores = List.of(
                new BuildBlock.AuditIgnore("GHSA-1", "first", null),
                new BuildBlock.AuditIgnore("GHSA-1", "second", null));
        Finding judged = finding("GHSA-1", Severity.HIGH).under(ignores, TODAY);
        assertThat(judged.ignored()).isTrue();
        assertThat(judged.ignore()).isEqualTo(new AuditReport.Ignore("first", null, false));
        assertThat(finding("GHSA-2", Severity.HIGH).under(ignores, TODAY).ignore())
                .isNull();
    }

    /**
     * OSV reports a Maven advisory under its GHSA id; an entry written for the CVE it aliases
     * covers it too, and keeps covering it after the finding moves through the wire.
     */
    @Test
    void an_entry_naming_an_alias_ignores_the_advisory() {
        Finding withAlias = new Finding("g:a", "1.0", "GHSA-xxxx", "s", Severity.HIGH, null, List.of("CVE-2026-1"));
        Finding judged =
                withAlias.under(List.of(new BuildBlock.AuditIgnore("cve-2026-1", "not reachable", null)), TODAY);
        assertThat(judged.ignored()).isTrue();
        assertThat(judged.aliases()).containsExactly("CVE-2026-1");
        assertThat(withAlias
                        .under(List.of(new BuildBlock.AuditIgnore("CVE-2026-2", "another", null)), TODAY)
                        .ignore())
                .isNull();
    }

    /** OSV spells the suffix in lower case; a hand-typed entry may not. */
    @Test
    void ids_match_case_insensitively() {
        Finding judged = finding("GHSA-abcd-efgh", Severity.HIGH)
                .under(List.of(new BuildBlock.AuditIgnore("ghsa-ABCD-efgh", "typed by hand", null)), TODAY);
        assertThat(judged.ignored()).isTrue();
    }

    @Test
    void a_dated_entry_ignores_through_its_last_day_and_expires_after_it() {
        List<BuildBlock.AuditIgnore> ignores =
                List.of(new BuildBlock.AuditIgnore("GHSA-1", "waiting on upstream", TODAY));
        Finding onTheDay = finding("GHSA-1", Severity.HIGH).under(ignores, TODAY);
        assertThat(onTheDay.ignored()).isTrue();
        assertThat(onTheDay.ignoreExpired()).isFalse();

        Finding dayAfter = finding("GHSA-1", Severity.HIGH).under(ignores, TODAY.plusDays(1));
        assertThat(dayAfter.ignored()).isFalse();
        assertThat(dayAfter.ignoreExpired()).isTrue();
        assertThat(dayAfter.ignore()).isEqualTo(new AuditReport.Ignore("waiting on upstream", TODAY, true));
    }

    /** An unclassifiable advisory fails closed unless an entry names it — then it is a decision, not a gap. */
    @Test
    void an_unknown_severity_gates_unless_ignored() {
        Finding unknown = finding("CVE-9", Severity.UNKNOWN);
        assertThat(new AuditReport(List.of(unknown)).blocking(Severity.CRITICAL))
                .containsExactly(unknown);
        Finding decided = unknown.withIgnore(new AuditReport.Ignore("vector-only advisory, reviewed", null, false));
        assertThat(new AuditReport(List.of(decided)).blocking(Severity.CRITICAL))
                .isEmpty();
    }
}
