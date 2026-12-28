// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DenyPolicy;
import cc.jumpkick.model.Scope;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.LocalDate;
import java.time.ZoneId;
import java.util.ArrayList;
import java.util.EnumSet;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * The quality lanes' plans: {@code jk audit} (the locked packages against an advisory database,
 * jk's {@code OsvAuditor}) and {@code jk deny} (the locked packages against {@code [java.deny]},
 * jk's {@code PolicyChecker}). Each plans actions on the {@code javac} worker, run by {@link
 * QualityOps}; their findings are diagnostics carrying jkd's neutral finding shape ({@code
 * protocol.Finding}: kind, id, package, version, severity, ignore) in {@code data}.
 */
final class Quality {

    private Quality() {}

    static final String KIND_AUDIT = "java:audit";
    static final String KIND_DENY = "java:deny";

    /** The verbs this class plans whole (no compile is needed: they read the lock). */
    static final Set<String> LOCK_VERBS = Set.of("audit", "deny");

    /** One member as these plans read it: its model and the lock rows it resolved to. */
    record Locked(Members.Member m, Lockfile lock) {}

    /**
     * {@code jk audit}: one action over the union of every member's locked packages (one batch
     * query), with every member's {@code [audit] ignore} entries. Never cached: the database moves.
     */
    static List<Object> audit(List<Locked> members, Map<String, Object> request, String code) {
        if (members.isEmpty()) return List.of();
        Map<String, Lockfile.Artifact> rows = new LinkedHashMap<>();
        List<Object> ignores = new ArrayList<>();
        Set<String> seenIgnores = new HashSet<>();
        Lockfile base = members.getFirst().lock();
        for (Locked l : members) {
            for (Lockfile.Artifact a : l.lock().artifacts()) {
                // One question for a release, asked for every class path of every member that has it.
                rows.merge(a.moduleGroup() + ":" + a.moduleArtifact() + ":" + a.version(), a, Quality::withScopesOf);
            }
            for (BuildBlock.AuditIgnore i : l.m().build().build().auditIgnores()) {
                if (!seenIgnores.add(i.id())) continue;
                ignores.add(J.obj(
                        "id",
                        i.id(),
                        "reason",
                        i.reason(),
                        "until",
                        i.until() == null ? null : i.until().toString()));
            }
        }
        Map<String, Object> lock = lockData(base.withArtifacts(new ArrayList<>(rows.values())));
        Map<String, Object> audit = J.map(request, "audit");
        String severity = J.str(audit, "severity", "low");
        String source = J.str(audit, "source");
        String vex = J.str(audit, "vex");
        Members.Member owner = members.getFirst().m();
        return List.of(J.obj(
                "id",
                "java:audit",
                "member",
                owner.id(),
                "kind",
                KIND_AUDIT,
                "label",
                "audit " + rows.size() + " packages",
                "stage",
                "check",
                "inputs",
                J.list(),
                "outputs",
                J.list(),
                "key",
                Planner.key(code, "op", "audit", "lock", LockSection.digest(lock), "severity", severity),
                "cacheable",
                false,
                "run",
                worker(J.obj(
                        "op",
                        "audit",
                        "lock",
                        lock,
                        "ignores",
                        ignores,
                        "severity",
                        severity,
                        "source",
                        source,
                        "vex",
                        vex,
                        "product",
                        owner.group() + ":" + owner.name() + ":" + owner.version(),
                        "today",
                        today(request)))));
    }

    private static Lockfile.Artifact withScopesOf(Lockfile.Artifact row, Lockfile.Artifact other) {
        Set<Scope> scopes = EnumSet.copyOf(row.scopes());
        return scopes.addAll(other.scopes()) ? row.withScopes(List.copyOf(scopes)) : row;
    }

