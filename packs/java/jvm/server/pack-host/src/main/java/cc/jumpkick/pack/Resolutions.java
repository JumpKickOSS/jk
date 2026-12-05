// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.http.PhaseTrace;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.LockfileWriter;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.Variants;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.repo.HttpTransport;
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.RepoCredentialResolver;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.repo.RepoMirrors;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import cc.jumpkick.resolver.LockOrchestrator;
import cc.jumpkick.resolver.MemberSolves;
import cc.jumpkick.resolver.ResolveObserver;
import cc.jumpkick.runtime.LockClosures;
import cc.jumpkick.runtime.LockPipeline;
import cc.jumpkick.runtime.RepoGroupBuilder;
import cc.jumpkick.runtime.ToolPins;
import cc.jumpkick.runtime.base.BuildLogicGroovyHost;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * deps/resolve through jk's resolver: {@link LockOrchestrator} (PubGrub per scope, the JUnit
 * launcher injected into the test graph) over Maven Central and this machine's installs, for each
 * member's effective manifest (its siblings' non-optional dependencies folded in by {@link
 * WorkspaceMerge}), then the lock rows of each classpath in order. The pack's lock section is the
 * rendered {@code jk-lock.toml} of each member, which jkd stores without reading.
 *
 * <p>Modes, as the pack contract defines them: {@code frozen} answers from the lock alone and
 * refuses a member it does not cover; {@code lock} keeps the lock's versions as preferences
 * ({@link LockOrchestrator#lockConservative}) and solves what changed; {@code update} solves
 * afresh.
 *
 * <p>Package files are what jkd fetches: a {@code file:} URL when the jar is already on this
 * machine (jk's store, or {@code ~/.m2} with the locked digest), else the repository's URL with the
 * repository id as the credentials realm (Maven Central needs none).
 */
final class Resolutions {

    /** A resolved package file: what jkd fetches and keys an action on. */
    record Pkg(
            String id,
            String version,
            String source,
            String file,
            String url,
            @Nullable String realm,
            String digest,
            long size) {}

    /**
     * One member's resolution: the lock and its classpaths, in classpath order. {@code testRunner}
     * is the part of {@code testRuntime} only the test platform jk adds reaches ({@link
     * ClasspathResolver#testRunnerOnlyRows}): the test JVM loads it beside jk's runner, apart from the
     * tests' class path.
     */
    record Resolved(
            Lockfile lock,
            String lockText,
            List<Pkg> compileMain,
            List<Pkg> compileTest,
            List<Pkg> testRuntime,
            List<Pkg> testRunner,
            List<Pkg> processors,
            List<Pkg> testProcessors,
            List<Pkg> runtime,
            boolean declaredProcessors,
            boolean fromWorkspaceLock) {}

    /** Set to {@code 1} to resolve from the local store only (tests; machines without network). */
    static final String OFFLINE_ENV = "JK_PACK_JAVA_OFFLINE";

    static boolean offlineByEnv() {
        return EnvValues.parseBool(ProcessEnv.get(OFFLINE_ENV)).orElse(false);
    }

    private final Members members;
    private final Map<String, Resolved> byMember = new ConcurrentHashMap<>();
    /** Held around a member's plugin fork for its lock closures ({@link LockClosures}): one JVM at a time. */
    private final ReentrantLock closureForks = new ReentrantLock();
    /** The guard pack rows of the lock ({@link GuardLocks}). */
    private final GuardLocks guardLocks;

    Resolutions(Members members) {
        this.members = members;
        this.guardLocks = new GuardLocks(this, members);
    }

    @Nullable
    Resolved get(String member) {
        return byMember.get(member);
    }

    Map<String, Object> resolve(Map<String, Object> p, PackHostMain.Events ev) throws Exception {
        String mode = J.str(p, "mode", "frozen");
        boolean offline = J.bool(p, "offline") || offlineByEnv();
        Map<String, Object> lockIn = J.map(J.map(p, "lock"), "members");
        // jk lock over a lock the Java jk wrote: its text, each member's rows the prior of a lock-mode
        // solve, so every version and digest it pins stays and only what it lacks is solved.
        Lockfile adopted = adopted(J.map(p, "lock"));
        List<String> ids = J.strs(p, "members");
        // Members this request does not resolve keep their rows: the section is the workspace's.
        Map<String, Object> lockOut = new LinkedHashMap<>(lockIn);
        Map<String, Map<String, Object>> packages = new LinkedHashMap<>();
        List<Object> diags = new ArrayList<>();
        if (adopted == null && J.map(p, "lock").get("adopt") instanceof String bad) {
            diags.add(J.obj("severity", "warning", "code", "java:lock", "message", adoptRefusal(bad)));
        }
        List<Object> changes = new ArrayList<>();
        Map<String, String> fates = new TreeMap<>();
        ev.emit("label", J.obj("text", "resolving " + ids.size() + (ids.size() == 1 ? " member" : " members")));
        long[] done = {0};
        // The compilers whose versions are known before a solve start now (CompilerWarm), not at
        // their members' turns: never for a frozen, offline or adopting resolve, which pin nothing new.
        boolean warmable = !"frozen".equals(mode) && !offline && adopted == null;
        try (CompilerWarm warm =
                warmable ? CompilerWarm.walking(w -> warmCompilers(ids, lockIn, mode, w)) : CompilerWarm.OFF) {
            // Each member's graph is its own solve, reading the others' manifests, never their
            // answers, so up to four run at once (MemberSolves, as the Java jk's workspace lock ran
            // them). Each answer is taken here, in member order, as soon as it and every one before
            // it are in: diagnostics, rows and progress come out as a one-at-a-time pass says them.
            // jk update stays one at a time: each member's solve starts by clearing the process's
            // POM memos (MavenMetadataCache.withForceRevalidate), which another's solve is reading.
            List<MemberSolves.Job<Turn>> jobs = new ArrayList<>(ids.size());
            for (String id : ids) {
                Members.Member m = members.get(id);
                if (m == null) {
                    jobs.add(new MemberSolves.Job<>(0, () -> new Turn(id, null, null, null, null)));
                    continue;
                }
                String prior = lockIn.get(id) instanceof String s ? s : null;
                Lockfile view = null;
                if (adopted != null && prior == null) {
                    view = MemberRows.view(adopted, GuardPins.workspaceRoot(m).resolve(ManifestNames.LOCK), m.dir());
                    prior = LockfileWriter.render(view);
                }
                String lockText = prior;
                Lockfile adopting = view;
                jobs.add(new MemberSolves.Job<>(
                        charge(m), () -> solveTurn(id, m, lockText, adopting, mode, offline, J.strs(p, "update"), warm)));
            }
            MemberSolves solves = "update".equals(mode) ? new MemberSolves(1, Long.MAX_VALUE) : MemberSolves.forRuntime();
            solves.runInOrder(jobs, (index, turn) -> {
                Members.Member m = turn.member();
                String id = turn.id();
                if (m == null) {
                    // Converting the Java jk's lock, a member whose read failed said why there, at its
                    // manifest; elsewhere this is the only word of it.
                    if (adopted == null)
                        diags.add(J.obj("severity", "error", "message", "member " + id + " was not read"));
                    return;
                }
                Resolved r = turn.resolved();
                if (r == null) {
                    if (turn.diagnostic() != null) diags.add(turn.diagnostic());
                    return;
                }
                byMember.put(id, r);
                if (turn.view() != null) adoptionReport(m, turn.view(), r.lock(), changes, fates, diags);
                // A member read from its jk workspace's own jk-lock.toml keeps no section in jkd's lock:
                // that file is the truth, and it is jk's, which jkd never writes.
                // A lock nothing changed but the writer's version keeps its text: jk lock after jk self
                // update is no diff in the user's repository.
                String original = lockIn.get(id) instanceof String t ? t : null;
                if (!r.fromWorkspaceLock())
                    lockOut.put(id, MemberLockText.sameButWriter(original, r.lockText()) ? original : r.lockText());
                listPackages(packages, id, m, r);
                ev.emit("progress", J.obj("done", ++done[0], "total", ids.size()));
            });
        }
        List<Object> guards = guardLocks.rows(J.map(p, "lock"), ids, mode, offline, adopted != null, diags);
        if (adopted != null) adoptionSummary(adopted, fates, diags);
        return J.obj(
                "packages",
                new ArrayList<Object>(packages.values()),
                "changes",
                changes.isEmpty() ? null : changes,
                "lock",
                lockOut.isEmpty() && guards.isEmpty()
                        ? null
                        : J.obj("members", lockOut.isEmpty() ? null : lockOut, "guards", guards),
                "diagnostics",
                diags,
                "reads",
                reads(ids));
    }

    /**
     * One member's turn of a resolve: its member (null when it was not read), the Java jk's rows
     * it adopts, and what its solve came to: its resolution, or the diagnostic that took its place.
     */
    private record Turn(
            String id,
            Members.@Nullable Member member,
            @Nullable Lockfile view,
            @Nullable Resolved resolved,
            @Nullable Map<String, Object> diagnostic) {}

    /** What a member's solve is charged against the host's heap: its declared dependencies, as {@link MemberSolves} charges a lock. */
    private static long charge(Members.Member m) {
        int declared = 0;
        for (List<?> deps : m.build().dependencies().byScope().values()) declared += deps.size();
        return MemberSolves.BYTES_PER_MODULE * Math.max(1, declared);
    }

    /** One member's solve within a resolve, a refusal or failure said as its diagnostic. */
    private Turn solveTurn(
            String id,
            Members.Member m,
            @Nullable String prior,
            @Nullable Lockfile view,
            String mode,
            boolean offline,
            List<String> update,
            CompilerWarm warm) {
        try {
            boolean ownLock = view == null && m.javaWorkspace() && JavaWorkspace.lockFile(m.javaRoot()) != null;
            if ("frozen".equals(mode) && prior == null && !ownLock) {
                return new Turn(
                        id,
                        m,
                        view,
                        null,
                        J.obj(
                                "severity",
                                "error",
                                "code",
                                "java:lock",
                                "message",
                                "the lock does not cover " + m.name() + " (frozen): resolve without --frozen to add it",
                                "location",
                                J.obj(
                                        "file",
                                        m.dir().resolve(ManifestNames.MANIFEST).toString())));
            }
            long started = PhaseTrace.start();
            Resolved r = view != null
                    ? resolveMember(m, prior, "lock", offline, List.of(), true, warm)
                    : resolveMember(m, prior, mode, offline, update, false, warm);
            PhaseTrace.mark("pack/resolve-member", started, "member", id, "mode", mode);
            return new Turn(id, m, view, r, null);
        } catch (Exception e) {
            return new Turn(
                    id,
                    m,
                    view,
                    null,
                    J.obj(
                            "severity",
                            "error",
                            "code",
                            "java:resolve",
                            "message",
                            "resolving " + m.name() + ": " + J.why(e),
                            "location",
                            J.obj(
                                    "file",
                                    m.dir().resolve(ManifestNames.MANIFEST).toString())));
        }
    }

    /** Lists {@code r}'s packages under {@code packages}, each file once and each member once. */
    private void listPackages(Map<String, Map<String, Object>> packages, String id, Members.Member m, Resolved r)
            throws IOException {
        for (List<Pkg> cp : listed(m, r)) {
            for (Pkg k : cp) {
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
                        mirrors(k.url()));
                if (!files.contains(f)) files.add(f);
                @SuppressWarnings("unchecked")
                List<Object> mem = (List<Object>) rp.get("members");
                if (!mem.contains(id)) mem.add(id);
            }
        }
    }

    /**
     * {@link CompilerWarm}'s walk: each member's compilers whose versions its tool versions give,
     * resolved as its own pinning would (the same repositories, prior lock and tool versions as
     * its solve), one after another. A member this cannot read ahead is left to its turn.
     */
    private void warmCompilers(List<String> ids, Map<String, Object> lockIn, String mode, CompilerWarm warm)
            throws InterruptedException {
        Cas cas = JkStores.storeCas();
        for (String id : ids) {
            Members.Member m = members.get(id);
            if (m == null || m.javaWorkspace()) continue;
            try {
                Lockfile previous = lockIn.get(id) instanceof String t ? LockfileReader.parse(t) : null;
                JkBuild eff = MemberSolve.repositories(members, m, applied(m).manifest());
                RepoGroup repos = repositories(eff, cas);
                LanguageRuntimeInject.ToolVersions tools = LockPipeline.toolVersions(
                        eff,
                        "update".equals(mode) ? null : previous,
                        repos,
                        LockPipeline.Progress.SILENT,
                        ResolveObserver.NOOP);
                for (CompilerPins.Compiler c : CompilerPins.beforeSolve(m, tools)) {
                    warm.closure(m.id(), c, () -> CompilerPins.closure(c, previous, repos));
                }
            } catch (UserConfigParseException unparsed) {
                throw unparsed; // the walk ends; the member's own turn says it
            } catch (RuntimeException e) {
                Log.debug("compilers not started ahead for " + id, e);
            }
        }
    }

    /**
     * The Java jk's lock jk lock hands over ({"adopt": "<text>"} in place of a section, see
     * protocol.ResolveParams), parsed; null when there is none or it does not parse.
     */
    static @Nullable Lockfile adopted(Map<String, Object> lock) {
        if (!(lock.get("adopt") instanceof String text)) return null;
        try {
            return LockfileReader.parse(text);
        } catch (RuntimeException e) {
            return null;
        }
    }

    static String adoptRefusal(String text) {
        try {
            LockfileReader.parse(text);
            return "the Java jk's jk-lock.toml was not translated";
        } catch (RuntimeException e) {
            return "the Java jk's jk-lock.toml does not parse (" + e.getMessage()
                    + "): every member is resolved afresh, so versions may move from what it pinned";
        }
    }

    /**
     * What translating {@code m}'s rows of the Java jk's lock ({@code view}) into {@code now}
     * kept, added and moved: each moved or added package a lock change, each row's fate in {@code
     * fates} (by row name and version: kept, moved from, added), one info line for the member, a
     * warning for a digest that moved under an equal version, and the member's refusals as a build
     * would say them.
     */
    private static void adoptionReport(
            Members.Member m,
            Lockfile view,
            Lockfile now,
            List<Object> changes,
            Map<String, String> fates,
            List<Object> diags) {
        // A coordinate may have several rows (one per scope set, at different versions): a row
        // whose version any old row of its name has is kept; else it moved from that name's row
        // in the same scopes (or its first), or it is new.
        Map<String, List<Lockfile.Artifact>> before = new LinkedHashMap<>();
        for (Lockfile.Artifact a : view.artifacts())
            before.computeIfAbsent(a.name(), k -> new ArrayList<>()).add(a);
        int kept = 0;
        List<String> added = new ArrayList<>();
        List<String> moved = new ArrayList<>();
        for (Lockfile.Artifact a : now.artifacts()) {
            List<Lockfile.Artifact> rows = before.getOrDefault(a.name(), List.of());
            Lockfile.Artifact same = null;
            for (Lockfile.Artifact r : rows) if (r.version().equals(a.version())) same = r;
            String pkg = "maven:" + a.moduleGroup() + ":" + a.moduleArtifact();
            if (same != null) {
                kept++;
                fates.putIfAbsent(a.name() + "@" + a.version(), "kept");
                if (same.checksum() != null
                        && a.checksum() != null
                        && !same.checksum().equals(a.checksum())) {
                    diags.add(manifestDiag(
                            m,
                            "warning",
                            m.name() + ": " + a.name() + "@" + a.version()
                                    + ": the digest moved from the Java jk's lock (" + same.checksum() + " -> "
                                    + a.checksum() + ")"));
                }
            } else if (!rows.isEmpty()) {
                Lockfile.Artifact was = rows.getFirst();
                for (Lockfile.Artifact r : rows) if (r.scopes().equals(a.scopes())) was = r;
                moved.add(LockMoves.line(now, a, was));
                if (fates.put(was.name() + "@" + was.version(), "moved") == null)
                    changes.add(J.obj(
                            "package",
                            pkg,
                            "change",
                            Versions.compare(a.version(), was.version()) > 0 ? "upgraded" : "downgraded",
                            "from",
                            was.version(),
                            "to",
                            a.version()));
            } else {
                added.add(a.name() + "@" + a.version());
                if (fates.putIfAbsent(a.name() + "@" + a.version(), "added") == null)
                    changes.add(J.obj("package", pkg, "change", "added", "to", a.version()));
            }
        }
        for (Lockfile.PluginEntry pl : now.plugins())
            fates.putIfAbsent("plugin " + pl.coordinate() + "@" + pl.version(), "kept");
        StringBuilder line =
                new StringBuilder(m.name() + ": from the Java jk's lock: " + kept + " rows kept as pinned");
        if (!moved.isEmpty())
            line.append("; ").append(moved.size()).append(" moved: ").append(String.join(", ", moved));
        if (!added.isEmpty())
            line.append("; ").append(added.size()).append(" added: ").append(String.join(", ", added));
        diags.add(manifestDiag(m, moved.isEmpty() ? "info" : "warning", line.toString()));
        for (Unsupported.Finding f : Unsupported.findings(m)) {
            if (f.effect() == Unsupported.Effect.NOT_BUILT)
                diags.add(manifestDiag(m, "warning", m.name() + ": not built: " + f.message()));
        }
    }

    /**
     * One line for the whole translation: the old lock's rows kept, moved and added, those no
     * member reaches any more (left out), and its JDK suggestion, which jkd's lock does not carry.
     */
    private static void adoptionSummary(Lockfile adopted, Map<String, String> fates, List<Object> diags) {
        Set<String> old = new LinkedHashSet<>();
        for (Lockfile.Artifact a : adopted.artifacts()) old.add(a.name() + "@" + a.version());
        int kept = 0;
        int moved = 0;
        int added = 0;
        for (Map.Entry<String, String> e : fates.entrySet()) {
            if (e.getKey().startsWith("plugin ")) continue;
            switch (e.getValue()) {
                case "kept" -> kept++;
                case "moved" -> moved++;
                default -> added++;
            }
        }
        List<String> left = new ArrayList<>();
        for (String n : old) if (!fates.containsKey(n)) left.add(n);
        // [[plugin]] rows: a starter guard pack moves to the section's guards rows at the pack's
        // version (jk-guards.toml was rewritten to it); any other row no member's lock pins again.
        List<String> unpinned = new ArrayList<>();
        for (Lockfile.PluginEntry pl : adopted.plugins()) {
            if (pl.coordinate().startsWith("cc.jumpkick.guards:")) continue;
            if (!fates.containsKey("plugin " + pl.coordinate() + "@" + pl.version()))
                unpinned.add(pl.coordinate() + "@" + pl.version());
        }
        StringBuilder b = new StringBuilder("translated the Java jk's jk-lock.toml (" + adopted.generatedBy() + ", "
                + old.size() + " rows): " + kept + " kept as pinned, " + moved + " moved, " + added + " added");
        if (!left.isEmpty())
            b.append(", ")
                    .append(left.size())
                    .append(" no member reaches now, left out: ")
                    .append(String.join(", ", left.subList(0, Math.min(12, left.size()))))
                    .append(left.size() > 12 ? " and " + (left.size() - 12) + " more" : "");
        diags.add(J.obj("severity", moved > 0 ? "warning" : "info", "code", "java:lock", "message", b.toString()));
        if (!unpinned.isEmpty()) {
            diags.add(J.obj(
                    "severity",
                    "warning",
                    "code",
                    "java:lock",
                    "message",
                    "the Java jk's lock pinned these plugin jars, which this lock does not: "
                            + String.join(", ", unpinned)
                            + " (the Java pack ships its own build plugins)"));
        }
        String dropped = OldLockJdk.note(adopted.jdk());
        if (dropped != null) diags.add(J.obj("severity", "info", "code", "java:lock", "message", dropped));
    }

    private static Map<String, Object> manifestDiag(Members.Member m, String severity, String message) {
        return J.obj(
                "severity",
                severity,
                "code",
                "java:lock",
                "message",
                message,
                "location",
                J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString()));
    }

    /**
     * The rule pack pins of the guard root {@code root}: the last resolve's, else (a host restarted
     * since) pinned now, as a resolve that writes the lock would pin them ({@link GuardLocks#pins}).
     */
    List<GuardPins.Pin> guardPins(Path root, String rel, Members.Member owner, List<String> problems) throws Exception {
        return guardLocks.pins(root, rel, owner, problems);
    }

    /**
     * What a resolution reads besides the manifests and lock the descriptor's {@code planCache}
     * names, for jkd's plan cache (PlanReads): Maven's {@code settings.xml} files (mirrors, the
     * local repository) and this host's own user config ({@code <jk home>/config.toml}: its
     * repositories and {@code mirror-of} tables), absent ones included, so adding one makes a kept
     * answer stale. The user config is named by the home this JVM runs with, which need not be the
     * home jkd's declaration resolves against. And the members' build-logic directories: a Groovy
     * script there lists the script host's jars.
     */
    Map<String, Object> reads(List<String> ids) {
        List<Object> files = new ArrayList<>();
        for (Path f : MavenSettings.settingsFiles(BuildEnv.ambient())) {
            files.add(f.toAbsolutePath().normalize().toString());
        }
        files.add(JkDirs.userConfigFile().toAbsolutePath().normalize().toString());
        return J.obj("files", files, "dirs", BuildLogic.readDirs(members, ids, null));
    }

    /**
     * The member's manifest as its lock and classpaths read it: its own dependencies (workspace
     * references to the root's catalog pinned), plus the non-optional main dependencies of every
     * sibling it reaches, sibling edges dropped.
     */
    JkBuild effective(Members.Member m) {
        return applied(m).manifest();
    }

    /**
     * {@link #effective}, with the {@code group:artifact}s the member holds only through a
     * sibling: their pins are the sibling's, floors in this member's solve ({@link
     * LockOrchestrator#withCarriedFloors}), as jk's workspace lock reads them. Gradle resolves each
     * consumer apart and raises such a version (hoplite-aws-kotlin over hoplite-core's
     * kotlinx-coroutines pin).
     */
    WorkspaceMerge.Applied applied(Members.Member m) {
        // A jk workspace's members are read by jk's model with its root (and solved from its own
        // lock); jkd's take the root's BOMs and managed pins here.
        String folded = m.javaWorkspace() ? "" : members.rootFoldedToml(m.id());
        if (!WorkspaceMerge.hasWorkspaceDeps(m.build()) && folded.isEmpty())
            return new WorkspaceMerge.Applied(m.build(), Set.of());
        List<JkBuild> siblings = new ArrayList<>();
        for (Members.Member s : members.all().values()) {
            if (!s.id().equals(m.id())) siblings.add(s.build());
        }
        String group = m.rootGroup() != null ? m.rootGroup() : m.group();
        // The root's catalog too: a workspace reference no sibling answers is its pin (what jk
        // import writes for a parent POM's dependencyManagement).
        JkBuild root = JkBuildParser.parseLocal(
                "group = " + Members.tomlScalar(group) + "\nname = \"jkd-workspace-root\"\nversion = \"0.0.0\"\n"
                        + members.catalogToml(m.id())
                        + folded,
                m.dir().resolve(ManifestNames.MANIFEST));
        return WorkspaceMerge.applyToModuleCarrying(root, m.build(), siblings);
    }

    /** The member's resolution: from the lock text alone (frozen), else solved now. */
    Resolved resolveMember(Members.Member m, @Nullable String lockText, String mode, boolean offline) throws Exception {
        return resolveMember(m, lockText, mode, offline, List.of());
    }

    /**
     * {@link #resolveMember(Members.Member, String, String, boolean)}; in {@code update} mode with
     * {@code update} named (maven:g:a, g:a or an artifact), only those packages move: their rows
     * leave the prior lock, which seeds the solve as preferences for everything else.
     */
    Resolved resolveMember(
            Members.Member m, @Nullable String lockText, String mode, boolean offline, List<String> update)
            throws Exception {
        return resolveMember(m, lockText, mode, offline, update, false, CompilerWarm.OFF);
    }

    /**
     * {@link #resolveMember(Members.Member, String, String, boolean, List)}; {@code adopting}: the
     * member is solved from {@code lockText} (its rows of the Java jk's lock) even while that lock
     * still sits on disk, since jk lock is writing jkd's over it. Its compilers' closures are
     * {@code warm}'s when that walker started them ({@link CompilerWarm}).
     */
    private Resolved resolveMember(
            Members.Member m,
            @Nullable String lockText,
            String mode,
            boolean offline,
            List<String> update,
            boolean adopting,
            CompilerWarm warm)
            throws Exception {
        // Offline for this call alone (Rpc.scoped binds a request's own setting): installing it
        // on the process's session would leave every later request of this host offline.
        if (offline && !SessionContext.current().config().offlineOr(false)) {
            Session s = SessionContext.current();
            return SessionContext.where(
                    s.withConfig(s.config().withOffline(true)),
                    () -> resolveMember(m, lockText, mode, true, update, adopting, warm));
        }
        Cas cas = JkStores.storeCas();
        if (!adopting && m.javaWorkspace()) {
            Path lockFile = JavaWorkspace.lockFile(m.javaRoot());
            if (lockFile != null) return fromWorkspaceLock(cas, m, lockFile);
        }
        WorkspaceMerge.Applied applied = applied(m);
        JkBuild eff = MemberSolve.repositories(members, m, applied.manifest());
        Lockfile lock;
        if (lockText != null && "frozen".equals(mode)) {
            lock = LockfileReader.parse(lockText);
        } else {
            RepoGroup repos = repositories(eff, cas);
            // The lock a lock-mode solve keeps (its compiler and metadata pins included); none on update.
            Lockfile pins = lockText == null || "update".equals(mode) ? null : LockfileReader.parse(lockText);
            long started = PhaseTrace.start();
            LanguageRuntimeInject.ToolVersions tools = MemberSolve.tools(eff, pins, repos);
            PhaseTrace.mark("pack/resolve-tools", started, "member", m.id());
            started = PhaseTrace.start();
            LockOrchestrator lo = MemberSolve.orchestrator(
                    repos, m, applied, siblingModules(m), MemberSolve.settings(members, m, eff), tools);
            boolean some = "update".equals(mode) && !update.isEmpty();
            if (lockText != null && ("lock".equals(mode) || some)) {
                Lockfile prior = LockfileReader.parse(lockText);
                if (some) {
                    List<Lockfile.Artifact> kept = new ArrayList<>();
                    for (Lockfile.Artifact a : prior.artifacts()) {
                        if (update.stream().noneMatch(q -> Deps.matches(a, q))) kept.add(a);
                    }
                    prior = prior.withArtifacts(kept);
                }
                lock = lo.lockConservative(
                        Variants.unionDependencies(eff),
                        prior,
                        PackHostMain.VERSION,
                        List.of(),
                        true,
                        ResolveObserver.NOOP);
            } else if (lockText != null && "update".equals(mode)) {
                // jk update moves forward: the lock it replaces is a floor, never a preference, and
                // the repositories' version lists are asked afresh, as jk update's were.
                Lockfile floors = LockfileReader.parse(lockText);
                lock = MavenMetadataCache.withForceRevalidate(() -> lo.lockFloating(
                        Variants.unionDependencies(eff),
                        floors,
                        PackHostMain.VERSION,
                        List.of(),
                        true,
                        ResolveObserver.NOOP));
            } else {
                // Every variant value's dependencies at once: one lock serves each selection.
                lock = lo.lock(Variants.unionDependencies(eff), PackHostMain.VERSION);
            }
            PhaseTrace.mark("pack/resolve-solve", started, "member", m.id());
            lock = MemberSolve.stamped(lock, tools);
            // The member's declared plugins: a [[plugin]] row per pinned jar and the SDK floor it
            // forks with, as jk lock pins them (data only: nothing of a plugin runs to lock it).
            if (!eff.plugins().isEmpty()) {
                lock = ThirdPartyPlugins.pin(lock, m.dir(), eff, repos, note -> Log.info("pack-host: " + note));
            }
            // The tools the member's plugin steps run (protoc, the ANTLR tool, …), pinned by
            // digest as jk lock pins them ([[tool]] rows), so a step fetches what the lock names.
            if (Plugins.anyActive(eff, m.dir()) || Bundles.minifiedActive(eff, m.dir())) {
                Lockfile previous = lockText == null ? null : LockfileReader.parse(lockText);
                lock = ToolPins.pin(
                        lock,
                        previous,
                        m.dir(),
                        Map.of(m.dir(), eff),
                        (build, dir) -> repositories(build, cas),
                        LockPipeline.Progress.SILENT);
                // The closures a carried plugin resolves for the lock (Quarkus's extensions'
                // deployment closure), each file pinned by digest as jk lock pins it, read off the
                // tools just pinned; a row the previous lock holds for the same inputs is kept
                // without forking the plugin. Its forks load jk's classes: this host's JDK.
                if (PluginShapes.anyLockClosure(eff, m.dir())) {
                    // One member's plugin fork at a time: members solve together, and each fork is a JVM.
                    closureForks.lock();
                    try {
                    lock = LockClosures.pin(
                            lock,
                            // Adopting the Java jk's lock: the closure is resolved here again, since
                            // that lock holds only the platform it was written on (a Mac's natives).
                            adopting ? null : previous,
                            m.dir(),
                            Map.of(m.dir(), eff),
                            (build, dir) -> repositories(build, cas),
                            PluginShapes.asker(this::login),
                            Path.of(System.getProperty("java.home")),
                            offline || offlineByEnv(),
                            LockPipeline.Progress.SILENT);
                    } finally {
                        closureForks.unlock();
                    }
                }
            }
            // What the member's compilers load, by digest (after the plugin tools, which replace the rows).
            started = PhaseTrace.start();
            lock = CompilerPins.pinAll(lock, lockText == null ? null : LockfileReader.parse(lockText), m, repos, warm);
            PhaseTrace.mark("pack/resolve-compilers", started, "member", m.id());
            // The [native] metadata-repository pin (GraalVM's reachability metadata release), as
            // jk lock pins it for a member that builds a native image; none when it builds none.
            // A pin that cannot be resolved now (offline) is left out: the native image's plan says so.
            try {
                if (!offline) {
                    lock = LockPipeline.withNativePin(m.dir(), lock, pins, repos, LockPipeline.Progress.SILENT);
                } else if (pins != null && pins.nativeMetadata() != null) {
                    lock = lock.withNativeMetadata(pins.nativeMetadata());
                }
            } catch (RuntimeException e) {
                Log.debug("no [native] metadata-repository pin for " + m.name(), e);
            }
        }
        return rows(cas, lock, eff, m);
    }

    /**
     * The classpaths whose packages a resolve lists for {@code m}: its own, and for a member with
     * build variants every value's at once (the lock's union), since a plan may select any of them.
     */
    private List<List<Pkg>> listed(Members.Member m, Resolved r) throws IOException {
        List<Resolved> all = new ArrayList<>(List.of(r));
        if (!r.fromWorkspaceLock() && !m.build().variants().isEmpty())
            all.add(rows(JkStores.storeCas(), r.lock(), Variants.unionDependencies(effective(m)), m));
        List<List<Pkg>> out = new ArrayList<>();
        out.add(hostPackages(JkStores.storeCas(), BuildLogic.hostJars(m)));
        for (Resolved x : all) {
            out.addAll(List.of(
                    x.compileMain(),
                    x.compileTest(),
                    x.testRuntime(),
                    x.processors(),
                    x.testProcessors(),
                    x.runtime()));
        }
        return out;
    }

    /**
     * The build-logic script host's jars as packages jkd fetches, each verified against its pin:
     * from jk's store or this machine's Maven repository when either holds the pinned bytes, else
     * from Maven Central through the mirror this machine declares for it.
     */
    static List<Pkg> hostPackages(Cas cas, List<BuildLogicGroovyHost.PinnedJar> jars) throws IOException {
        List<Pkg> out = new ArrayList<>();
        RepositorySpec central = RepositorySpec.MAVEN_CENTRAL;
        URI base = RepoMirrors.urlFor(central.name(), central.url()).orElse(central.url());
        String b = base.toString().endsWith("/") ? base.toString() : base + "/";
        for (BuildLogicGroovyHost.PinnedJar jar : jars) {
            String rel =
                    jar.group().replace('.', '/') + "/" + jar.artifact() + "/" + jar.version() + "/" + jar.fileName();
            Path local = cas.pathFor(jar.sha256());
            Path m2 = M2Dirs.localRepository().resolve(rel);
            String url;
            long size = 0;
            if (Files.isRegularFile(local)) {
                url = local.toUri().toString();
                size = Files.size(local);
            } else if (Files.isRegularFile(m2) && jar.sha256().equals(digestOf(m2))) {
                url = m2.toUri().toString();
                size = Files.size(m2);
            } else {
                url = b + rel;
            }
            out.add(new Pkg(
                    "maven:" + jar.group() + ":" + jar.artifact(),
                    jar.version(),
                    central.name() + "+" + central.url(),
                    jar.fileName(),
                    url,
                    null,
                    "sha256:" + jar.sha256(),
                    size));
        }
        return out;
    }

    /**
     * {@code base}'s lock with the classpaths of {@code m} as the request's variants fold it
     * ({@link VariantPick}): the lock solved every value's dependencies, and the selected value's
     * are its rows. A member read from a jk workspace's own lock keeps that lock's rows.
     */
    Resolved selected(Members.Member m, Resolved base) throws IOException {
        if (base.fromWorkspaceLock()) return base;
        return rows(JkStores.storeCas(), base.lock(), effective(m), m);
    }

    /**
     * The members {@code m} reaches over its workspace dependencies (main and test, transitively),
     * as {@code group:artifact} → the member's version: the coordinates its solve takes from the
     * workspace ({@link LockOrchestrator#withSiblingModules}). Only reached siblings: their classes
     * are on {@code m}'s classpaths already, so an edge they serve loses nothing.
     */
    Map<String, String> siblingModules(Members.Member m) {
        Map<String, String> out = new LinkedHashMap<>();
        for (Members.Member s : members.closure(m.id(), true)) {
            String ga = coordinate(s);
            // As declared: a solve, and the lock it writes, is the same for a release and a snapshot.
            if (ga != null) out.putIfAbsent(ga, s.declaredVersion());
        }
        return out;
    }

    /** The {@code group:artifact} {@code s} publishes as, or null when it names no group. */
    static @Nullable String coordinate(Members.Member s) {
        String group = s.group().isBlank() && s.rootGroup() != null ? s.rootGroup() : s.group();
        String name = s.project().name();
        if (name == null || name.isBlank()) name = s.name();
        return group == null || group.isBlank() ? null : group + ":" + name;
    }

    /** The member's classpaths of {@code lock}, for its model {@code eff}. */
    private Resolved rows(Cas cas, Lockfile lock, JkBuild eff, Members.Member m) throws IOException {
        // A row a sibling serves (a lock written before siblings were substituted, kept frozen) is
        // the sibling's classes on these classpaths, never a published jar beside them; the
        // processor path runs published tools apart from the workspace and keeps it.
        Set<String> served = siblingModules(m).keySet();
        Function<List<Lockfile.Artifact>, List<Lockfile.Artifact>> own = rs -> {
            if (!served.isEmpty()) rs.removeIf(row -> served.contains(row.moduleGroup() + ":" + row.moduleArtifact()));
            return rs;
        };
        List<Pkg> main = pkgs(
                cas, eff, own.apply(ClasspathResolver.moduleRows(lock, ClasspathResolver.COMPILE_MAIN, eff, m.dir())));
        List<Pkg> test = pkgs(
                cas, eff, own.apply(ClasspathResolver.moduleRows(lock, ClasspathResolver.COMPILE_TEST, eff, m.dir())));
        List<Lockfile.Artifact> runRows =
                own.apply(ClasspathResolver.moduleRows(lock, ClasspathResolver.TEST, eff, m.dir()));
        runRows.removeIf(row -> eff.build().testExcludesDependency(row.moduleGroup(), row.moduleArtifact()));
        List<Pkg> run = pkgs(cas, eff, runRows);
        List<Pkg> runner = pkgs(cas, eff, runnerRows(lock, eff, m.dir(), runRows));
        boolean declared = !eff.dependencies().of(Scope.PROCESSOR).isEmpty();
        List<Pkg> proc = declared
                ? pkgs(cas, eff, ClasspathResolver.moduleRows(lock, ClasspathResolver.PROCESSOR_PATH, eff, m.dir()))
                : List.of();
        List<Pkg> runtime =
                pkgs(cas, eff, own.apply(ClasspathResolver.moduleRows(lock, ClasspathResolver.RUNTIME, eff, m.dir())));
        return new Resolved(
                lock, LockfileWriter.render(lock), main, test, run, runner, proc, proc, runtime, declared, false);
    }

    /**
     * Where else a file's bytes are fetched first: Maven Central's mirror for a Central-bound
     * release file, as jk's {@code MavenRepo} downloads one ({@link CentralMirror#routeForDownload}:
     * the mirror carries, the lock's digest vouches); none for any other URL, or with the mirror
     * off ({@code JK_CENTRAL_MIRROR=off}).
     */
    static List<Object> mirrors(@Nullable String url) {
        if (url == null || url.isBlank()) return List.of();
        URI uri;
        try {
            uri = URI.create(url);
        } catch (IllegalArgumentException e) {
            return List.of();
        }
        URI routed = CentralMirror.standard().routeForDownload(uri);
        return routed.equals(uri) ? List.of() : List.of(routed.toString());
    }

    /**
     * creds/lookup: the login a request to {@code url} under {@code realm} (a repository's or a
     * mirror's id) needs, which jkd's own store does not hold, as jk resolves one ({@link
     * RepoCredentialResolver}): the declaration's inline credential (a member's {@code
     * [java.repositories]} or the user's config), then {@code JK_REPO_<ID>_*} from the job's
     * environment, jk's login store (its keychain records included), Maven's {@code settings.xml}
     * {@code <server>}, the forge's token; each name-keyed source only when something the project
     * does not control binds the id to the URL's origin, as under jk. The answer goes to jkd for
     * that request; nothing here keeps or prints it.
     */
    Map<String, Object> credsLookup(Map<String, Object> p) {
        String realm = J.str(p, "realm");
        URI url;
        try {
            url = URI.create(J.str(p, "url", ""));
        } catch (IllegalArgumentException e) {
            return J.obj();
        }
        return switch (login(realm, url)) {
            case RepoCredential.Basic b -> J.obj("scheme", "basic", "username", b.username(), "secret", b.password());
            case RepoCredential.Bearer b -> J.obj("scheme", "bearer", "secret", b.token());
            case RepoCredential.Anonymous a -> J.obj();
        };
    }

    /** The login a request to {@code url} under {@code realm} needs, as {@link #credsLookup} says. */
    RepoCredential login(@Nullable String realm, URI url) {
        // The caller's shell (bound as jk's request shell by the host), then this process's.
        Function<String, @Nullable String> env = BuildEnv.ambient();
        Optional<RepoCredential> inline = Optional.empty();
        if (realm != null) {
            for (Members.Member m : members.all().values()) {
                for (RepositorySpec r :
                        MemberSolve.repositories(members, m, effective(m)).repositories()) {
                    if (r.name().equals(realm)
                            && sameOrigin(r.url(), url)
                            && r.credentialOpt().isPresent()) {
                        inline = r.credentialOpt();
                    }
                }
            }
        }
        try {
            return RepoCredentialResolver.withEnv(env).resolve(realm, url, inline);
        } catch (RuntimeException unresolved) {
            // An inline ${VAR} that is unset: no login (the repository answers 401, naming its realm).
            Log.warn("pack-host: creds/lookup " + realm + ": "
                    + unresolved.getClass().getSimpleName());
            return RepoCredential.ANONYMOUS;
        }
    }

    private static boolean sameOrigin(@Nullable URI a, URI b) {
        if (a == null) return false;
        return Objects.equals(lower(a.getScheme()), lower(b.getScheme()))
                && Objects.equals(lower(a.getHost()), lower(b.getHost()))
                && port(a) == port(b);
    }

    private static @Nullable String lower(@Nullable String s) {
        return s == null ? null : s.toLowerCase(Locale.ROOT);
    }

    private static int port(URI u) {
        if (u.getPort() >= 0) return u.getPort();
        return "https".equalsIgnoreCase(u.getScheme()) ? 443 : "http".equalsIgnoreCase(u.getScheme()) ? 80 : -1;
    }

    /** jkd's fetch/get, when jkd serves it on this connection (pack/describe's {@code fetch}). */
    private volatile JkdFetch.@Nullable Caller jkd;

    /** Send every remote request of the solve through jkd ({@code null}: straight to the repositories). */
    void fetchThrough(JkdFetch.@Nullable Caller jkd) {
        this.jkd = jkd;
    }

    /** jkd's fetch/get, or null when jkd does not serve it on this connection. */
    JkdFetch.@Nullable Caller jkd() {
        return jkd;
    }

    /**
     * The repositories a member resolves against, as jk's engine merges them ({@link
     * RepoGroupBuilder}): the manifest's {@code [repositories]} over the user's config
     * ({@code <jk home>/config.toml}) over jk's public baseline, each routed through the mirror
     * that stands in for it ({@code mirror-of} tables, {@code settings.xml} mirrors), with their
     * group bindings, policies and blocked entries, then this machine's installs. Nothing here holds
     * a credential: each remote request goes through jkd, which adds its login for the repository's
     * or mirror's id or host ({@link JkdFetch}); without jkd's fetch, requests go out anonymously.
     */
    RepoGroup repositories(JkBuild eff, Cas cas) {
        JkdFetch.Caller through = jkd;
        return RepoGroupBuilder.buildWithoutCredentials(
                eff,
                cas,
                BuildEnv.ambient(),
                (id, own) -> through == null || !(own instanceof HttpTransport)
                        ? own
                        : new JkdFetch(through, id, own, cas.root().resolve("metadata")));
    }

    /**
     * A member of a jk workspace, from the workspace's own jk-lock.toml as jk's engine reads it:
     * the member's view of the lock ({@code MemberRows.view}), then each classpath's rows over
     * jk's own model of the member ({@code ClasspathResolver.moduleRows}). Nothing is solved and
     * nothing is written; a member the lock does not cover gets the rows the lock has for it.
     */
    private Resolved fromWorkspaceLock(Cas cas, Members.Member m, Path lockFile) throws IOException {
        String fp = JavaWorkspace.fingerprint(lockFile, members.all().values());
        Cached c = fromLock.get(m.id());
        if (c != null && c.fingerprint().equals(fp)) return c.resolved();
        Resolved r = fromWorkspaceLockUncached(cas, m, lockFile);
        fromLock.put(m.id(), new Cached(fp, r));
        return r;
    }

    private record Cached(String fingerprint, Resolved resolved) {}

    /** Workspace-lock resolutions by member, kept while the lock and every manifest are as they were. */
    private final Map<String, Cached> fromLock = new ConcurrentHashMap<>();

    private Resolved fromWorkspaceLockUncached(Cas cas, Members.Member m, Path lockFile) throws IOException {
        Lockfile lock = JavaWorkspace.memberView(lockFile, m.dir());
        JkBuild b = m.build();
        List<Pkg> main = pkgs(cas, b, ClasspathResolver.moduleRows(lock, ClasspathResolver.COMPILE_MAIN, b, m.dir()));
        List<Pkg> test = pkgs(cas, b, ClasspathResolver.moduleRows(lock, ClasspathResolver.COMPILE_TEST, b, m.dir()));
        List<Lockfile.Artifact> runRows = ClasspathResolver.moduleRows(lock, ClasspathResolver.TEST, b, m.dir());
        runRows.removeIf(row -> b.build().testExcludesDependency(row.moduleGroup(), row.moduleArtifact()));
        List<Pkg> run = pkgs(cas, b, runRows);
        List<Pkg> runner = pkgs(cas, b, runnerRows(lock, b, m.dir(), runRows));
        boolean declared = !b.dependencies().of(Scope.PROCESSOR).isEmpty();
        List<Pkg> proc = pkgs(cas, b, ClasspathResolver.moduleRows(lock, Set.of(Scope.PROCESSOR), b, m.dir()));
        List<Pkg> testProc =
                pkgs(cas, b, ClasspathResolver.moduleRows(lock, ClasspathResolver.PROCESSOR_PATH, b, m.dir()));
        List<Pkg> runtime = pkgs(cas, b, ClasspathResolver.moduleRows(lock, ClasspathResolver.RUNTIME, b, m.dir()));
        return new Resolved(lock, "", main, test, run, runner, proc, testProc, runtime, declared, true);
    }

    /** The rows of {@code runRows} only the test platform jk adds reaches, in classpath order. */
    private static List<Lockfile.Artifact> runnerRows(
            Lockfile lock, JkBuild b, Path dir, List<Lockfile.Artifact> runRows) {
        Set<String> only = ClasspathResolver.testRunnerOnlyRows(lock, b, dir);
        if (only.isEmpty()) return List.of();
        List<Lockfile.Artifact> out = new ArrayList<>();
        for (Lockfile.Artifact row : runRows) if (only.contains(row.name())) out.add(row);
        return out;
    }

    /** Lock rows as package files: one per row that names a jar (a checksum). */
    private static List<Pkg> pkgs(Cas cas, JkBuild eff, List<Lockfile.Artifact> rows) throws IOException {
        List<Pkg> out = new ArrayList<>();
        for (Lockfile.Artifact a : rows) {
            String hex = a.checksumHex();
            if (hex == null || hex.length() != 64) continue;
            String g = a.moduleGroup();
            String n = a.moduleArtifact();
            String classifier = "";
            String ext = "jar";
            try {
                PackageId pid = PackageId.parse(a.name());
                classifier = pid.classifier() == null ? "" : pid.classifier();
                ext = extension(pid.type());
            } catch (RuntimeException e) {
                // a row name jk's model does not parse: a plain jar
            }
            String file = a.path() != null && !a.path().isBlank()
                    ? a.path()
                    : n + "-" + a.version() + (classifier.isEmpty() ? "" : "-" + classifier) + "." + ext;
            String id = "maven:" + g + ":" + n + (classifier.isEmpty() ? "" : ":" + classifier);
            Path local = cas.pathFor(hex);
            String url;
            String realm = null;
            long size = 0;
            if (Files.isRegularFile(local)) {
                url = local.toUri().toString();
                size = Files.size(local);
            } else {
                Path m2 = M2Dirs.localRepository()
                        .resolve(g.replace('.', '/'))
                        .resolve(n)
                        .resolve(a.version())
                        .resolve(file);
                if (Files.isRegularFile(m2) && hex.equals(digestOf(m2))) {
                    url = m2.toUri().toString();
                    size = Files.size(m2);
                } else {
                    RepositorySpec repo = repository(eff, a.source());
                    // Through the mirror this machine declares for it, as the solve was.
                    URI base = RepoMirrors.urlFor(repo.name(), repo.url()).orElse(repo.url());
                    String b = base.toString().endsWith("/") ? base.toString() : base + "/";
                    url = b + g.replace('.', '/') + "/" + n + "/" + a.version() + "/" + file;
                    if (Rpc.TIMINGS) {
                        Log.info("pack-host: " + id + "@" + a.version() + " from " + url + " (not in the store; " + m2
                                + (Files.isRegularFile(m2) ? " has another digest)" : " absent)"));
                    }
                    if (!repo.equals(RepositorySpec.MAVEN_CENTRAL)) realm = repo.name();
                }
            }
            out.add(new Pkg(id, a.version(), a.source(), file, url, realm, "sha256:" + hex, size));
        }
        return out;
    }

    /**
     * The file extension of a lock row's Maven type: a type whose artifact is a jar (Maven's
     * {@code test-jar}, {@code bundle}, {@code maven-plugin}, {@code ejb}, …) is {@code jar}; any other
     * is its own ({@code aar}, {@code war}, {@code zip}, netty's {@code tar.gz} GraalVM natives),
     * as jk's locator names the file.
     */
    static String extension(@Nullable String type) {
        if (type == null || type.isBlank()) return "jar";
        return switch (type) {
            case "jar",
                    "test-jar",
                    "bundle",
                    "maven-plugin",
                    "ejb",
                    "ejb-client",
                    "java-source",
                    "javadoc",
                    "eclipse-plugin",
                    "orbit",
                    "hk2-jar",
                    "jdk-module" -> "jar";
            default -> type;
        };
    }

    private record Stamp(long size, long modified) {}

    private record Digested(Stamp stamp, String hex) {}

    /** sha256 of files outside the CAS (Maven's repository), remembered while the file's size and mtime hold. */
    private static final Map<Path, Digested> DIGESTS = new ConcurrentHashMap<>();

    static String digestOf(Path file) throws IOException {
        Stamp st = new Stamp(Files.size(file), Files.getLastModifiedTime(file).toMillis());
        Digested d = DIGESTS.get(file);
        if (d != null && d.stamp().equals(st)) return d.hex();
        String hex = Hashing.sha256Hex(file);
        DIGESTS.put(file, new Digested(st, hex));
        return hex;
    }

    /** The repository a lock row came from: one the manifest declares by that id, else Maven Central. */
    private static RepositorySpec repository(JkBuild eff, @Nullable String source) {
        if (source != null) {
            // jk's workspace lock writes a row's source as <name>+<url>.
            String name = source.contains("+") ? source.substring(0, source.indexOf('+')) : source;
            for (RepositorySpec r : eff.repositories()) {
                if (name.equals(r.name())) return r;
            }
            if (source.contains("+")) {
                String url = source.substring(source.indexOf('+') + 1);
                // A row from Central, as its canonical host or the other that serves it directly.
                if (RepositorySpec.isCentralHost(hostOf(url))) return RepositorySpec.MAVEN_CENTRAL;
                try {
                    return new RepositorySpec(name, URI.create(url));
                } catch (RuntimeException e) {
                    return RepositorySpec.MAVEN_CENTRAL;
                }
            }
        }
        return RepositorySpec.MAVEN_CENTRAL;
    }

    private static @Nullable String hostOf(String url) {
        try {
            return URI.create(url).getHost();
        } catch (IllegalArgumentException e) {
            return null;
        }
    }
}
