// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.http.PhaseTrace;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.resolver.MemberSolves;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * One member's turn of a resolve ({@link Resolutions#resolve}): its member (null when it was not
 * read), and what its solve came to: its resolution, or the
 * diagnostic that took its place, and the warnings it said on the way (as diagnostics, in the
 * order said), and the tools another platform's rows go without. A build's answer can hold both a
 * resolution, which the lock records, and the diagnostic that refuses to build from it. Members solve together; their turns are taken in member order.
 */
record MemberTurn(
        String id,
        Members.@Nullable Member member,
        Resolutions.@Nullable Resolved resolved,
        @Nullable Map<String, Object> diagnostic,
        List<Map<String, Object>> warnings,
        List<String> leftOut) {

    /** A member's solve, as {@link Resolutions} runs it. */
    interface Solve {
        Resolutions.Resolved solve(LockAsk.Said said) throws Exception;
    }

    /**
     * What a member's solve is charged against the host's heap: its declared dependencies, as
     * {@link MemberSolves} charges a lock.
     */
    static long charge(Members.Member m) {
        int declared = 0;
        for (List<?> deps : m.build().dependencies().byScope().values()) declared += deps.size();
        return MemberSolves.BYTES_PER_MODULE * Math.max(1, declared);
    }

    /**
     * {@code m}'s turn: refused when a frozen resolve's lock does not cover it, else {@code solve}'s
     * answer, a failure said as its diagnostic.
     */
    static MemberTurn of(String id, Members.Member m, @Nullable Lockfile prior, String mode, Solve solve) {
        // A solve's parts run at once (each tool's closure on its own thread).
        List<Map<String, Object>> warnings = Collections.synchronizedList(new ArrayList<>());
        Consumer<String> warn = line -> {
            Map<String, Object> d = diagnostic(m, "warning", "java:lock", line);
            synchronized (warnings) {
                if (!warnings.contains(d)) warnings.add(d);
            }
        };
        try {
            if ("frozen".equals(mode) && prior == null) {
                return new MemberTurn(
                        id,
                        m,
                        null,
                        diagnostic(
                                m,
                                "error",
                                "java:lock",
                                FrozenCoverage.refusal(
                                        m.name(), FrozenCoverage.Gap.of("it has no entries for the member"))),
                        List.of(),
                        List.of());
            }
            long started = PhaseTrace.start();
            List<String> refused = new ArrayList<>();
            List<String> leftOut = new ArrayList<>();
            Resolutions.Resolved r = solve.solve(new LockAsk.Said(warn, refused::add, leftOut::add));
            PhaseTrace.mark("pack/resolve-member", started, "member", id, "mode", mode);
            Map<String, Object> refusal = refused.isEmpty() ? null : failed(m, refused.getFirst());
            return new MemberTurn(id, m, r, refusal, List.copyOf(warnings), leftOut);
        } catch (Exception e) {
            return new MemberTurn(id, m, null, failed(m, J.why(e)), List.copyOf(warnings), List.of());
        }
    }

    private static Map<String, Object> failed(Members.Member m, String why) {
        return diagnostic(m, "error", "java:resolve", "resolving " + m.name() + ": " + why);
    }

    private static Map<String, Object> diagnostic(Members.Member m, String severity, String code, String message) {
        return J.obj(
                "severity",
                severity,
                "code",
                code,
                "message",
                message,
                "location",
                J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString()));
    }

    /** Lists a member's classpaths' packages under {@code packages}, each file once and each member once. */
    static void list(Map<String, Map<String, Object>> packages, String id, List<List<Resolutions.Pkg>> listed) {
        for (List<Resolutions.Pkg> cp : listed) {
            for (Resolutions.Pkg k : cp) {
                Map<String, Object> rp = packages.computeIfAbsent(k.id() + "@" + k.version(), x -> {
                    Map<String, Object> o = J.obj("package", k.id(), "version", k.version(), "source", k.source());
                    o.put("files", new ArrayList<Object>());
                    o.put("members", new ArrayList<Object>());
                    return o;
                });
                @SuppressWarnings("unchecked")
                List<Object> files = (List<Object>) rp.get("files");
                Map<String, Object> f = J.obj(
                        "name",
                        k.file(),
                        "url",
                        k.url(),
                        "digest",
                        k.digest(),
                        "sizeBytes",
                        k.size() > 0 ? k.size() : null,
                        "realm",
                        k.realm(),
                        "mirrors",
                        Resolutions.mirrors(k.url()),
                        "unavailable",
                        k.unavailable());
                if (!files.contains(f)) files.add(f);
                @SuppressWarnings("unchecked")
                List<Object> mem = (List<Object>) rp.get("members");
                if (!mem.contains(id)) mem.add(id);
            }
        }
    }
}