    /** {@code jk deny}: one action per member that declares a policy, keyed on its rows and policy. */
    static List<Object> deny(List<Locked> members, String code) {
        List<Object> out = new ArrayList<>();
        for (Locked l : members) {
            Members.Member m = l.m();
            DenyPolicy p = JkBuildParser.denyPolicy(m.dir().resolve(ManifestNames.MANIFEST));
            Map<String, Object> lock = lockData(l.lock());
            out.add(J.obj(
                    "id",
                    Planner.prefix(m) + KIND_DENY,
                    "member",
                    m.id(),
                    "kind",
                    KIND_DENY,
                    "label",
                    "deny",
                    "stage",
                    "check",
                    "inputs",
                    J.list(),
                    "outputs",
                    J.list(),
                    "key",
                    Planner.key(
                            code,
                            "op",
                            "deny",
                            "lock",
                            LockSection.digest(lock),
                            "policy",
                            String.join("\u0000", p.deniedSources()) + "\u0001"
                                    + String.join("\u0000", p.deniedLicenses()) + "\u0001"
                                    + String.join("\u0000", p.allowedLicenses())),
                    "run",
                    worker(J.obj(
                            "op",
                            "deny",
                            "member",
                            m.name(),
                            "lock",
                            lock,
                            "deniedSources",
                            p.deniedSources(),
                            "deniedLicenses",
                            p.deniedLicenses(),
                            "allowedLicenses",
                            p.allowedLicenses()))));
        }
        return out;
    }

    static final String KIND_GUARD = "java:guard";

    /** The guard's diagnostics report: what a replay says again. */
    static final String GUARD_DIAGNOSTICS = "guard-diagnostics.jsonl";

    /** A member the guard verb planned, with the actions its plan holds (its compile among them). */
    record Planned(Members.Member m, List<Object> actions) {}

