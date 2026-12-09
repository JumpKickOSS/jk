// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.audit.AuditReport;
import cc.jumpkick.compile.AuditVex;
import cc.jumpkick.compile.CycloneDxSbom;
import cc.jumpkick.deny.PolicyChecker;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DenyPolicy;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.plugin.audit.OsvAuditor;
import cc.jumpkick.plugin.audit.OsvClient;
import java.net.URI;
import java.nio.file.Path;
import java.time.LocalDate;
import java.time.ZoneId;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import org.jspecify.annotations.Nullable;

/**
 * The quality lanes' worker ops ({@link Quality} plans them): {@code audit} runs jk's {@link
 * OsvAuditor} over the locked packages and judges each finding under the {@code [audit] ignore}
 * entries and the severity threshold as jk's {@code AuditCommand} does; {@code deny} runs jk's
 * {@link PolicyChecker}. Each finding is a diagnostic whose {@code data} is jkd's neutral finding.
 */
final class QualityOps {

    private QualityOps() {}

    static final Set<String> OPS = Set.of("audit", "deny", "guard", "coverage");

    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, String op, Map<String, Object> spec) throws Exception {
        return switch (op) {
            case "audit" -> audit(x, spec);
            case "deny" -> deny(x, spec);
            case "guard" -> GuardRun.run(x, spec);
            case "coverage" -> Coverage.report(x, spec);
            default -> throw new Rpc.Failure(Rpc.INVALID_PARAMS, "quality: unknown op " + op);
        };
    }

    // ---- audit -----------------------------------------------------------------------------

    private static PackWorkerMain.Outcome audit(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Lockfile lock = LockfileReader.parse(J.str(spec, "lock", ""));
        AuditReport.Severity threshold = AuditReport.Severity.parse(J.str(spec, "severity", "low"));
        LocalDate today = LocalDate.parse(J.str(
                spec,
                "today",
                LocalDate.ofInstant(Clock.SYSTEM.instant(), ZoneId.systemDefault())
                        .toString()));
        List<BuildBlock.AuditIgnore> ignores = new ArrayList<>();
        for (Map<String, Object> i : J.maps(spec, "ignores")) {
            String until = J.str(i, "until");
            ignores.add(new BuildBlock.AuditIgnore(
                    J.str(i, "id", ""), J.str(i, "reason", ""), until == null ? null : LocalDate.parse(until)));
        }
        URI batch = OsvClient.DEFAULT_BATCH;
        URI vulns = OsvClient.DEFAULT_VULNS;
        String source = J.str(spec, "source");
        if (source != null && !source.isBlank()) {
            String base = source.endsWith("/") ? source.substring(0, source.length() - 1) : source;
            batch = URI.create(base + "/v1/querybatch");
            vulns = URI.create(base + "/v1/vulns/");
        }
        OsvClient client = new OsvClient(batch, vulns, JkdHttp.http(), CacheTree.OSV_VULNS.under(JkDirs.cache()));
        AuditReport raw = new OsvAuditor(client).audit(lock);
        List<AuditReport.Finding> judged = new ArrayList<>();
        for (AuditReport.Finding f : raw.findings()) judged.add(f.under(ignores, today));
        AuditReport report = new AuditReport(judged);
        List<AuditReport.Finding> blocking = report.blocking(threshold);
        for (AuditReport.Finding f : report.findings()) {
            boolean blocks = blocking.contains(f);
            String severity = blocks ? "error" : f.ignored() ? "info" : "warning";
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    severity,
                                    "code",
                                    "audit",
                                    "message",
                                    auditLine(f),
                                    "data",
                                    findingData(f))));
        }
        String vex = J.str(spec, "vex");
        if (vex != null && !vex.isBlank()) {
            // jk's OpenVEX document (AuditVex): the product is the member that owns the audit.
            String[] gav = J.str(spec, "product", "::").split(":", -1);
            String doc = AuditVex.write(
                    "urn:uuid:" + UUID.randomUUID(),
                    CycloneDxSbom.purl(gav[0], gav[1], gav.length > 2 ? gav[2] : ""),
                    "jk " + PackHostMain.VERSION,
                    Clock.SYSTEM.instant(),
                    report.findings(),
                    lock);
            AtomicWrites.replace(Path.of(vex), doc);
        }
        int packages = (int) lock.artifacts().stream()
                .map(a -> a.moduleGroup() + ":" + a.moduleArtifact() + ":" + a.version())
                .distinct()
                .count();
        summary(x, "audit", auditSummary(packages, report, blocking, threshold));
        return blocking.isEmpty()
                ? new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0)
                : new PackWorkerMain.Outcome("failed", 1, List.of(), blocking.size());
    }

    /** One finding as jk's report lists it: {@code SEV g:a:v ID summary, fixed in X, ignored (…)}. */
    static String auditLine(AuditReport.Finding f) {
        StringBuilder b = new StringBuilder();
        b.append(f.severity().name()).append(' ').append(f.module()).append(':').append(f.version());
        b.append(" — ").append(f.vulnId());
        if (!f.summary().isBlank()) b.append(" — ").append(f.summary());
        if (f.fixedIn() != null) b.append(" — fixed in ").append(f.fixedIn());
        AuditReport.Ignore ig = f.ignore();
        if (ig != null) {
            b.append(ig.expired() ? " — ignore expired (" : " — ignored (").append(ig.reason());
            if (ig.until() != null) b.append(", until ").append(ig.until());
            b.append(')');
        }
        return b.toString();
    }

    static String auditSummary(
            int packages, AuditReport report, List<AuditReport.Finding> blocking, AuditReport.Severity threshold) {
        if (report.isEmpty()) return "audit: " + packages + " packages, no known vulnerabilities";
        long ignored =
                report.findings().stream().filter(AuditReport.Finding::ignored).count();
        StringBuilder b = new StringBuilder(
                "audit: " + packages + " packages, " + report.findings().size() + " findings");
        if (ignored > 0) b.append(" (").append(ignored).append(" ignored)");
        if (!blocking.isEmpty())
            b.append("; ")
                    .append(blocking.size())
                    .append(" at or above ")
                    .append(threshold.name().toLowerCase(Locale.ROOT));
        return b.toString();
    }

    /** jkd's neutral finding ({@code protocol.Finding}) for an advisory. */
    static Map<String, Object> findingData(AuditReport.Finding f) {
        AuditReport.Ignore ig = f.ignore();
        return J.obj(
                "kind",
                "advisory",
                "id",
                f.vulnId(),
                "package",
                f.module(),
                "version",
                f.version(),
                "severity",
                f.severity().name().toLowerCase(Locale.ROOT),
                "summary",
                f.summary().isBlank() ? null : f.summary(),
                "fixedIn",
                f.fixedIn(),
                "aliases",
                f.aliases().isEmpty() ? null : f.aliases(),
                "ignored",
                f.ignored() ? true : null,
                "reason",
                ig == null ? null : ig.reason(),
                "until",
                ig == null || ig.until() == null ? null : ig.until().toString(),
                "ignoreExpired",
                f.ignoreExpired() ? true : null);
    }

    /**
     * A lane's one-line account: the step's label, and a notice, the answer of the verb the
     * person ran, which every output mode prints (a label shows only on a live terminal; an info
     * is context a person's terminal leaves out).
     */
    static void summary(PackWorkerMain.Exec x, String code, String text) {
        x.event("label", J.obj("text", text));
        x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "notice", "code", code, "message", text)));
    }

    // ---- deny ------------------------------------------------------------------------------

    private static PackWorkerMain.Outcome deny(PackWorkerMain.Exec x, Map<String, Object> spec) {
        Lockfile lock = LockfileReader.parse(J.str(spec, "lock", ""));
        DenyPolicy policy = new DenyPolicy(
                J.strs(spec, "deniedSources"),
                J.strs(spec, "deniedLicenses"),
                J.strs(spec, "allowedLicenses"),
                DenyPolicy.permissive().yanked());
        List<PolicyChecker.Violation> violations = new PolicyChecker(policy).check(lock);
        for (PolicyChecker.Violation v : violations) {
            String ga = PackageId.parse(v.module()).ga();
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    "error",
                                    "code",
                                    "deny",
                                    "message",
                                    ga + ":" + v.version() + " — " + v.reason(),
                                    "data",
                                    J.obj(
                                            "kind",
                                            "policy",
                                            "package",
                                            ga,
                                            "version",
                                            v.version(),
                                            "summary",
                                            v.reason()))));
        }
        int checked = (int) lock.artifacts().stream()
                .map(a -> a.moduleGroup() + ":" + a.moduleArtifact() + ":" + a.version())
                .distinct()
                .count();
        @Nullable String member = J.str(spec, "member");
        summary(
                x,
                "deny",
                (member == null ? "" : member + ": ") + "deny: " + checked + " packages checked, "
                        + (violations.isEmpty() ? "no violations" : violations.size() + " violations"));
        return violations.isEmpty()
                ? new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0)
                : new PackWorkerMain.Outcome("failed", 1, List.of(), violations.size());
    }
}
