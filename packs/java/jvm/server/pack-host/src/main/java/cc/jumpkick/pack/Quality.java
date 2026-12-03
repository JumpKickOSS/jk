// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.LockfileWriter;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DenyPolicy;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.LocalDate;
import java.time.ZoneId;
import java.util.ArrayList;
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
                rows.putIfAbsent(a.moduleGroup() + ":" + a.moduleArtifact() + ":" + a.version(), a);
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
        String lockText = LockfileWriter.render(base.withArtifacts(new ArrayList<>(rows.values())));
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
                Planner.key(code, "op", "audit", "lock", Hashing.sha256Hex(lockText), "severity", severity),
                "cacheable",
                false,
                "run",
                worker(J.obj(
                        "op",
                        "audit",
                        "lock",
                        lockText,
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

    /** {@code jk deny}: one action per member that declares a policy, keyed on its rows and policy. */
    static List<Object> deny(List<Locked> members, String code) {
        List<Object> out = new ArrayList<>();
        for (Locked l : members) {
            Members.Member m = l.m();
            DenyPolicy p = JkBuildParser.denyPolicy(m.dir().resolve(ManifestNames.MANIFEST));
            String lockText = LockfileWriter.render(l.lock());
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
                            Hashing.sha256Hex(lockText),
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
                            lockText,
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
     * {@code jk guard}: one action per guard root (a jk workspace's root, else jkd's workspace root)
     * that holds a {@code jk-guards.toml}, after every member's compile, run by {@link GuardRun}. Its
     * inputs are each member's classes and the classpath its compile read, by member; its spec holds
     * every manifest under the root as jk's flat text, and the lock as jk's {@code jk-lock.toml}
     * ({@link #lockView}) where the file on disk is jkd's. A front-end member under the root (the node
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
            Resolutions resolutions)
            throws Exception {
        Map<Path, List<Planned>> byRoot = new LinkedHashMap<>();
        for (Planned p : planned) {
            Path root = p.m().javaWorkspace() ? p.m().javaRoot() : workspaceRoot;
            byRoot.computeIfAbsent(root.toAbsolutePath().normalize(), k -> new ArrayList<>())
                    .add(p);
        }
        List<Object> out = new ArrayList<>();
        for (Map.Entry<Path, List<Planned>> e : byRoot.entrySet()) {
            Path root = e.getKey();
            Map<String, Object> ask = J.map(request, "guard");
            boolean asksOnly =
                    J.bool(ask, "explain") || !J.str(ask, "schema", "").isBlank();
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
                if (Files.isRegularFile(toml))
                    manifests.put(toml.toString(), Manifests.flatText(toml, m.javaWorkspace()));
            }
            List<Path> frontEndsHere = new ArrayList<>();
            for (Path dir : frontEnds) {
                if (!dir.startsWith(root) || dir.equals(root)) continue;
                frontEndsHere.add(dir);
                Path toml = dir.resolve(ManifestNames.MANIFEST);
                if (Files.isRegularFile(toml))
                    manifests.put(
                            toml.toString(),
                            ManifestTranslation.toFlat(Files.readString(toml, StandardCharsets.UTF_8), false));
            }
            warnPartial(root, later, all, diags);
            // The root read as a jk workspace's ([workspace] members as jk's modules), as
            // Manifests.readingAsWorkspace reads it: the guard's model rules walk the workspace from
            // it. Not the plan's overlay, which holds it as a member's.
            Path rootToml = root.resolve(ManifestNames.MANIFEST);
            if (Files.isRegularFile(rootToml))
                manifests.put(
                        rootToml.toString(),
                        ManifestTranslation.toFlat(Files.readString(rootToml, StandardCharsets.UTF_8), true));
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
                    lockView(root, relative(workspaceRoot, root), owner, all, resolutions, diags),
                    "guard",
                    ask);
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
     * The facts of jkd's lock for the guard root {@code root}, as the jk-format {@code jk-lock.toml}
     * the guard's rules read ({@code LockfileReader} through the overlay, {@link GuardRun}): the
     * rows of the members under the root ({@link #memberRows}), and a {@code [[plugin]]} row per
     * rule pack the Java section pins for it. A jk workspace whose members read its own jk-format
     * lock ({@link GuardPins#ownLock}), which jkd never writes, is that lock as it is ({@code null}),
     * or, where its rules file extends a starter pack this pack ships, that lock with the shipped
     * pack's pin in place of the one it records ({@link #ownLockView}).
     */
    static @Nullable String lockView(
            Path root,
            String rel,
            Members.Member owner,
            Map<String, Members.Member> all,
            Resolutions resolutions,
            List<Object> diags)
            throws Exception {
        if (GuardPins.ownLock(owner)) return ownLockView(root, diags);
        Lockfile base = null;
        Map<String, Lockfile> byMember = new TreeMap<>();
        Map<String, Lockfile.PluginEntry> plugins = new TreeMap<>();
        for (Members.Member m : all.values()) {
            Path dir = m.dir().toAbsolutePath().normalize();
            if (!dir.startsWith(root)) continue;
            Resolutions.Resolved r = resolutions.get(m.id());
            if (r == null) continue;
            if (base == null || m == owner) base = r.lock();
            byMember.put(relative(root, dir), r.lock());
            for (Lockfile.PluginEntry e : r.lock().plugins())
                plugins.putIfAbsent(e.coordinate() + ":" + e.version(), e);
        }
        List<String> problems = new ArrayList<>();
        for (GuardPins.Pin pin : resolutions.guardPins(root, rel, owner, problems)) {
            plugins.put(pin.pack() + ":" + pin.version(), pin.plugin());
        }
        for (String problem : problems)
            diags.add(J.obj("severity", "warning", "code", "java:guards", "message", problem));
        Lockfile view = base != null
                ? base
                : new Lockfile(Lockfile.CURRENT_VERSION, "jkd", Lockfile.RESOLUTION_ALGORITHM, List.of());
        return LockfileWriter.render(
                view.withArtifacts(memberRows(byMember)).withPlugins(new ArrayList<>(plugins.values())));
    }

    /**
     * A jk workspace's own lock for its guard, with a {@code [[plugin]]} row for each starter pack its
     * rules file extends at this pack's version, the pack's own bytes ({@link GuardPins#shippedFor}):
     * the Java jk's lock pins its own release's packs, which no repository serves once removed, and
     * jkd never writes that file. {@code null} (the file as it is) when the root extends no shipped
     * pack.
     */
    static @Nullable String ownLockView(Path root, List<Object> diags) throws IOException {
        Map<String, Lockfile.PluginEntry> shipped = new TreeMap<>();
        List<String> declaredPacks;
        try {
            declaredPacks = GuardPacks.declared(root);
        } catch (IOException | RuntimeException unreadable) {
            return null; // the guard's loader reports the rules file
        }
        for (String declared : declaredPacks) {
            GuardPacks.Coordinate c = GuardPacks.Coordinate.parse(declared);
            GuardPins.Shipped s = c == null ? null : GuardPins.shippedFor(c);
            if (c == null || s == null) continue;
            shipped.put(
                    c.gav(),
                    new GuardPins.Pin(".", c.ga(), c.version(), s.sha256(), GuardPins.SHIPPED_SOURCE).plugin());
        }
        Path file = JavaWorkspace.lockFile(root);
        if (shipped.isEmpty() || file == null) return null;
        Lockfile disk = LockfileReader.read(file);
        List<Lockfile.PluginEntry> plugins = new ArrayList<>();
        for (Lockfile.PluginEntry e : disk.plugins()) {
            if (!shipped.containsKey(e.coordinate() + ":" + e.version())) plugins.add(e);
        }
        plugins.addAll(shipped.values());
        diags.add(J.obj(
                "severity", "info",
                "code", "java:guards",
                "message",
                        "the guard reads " + file + " (the jk workspace's own lock) with the pin of "
                                + String.join(", ", shipped.keySet()) + " from the Java pack, which ships it"));
        return LockfileWriter.render(disk.withPlugins(plugins));
    }

    /**
     * The members' rows (by member path under the root) as one jk-format lock holds a workspace's:
     * a row every member has is a plain row; any other is a partition row naming the members that
     * have it, so each member's classpath is judged as its own ({@code MemberRows}), as jk's engine
     * locks a workspace whose members resolve apart, never as one classpath of every member's rows.
     */
    static List<Lockfile.Artifact> memberRows(Map<String, Lockfile> byMember) {
        if (byMember.size() == 1) return byMember.values().iterator().next().artifacts();
        Map<Lockfile.Artifact, List<String>> holders = new LinkedHashMap<>();
        byMember.forEach((member, lock) -> {
            for (Lockfile.Artifact a : lock.artifacts()) {
                List<String> who = holders.computeIfAbsent(a.withMembers(List.of()), k -> new ArrayList<>());
                if (!who.contains(member)) who.add(member);
            }
        });
        List<Lockfile.Artifact> rows = new ArrayList<>();
        holders.forEach((row, who) -> rows.add(who.size() == byMember.size() ? row : row.withMembers(who)));
        return rows;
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