    /**
     * {@code jk guard}: one action for jkd's workspace root when it holds a {@code jk-guards.toml}, after every member's compile, run by {@link GuardRun}. Its
     * inputs are each member's classes, the classpath its compile read and the sources generated for it, by member; its spec holds
     * the digest of every manifest under the root, and the lock its rules read
     * ({@link GuardLock}). A front-end member under the root (the node
     * pack's) is a module of the guard's model, as under jk's engine: its manifest and its edges, no
     * classes. {@code later} is this pack's members jkd plans in a later call (PlanParams.later): the
     * guard sees no part of them, and says so. Keyed on that spec (its digest), the inputs and the
     * caller's {@code CI}; what the lanes read beyond them (the tree's files and listings, the
     * baseline) the run reports ({@link GuardRun#reads}), and jkd keys the result over those reads
     * as they are, so a second run over the same tree replays it with no worker. Its diagnostics go
     * to a report, which a replay says again. The facts indexes and the lane verdicts live in its
     * state.
     */
    static List<Object> guard(
            List<Planned> planned,
            Map<String, Members.Member> all,
            List<Path> frontEnds,
            List<String> later,
            Path workspaceRoot,
            Map<String, Object> request,
            String code,
            List<Object> diags,
            Resolutions resolutions,
            Planner.Picked picked)
            throws Exception {
        Map<Path, List<Planned>> byRoot = new LinkedHashMap<>();
        if (!planned.isEmpty()) byRoot.put(workspaceRoot.toAbsolutePath().normalize(), new ArrayList<>(planned));
        List<Object> out = new ArrayList<>();
        for (Map.Entry<Path, List<Planned>> e : byRoot.entrySet()) {
            Path root = e.getKey();
            Map<String, Object> ask = J.map(request, "guard");
            boolean asksOnly =
                    J.bool(ask, "explain") || !J.str(ask, "schema", "").isBlank();
            if (!asksOnly) warnSuites(e.getValue(), diags);
            if (!Files.isRegularFile(GuardsPresence.rulesFile(root)) && !asksOnly) {
                diags.add(J.obj(
                        "severity", "info",
                        "code", "guard:none",
                        "message", "no jk-guards.toml in " + root + ": no guard to run"));
                continue;
            }
            Map<String, Object> manifests = new TreeMap<>();
            for (Members.Member m : all.values()) {
                Path dir = m.dir().toAbsolutePath().normalize();
                if (!dir.startsWith(root)) continue;
                Path toml = dir.resolve(ManifestNames.MANIFEST);
                manifest(toml, manifests, picked);
            }
            List<Path> frontEndsHere = new ArrayList<>();
            for (Path dir : frontEnds) {
                if (!dir.startsWith(root) || dir.equals(root)) continue;
                frontEndsHere.add(dir);
                Path toml = dir.resolve(ManifestNames.MANIFEST);
                manifest(toml, manifests, picked);
            }
            warnPartial(root, later, all, diags);
            Path rootToml = root.resolve(ManifestNames.MANIFEST);
            manifest(rootToml, manifests, picked);
            List<Object> inputs = new ArrayList<>();
            List<Object> modules = new ArrayList<>();
            Members.Member owner = e.getValue().getFirst().m();
            for (Planned p : e.getValue()) {
                Members.Member m = p.m();
                if (m.dir().toAbsolutePath().normalize().equals(root)) owner = m;
                String rel = relative(root, m.dir().toAbsolutePath().normalize());
                modules.add(J.obj(
                        "rel", rel, "dir", m.dir().toAbsolutePath().normalize().toString()));
                String compile = Planner.prefix(m) + "java:compile";
                for (Object o : p.actions()) {
                    @SuppressWarnings("unchecked")
                    Map<String, Object> a = (Map<String, Object>) o;
                    if (!compile.equals(J.str(a, "id"))) continue;
                    inputs.add(J.obj("role", "classes:" + rel, "action", compile, "output", "classes"));
                    inputs.addAll(generated(a, p.actions(), rel));
                    for (Map<String, Object> in : J.maps(a, "inputs")) {
                        if (!"classpath".equals(J.str(in, "role"))) continue;
                        Map<String, Object> copy = new LinkedHashMap<>(in);
                        copy.put("role", "classpath:" + rel);
                        // The guard reads whole classes, never a compile's interface view.
                        copy.remove("interface");
                        copy.remove("name");
                        inputs.add(copy);
                    }
                }
            }
            for (Path dir : frontEndsHere) modules.add(J.obj("rel", relative(root, dir), "dir", dir.toString()));
            boolean freeze = J.bool(ask, "freeze");
            Map<String, Object> spec = J.obj(
                    "op",
                    "guard",
                    "root",
                    root.toString(),
                    "modules",
                    modules,
                    "manifests",
                    manifests,
                    "lock",
                    GuardLock.data(root, relative(workspaceRoot, root), owner, all, resolutions, diags),
                    "guard",
                    ask,
                    // What a kept lane verdict stands on beside the tree (GuardVerdicts.worldKey).
                    "code",
                    code,
                    // A release takes no snapshot of a local install (DependEvaluator).
                    "release",
                    J.bool(request, "release"));
            // CI decides who may take a local install's snapshot (DependEvaluator), so it is keyed.
            inputs.add(J.obj("role", "env", "env", "CI"));
            out.add(J.obj(
                    "id",
                    Planner.prefix(owner) + KIND_GUARD,
                    "member",
                    owner.id(),
                    "kind",
                    KIND_GUARD,
                    "label",
                    asksOnly ? "guard explain" : freeze ? "guard freeze" : "guards",
                    "stage",
                    "check",
                    "inputs",
                    inputs,
                    "outputs",
                    J.list(J.obj("name", "diagnostics", "path", GUARD_DIAGNOSTICS, "kind", "file")),
                    "key",
                    Planner.key(
                            code,
                            "op",
                            "guard",
                            "root",
                            root.toString(),
                            "spec",
                            Hashing.sha256Hex(MiniJson.write(spec))),
                    // A judgement is cached over what it read (GuardRun.reads): the spec, the
                    // classes and classpath above, then the tree's files and listings its run
                    // reports. explain and freeze (which writes the baseline) always run.
                    "cacheable",
                    !asksOnly && !freeze,
                    "state",
                    true,
                    "run",
                    worker(spec),
                    "reports",
                    J.list(J.obj("output", "diagnostics", "format", Planner.DIAGNOSTICS_FORMAT))));
        }
        return out;
    }

    /**
     * The directories of sources the build generated for the main compile {@code compile}, as inputs
     * of the member {@code rel}'s guard: what plugin steps, templates and KSP wrote of Java, which the
     * compile reads, the Kotlin KSP wrote, which the Kotlin compile ahead of it does, and what
     * annotation processors wrote in the compile itself.
     */
    static List<Object> generated(Map<String, Object> compile, List<Object> actions, String rel) {
        List<Map<String, Object>> found = new ArrayList<>();
        found.add(J.obj("action", J.str(compile, "id"), "output", MemberActions.PROCESSED));
        Set<String> ahead = new HashSet<>();
        for (Map<String, Object> in : J.maps(compile, "inputs")) {
            if (Plugins.ROLE_GENERATED_SOURCES.equals(J.str(in, "role"))) found.add(in);
            if (Langs.ROLE_CLASSES.equals(J.str(in, "role"))) ahead.add(J.str(in, "action", ""));
        }
        for (Object o : actions) {
            @SuppressWarnings("unchecked")
            Map<String, Object> a = (Map<String, Object>) o;
            if (!ahead.contains(J.str(a, "id", ""))) continue;
            for (Map<String, Object> in : J.maps(a, "inputs")) {
                if (Langs.ROLE_KSP_KOTLIN.equals(J.str(in, "role"))) found.add(in);
            }
        }
        List<Object> out = new ArrayList<>();
        for (Map<String, Object> in : found) {
            Map<String, Object> copy = new LinkedHashMap<>(in);
            copy.put("role", GuardRun.GENERATED + rel);
            copy.remove("name");
            out.add(copy);
        }
        return out;
    }

