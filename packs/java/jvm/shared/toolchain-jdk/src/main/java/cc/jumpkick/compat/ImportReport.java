// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import java.util.ArrayList;
import java.util.List;

/**
 * Maven/Gradle import diagnostics: {@code WARNING} for best-effort mappings, {@code ERROR} for
 * skipped/stubbed constructs. Renders as {@code jk-import-report.md}.
 */
public final class ImportReport {

    public enum Severity {
        WARNING,
        ERROR
    }

    public record Issue(Severity severity, String message) {}

    private final List<Issue> issues;

    private ImportReport(List<Issue> issues) {
        this.issues = List.copyOf(issues);
    }

    public List<Issue> issues() {
        return issues;
    }

    public boolean isEmpty() {
        return issues.isEmpty();
    }

    public boolean hasErrors() {
        return issues.stream().anyMatch(i -> i.severity() == Severity.ERROR);
    }

    /** Renders the report as Markdown, suitable for writing to {@code jk-import-report.md}. */
    public String renderMarkdown(String sourceFile) {
        StringBuilder sb = new StringBuilder();
        sb.append("# jk import report\n\n");
        sb.append("Source: `").append(sourceFile).append("`\n\n");
        if (issues.isEmpty()) {
            sb.append("Import was lossless — no warnings.\n");
            return sb.toString();
        }
        List<Issue> warnings =
                issues.stream().filter(i -> i.severity() == Severity.WARNING).toList();
        List<Issue> errors =
                issues.stream().filter(i -> i.severity() == Severity.ERROR).toList();
        if (!errors.isEmpty()) {
            sb.append("## Tier 3 — not imported\n\n");
            sb.append("These constructs have no jk equivalent and were skipped or stubbed.\n\n");
            for (Issue e : errors) {
                sb.append("- ").append(e.message()).append('\n');
            }
            sb.append('\n');
        }
        if (!warnings.isEmpty()) {
            sb.append("## Tier 2 — imported with best-effort\n\n");
            sb.append("These were mapped but you should review the result.\n\n");
            for (Issue w : warnings) {
                sb.append("- ").append(w.message()).append('\n');
            }
            sb.append('\n');
        }
        return sb.toString();
    }

    public static Builder builder() {
        return new Builder();
    }

    public static final class Builder {
        private final List<Issue> issues = new ArrayList<>();

        public Builder warning(String message) {
            issues.add(new Issue(Severity.WARNING, message));
            return this;
        }

        public Builder error(String message) {
            issues.add(new Issue(Severity.ERROR, message));
            return this;
        }

        /** Adds an issue as it stands. */
        public Builder add(Issue issue) {
            issues.add(issue);
            return this;
        }

        /** A warning placed at {@code index}: a line that belongs before the rows added since. */
        public Builder insertWarning(int index, String message) {
            issues.add(Math.min(Math.max(index, 0), issues.size()), new Issue(Severity.WARNING, message));
            return this;
        }

        /** How many issues are listed so far. */
        public int size() {
            return issues.size();
        }

        public ImportReport build() {
            return new ImportReport(issues);
        }
    }
}