    /** {@code toml}'s digest into {@code manifests} when it is there, and reported as read either way. */
    private static void manifest(Path toml, Map<String, Object> manifests, Planner.Picked picked) throws IOException {
        if (!Files.isRegularFile(toml)) {
            picked.readFiles.add(toml.toString());
            return;
        }
        String digest = digest(toml);
        manifests.put(toml.toString(), digest);
        picked.read(toml, digest);
    }

    private static String digest(Path file) throws IOException {
        return Hashing.sha256Hex(Files.readString(file, StandardCharsets.UTF_8));
    }

    /** A warning when {@code later} (PlanParams.later) holds members under {@code root}: the guard does not see them. */
    private static void warnPartial(
            Path root, List<String> later, Map<String, Members.Member> all, List<Object> diags) {
        List<String> unseen = new ArrayList<>();
        for (String id : later) {
            Members.Member m = all.get(id);
            if (m != null && m.dir().toAbsolutePath().normalize().startsWith(root)) unseen.add(id);
        }
        if (unseen.isEmpty()) return;
        diags.add(J.obj(
                "severity",
                "warning",
                "code",
                "java:guard-partial",
                "message",
                "the guard over " + root + " sees part of the workspace: " + String.join(", ", unseen)
                        + " depend on another pack's members that depend on this pack's, so jkd plans"
                        + " them later and the workspace rules do not see them"));
    }

    /**
     * A warning naming the members of {@code planned} with guard tests ({@code src/guard/java}):
     * nothing here runs them, so a guard run says nothing about what they check.
     */
    static void warnSuites(List<Planned> planned, List<Object> diags) {
        Map<String, List<String>> with = new LinkedHashMap<>();
        for (Planned p : planned) {
            boolean simple = p.m().simpleLayout();
            if (!TestSuites.hasGuardSuite(p.m().dir(), simple)) continue;
            with.computeIfAbsent(simple ? "guard/src" : "src/guard", d -> new ArrayList<>())
                    .add(p.m().project().name());
        }
        if (with.isEmpty()) return;
        List<String> where = new ArrayList<>();
        with.forEach((dir, names) -> where.add(dir + " of " + String.join(", ", names)));
        diags.add(J.obj(
                "severity",
                "warning",
                "code",
                "java:guards-not-run",
                "message",
                "guard tests were not run: jk runs no @Guard method (" + String.join("; ", where)
                        + "). Move each rule to jk-guards.toml, or to an ordinary test"));
    }

    /** One lock as a worker's spec holds it, which {@link #lock} reads back. */
    private static Map<String, Object> lockData(Lockfile lock) {
        return LockSection.of(Map.of("", lock));
    }

    /** The lock of a worker's spec. */
    static Lockfile lock(Map<String, Object> spec) {
        Lockfile lock = LockSection.members(J.map(spec, "lock")).get("");
        if (lock == null) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "the spec holds no lock");
        return lock;
    }

    /** The date ignore entries are judged on: the request's (tests), else the host's today. */
    private static String today(Map<String, Object> request) {
        @Nullable String t = J.str(J.map(request, "audit"), "today");
        return t != null && !t.isBlank()
                ? t
                : LocalDate.ofInstant(Clock.SYSTEM.instant(), ZoneId.systemDefault())
                        .toString();
    }

    static Map<String, Object> worker(Map<String, Object> spec) {
        return J.obj("worker", J.obj("pool", PackWorkerMain.POOL_JAVAC, "spec", spec));
    }

    static String relative(Path root, Path p) {
        String r = root.relativize(p).toString().replace('\\', '/');
        return r.isEmpty() ? "." : r;
    }
}
