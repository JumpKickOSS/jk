// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.CredentialHelpers;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.forge.ForgeTokens;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.Platform;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.http.PhaseTrace;
import cc.jumpkick.layout.LanguageRuntimes;
import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.m2.MavenSettings;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.Variants;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.repo.HttpTransport;
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.RepoArtifactStore;
import cc.jumpkick.repo.RepoCredentialResolver;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.repo.transport.RepoTransports;
import cc.jumpkick.resolver.CompilerConflict;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import cc.jumpkick.resolver.LockOrchestrator;
import cc.jumpkick.resolver.MemberSolves;
import cc.jumpkick.resolver.ResolveObserver;
import cc.jumpkick.resolver.pubgrub.UnsatisfiableException;
import cc.jumpkick.run.ContextPropagator;
import cc.jumpkick.runtime.LockClosures;
import cc.jumpkick.runtime.LockPipeline;
import cc.jumpkick.runtime.RepoGroupBuilder;
import cc.jumpkick.runtime.ToolPins;
import cc.jumpkick.runtime.base.BuildLogicGroovyHost;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.HashSet;
import java.util.IdentityHashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.Callable;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.function.UnaryOperator;
import org.jspecify.annotations.Nullable;

/**
 * deps/resolve through jk's resolver: {@link LockOrchestrator} (PubGrub per scope, the JUnit
 * launcher injected into the test graph) over Maven Central and this machine's installs, for each
 * member's effective manifest (its siblings' non-optional dependencies folded in by {@link
 * WorkspaceMerge}), then the lock rows of each classpath in order. The pack's lock section
 * ({@link LockSection}) holds every member's rows, which jkd stores without reading.
 *
 * <p>Modes, as the pack contract defines them: {@code frozen} answers from the lock alone and
 * refuses a member it does not cover; {@code lock} keeps the lock's versions as preferences
 * ({@link LockOrchestrator#lockConservative}) and solves what changed; {@code update} solves
 * afresh. A resolve a build follows ({@code builds}) also refuses the lock it made where no build on
 * this machine may use it, and answers that lock all the same: it is right, and others need it.
 *
 * <p>Package files are what jkd fetches: a {@code file:} URL when the jar is already on this
 * machine with the locked digest (jk's content store, the copy jk's store keeps of the repository
 * that served it, or {@code ~/.m2}), else the repository's URL with the repository id as the
 * credentials realm (Maven Central needs none). Offline ({@link #OFFLINE_ENV}) a locked jar on no
 * such path has no URL unless its repository is a loopback one ({@link #reachable}): no step asks
 * a registry for it, and a step that takes it fails there, naming it (a member whose plan takes
 * none of it builds).
 */
final class Resolutions {

    /**
     * A resolved package file: what jkd fetches and keys an action on. Without a {@code url} it is
     * nowhere to be fetched from, because the pack plans offline or, when {@code unavailable} says
     * so, for that reason.
     */
    record Pkg(
            String id,
            String version,
            String source,
            String file,
            @Nullable String url,
            @Nullable String realm,
            String digest,
            long size,
            @Nullable String unavailable) {}

    /**
     * One member's resolution: the lock and its classpaths, in classpath order. {@code testRunner}
     * is the part of {@code testRuntime} only the test platform jk adds reaches ({@link
     * ClasspathResolver#testRunnerOnlyRows}): the test JVM loads it beside jk's runner, apart from the
     * tests' class path. {@code launched} is what {@code jk run} and {@code jk dev} start the program
     * with: {@code runtime}, or with it the development scopes' packages when the member declares any,
     * and optional ones its framework does not ship. {@code warLib} is what of {@code runtime} is in the
     * war's {@code WEB-INF/lib}, empty without a war. {@link Unshipped} says what each of the three is. {@code declaredProcessors} and {@code declaredTestProcessors}:
     * {@link ProcessorTables#declared}, of the main compile and of the tests'.
     */
    record Resolved(
            Lockfile lock,
            List<Pkg> compileMain,
            List<Pkg> compileTest,
            List<Pkg> testRuntime,
            List<Pkg> testRunner,
            List<Pkg> processors,
            List<Pkg> testProcessors,
            List<Pkg> runtime,
            List<Pkg> launched,
            List<Pkg> warLib,
            boolean declaredProcessors,
            boolean declaredTestProcessors) {}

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
        Map<String, Resolved> view = EarlyResolutions.view();
        if (view != null) return view.get(member);
        return byMember.get(member);
    }

    /** Drops the resolution of a member that left the workspace. */
    void forget(String member) {
        byMember.remove(member);
    }

    /** Each member's early resolution while a resolve that asked for them runs. */
    private final EarlyResolutions early = new EarlyResolutions();

    /** {@code then} with {@link #get} answering the early resolutions alone. */
    <T> T early(Callable<T> then) throws Exception {
        return early.plan(then);
    }

    static boolean planningEarly() {
        return EarlyResolutions.planning();
    }

    Map<String, Object> resolve(Map<String, Object> p, PackHostMain.Events ev) throws Exception {
        List<String> noted = Collections.synchronizedList(new ArrayList<>());
        Map<String, Object> answer = SolveNotices.to(noted::add, () -> resolved(p, ev));
        List<Object> diags = new ArrayList<>();
        if (answer.get("diagnostics") instanceof List<?> own) diags.addAll(own);
        for (String line : List.copyOf(noted))
            diags.add(J.obj("severity", "warning", "code", "java:lock", "message", line));
        answer.put("diagnostics", diags);
        return answer;
    }

    private Map<String, Object> resolved(Map<String, Object> p, PackHostMain.Events ev) throws Exception {
        String mode = J.str(p, "mode", "frozen");
        boolean offline = J.bool(p, "offline") || offlineByEnv();
        List<String> ids = J.strs(p, "members");
        List<Object> diags = new ArrayList<>();
        Map<String, Object> section = J.map(p, "lock");
        Map<String, Lockfile> lockIn;
        Set<String> changed = Set.of();
        if (J.bool(p, "repair")) {
            LockSection.Held held = LockSection.held(section);
            lockIn = held.members();
            changed = Set.copyOf(held.changed());
            section = held.guards().isEmpty() ? Map.of() : Map.of("guards", held.guards());
            Object repaired = repaired(held, ids);
            if (repaired != null) diags.add(repaired);
        } else {
            try {
                lockIn = LockSection.members(section);
            } catch (LockSection.Malformed unreadable) {
                // Edited by hand, or a merge left it broken. Resolving on without it would move
                // versions unasked, so only the verb that writes it again does (jk lock).
                diags.add(J.obj(
                        "severity",
                        "error",
                        "code",
                        "java:lock",
                        "message",
                        refused(unreadable.getMessage()) + RELOCK));
                return J.obj("packages", J.list(), "diagnostics", diags, "reads", reads(ids));
            }
        }
        // Members this request does not resolve keep their rows: the section is the workspace's. A
        // changed member's are only what its own solve prefers, and never written back as they are. One
        // that left the workspace, or that changed its name, has none.
        Map<String, Lockfile> lockOut = new TreeMap<>(lockIn);
        lockOut.keySet().removeAll(LockAsk.gone(lockIn.keySet(), ids, J.strs(p, "workspace")));
        lockOut.keySet().removeAll(changed);
        Map<String, Map<String, Object>> packages = new LinkedHashMap<>();
        List<Object> changes = new ArrayList<>();
        ev.emit("label", J.obj("text", "resolving " + ids.size() + (ids.size() == 1 ? " member" : " members")));
        // Early resolutions, when jkd asks: only a lock-mode resolve online (the others download
        // nothing a compile could start ahead of, or move versions as they go).
        early.clear();
        EarlyResolutions.Keep keep = J.bool(p, "early") && "lock".equals(mode) && !offline
                ? (m, eff, rows) ->
                        early.keep(m, eff, () -> rows(JkStores.storeCas(), LockSection.canonical(rows), eff, m), ev)
                : null;
        try {
            return resolveAll(
                    p, ev, mode, offline, section, lockIn, changed, ids, lockOut, packages, diags, changes, keep);
        } finally {
            early.clear(); // an early plan from here on refuses: the answer is the truth
        }
    }

    private static final String RELOCK = "; run `jk lock` to write it again";

    private static String refused(@Nullable String why) {
        return "the Java section of jk-lock.toml cannot be used: " + why;
    }

    /**
     * The warning of a section written again: the members of {@code ids} whose rows were not the ones
     * jk wrote and what of it did not read, or null when there is neither. The message names a few;
     * its data has them all.
     */
    private static @Nullable Map<String, Object> repaired(LockSection.Held held, List<String> ids) {
        List<String> members = held.changed().stream().filter(ids::contains).toList();
        List<String> problems = held.problems();
        if (members.isEmpty() && problems.isEmpty()) return null;
        String message;
        if (held.lost()) {
            message = refused(some(problems, 1)) + "; every version was chosen anew";
        } else {
            List<String> said = new ArrayList<>();
            if (!members.isEmpty())
                said.add("the rows of " + some(members, 3)
                        + " in jk-lock.toml were not the ones jk wrote (a merge or an edit changed them):"
                        + " resolved again, keeping the versions they name where those fit");
            if (!problems.isEmpty())
                said.add("what does not read in the Java section of jk-lock.toml was left out: " + some(problems, 1));
            message = String.join("; ", said);
        }
        return J.obj(
                "severity",
                "warning",
                "code",
                "java:lock",
                "message",
                message,
                "data",
                J.obj("members", members, "problems", problems));
    }

    /** The first {@code most} of {@code all}, and how many more there are. */
    static String some(List<String> all, int most) {
        String first = String.join(", ", all.subList(0, Math.min(most, all.size())));
        return all.size() <= most ? first : first + " and " + (all.size() - most) + " more";
    }

    private Map<String, Object> resolveAll(
            Map<String, Object> p,
            PackHostMain.Events ev,
            String mode,
            boolean offline,
            Map<String, Object> sectionIn,
            Map<String, Lockfile> lockIn,
            Set<String> changed,
            List<String> ids,
            Map<String, Lockfile> lockOut,
            Map<String, Map<String, Object>> packages,
            List<Object> diags,
            List<Object> changes,
            EarlyResolutions.@Nullable Keep keep)
            throws Exception {
        long[] done = {0};
        Set<String> said = new HashSet<>();
        // The members jk update leaves as they are are locked, beside those it moves.
        Set<String> hold = Set.copyOf(J.strs(p, "hold"));
        UnaryOperator<String> modeOf = id -> "update".equals(mode) && hold.contains(id) ? "lock" : mode;
        // The compilers whose versions are known before a solve start now (CompilerWarm), not at
        // their members' turns: never for a frozen or offline resolve, which pin nothing new.
        boolean warmable = !"frozen".equals(mode) && !offline;
        LockAsk ask = new LockAsk(
                mode, offline, J.strs(p, "update"), J.bool(p, "builds"), J.bool(p, "force"), Clock.SYSTEM.instant());
        Set<String> leftOut = new TreeSet<>();
        int[] refused = {0};
        Map<String, Resolved> solved = new LinkedHashMap<>();
        try (CompilerWarm warm = warmable
                ? CompilerWarm.walking(w -> warmCompilers(ids, lockIn, changed, modeOf, w))
                : CompilerWarm.OFF) {
            // Each member's graph is its own solve, reading the others' manifests, never their
            // answers, so up to four run at once (MemberSolves, as the Java jk's workspace lock ran
            // them). Each answer is taken here, in member order, as soon as it and every one before
            // it are in: diagnostics, rows and progress come out as a one-at-a-time pass says them.
            List<MemberSolves.Job<MemberTurn>> jobs = new ArrayList<>(ids.size());
            for (String id : ids) {
                Members.Member m = members.get(id);
                if (m == null) {
                    jobs.add(new MemberSolves.Job<>(
                            0, () -> new MemberTurn(id, null, null, null, List.of(), List.of())));
                    continue;
                }
                Lockfile prior = lockIn.get(id);
                LockAsk own = ask.in(modeOf.apply(id));
                jobs.add(new MemberSolves.Job<>(
                        MemberTurn.charge(m),
                        () -> MemberTurn.of(
                                id,
                                m,
                                prior,
                                own.mode(),
                                told -> resolveMember(m, prior, changed.contains(id), own, warm, keep, told))));
            }
            MemberSolves.forRuntime().runInOrder(jobs, (index, turn) -> {
                Members.Member m = turn.member();
                String id = turn.id();
                if (m == null) {
                    diags.add(J.obj("severity", "error", "message", "member " + id + " was not read"));
                    return;
                }
                for (Map<String, Object> w : turn.warnings()) {
                    String line = J.str(w, "message");
                    // Said once, by the first member that takes the package.
                    if (line == null || !line.startsWith(LockOrchestrator.NO_ROW) || said.add(line)) diags.add(w);
                }
                Resolved r = turn.resolved();
                if (turn.diagnostic() != null) diags.add(turn.diagnostic());
                if (r == null) return;
                if (turn.diagnostic() != null) refused[0]++;
                leftOut.addAll(turn.leftOut());
                byMember.put(id, r);
                solved.put(id, r);
                lockOut.put(id, r.lock());
                MemberTurn.list(packages, id, listed(m, r));
                ev.emit("progress", J.obj("done", ++done[0], "total", ids.size()));
            });
        }
        List<Object> guards = guardLocks.rows(sectionIn, ids, mode, hold, offline, diags);
        // A frozen resolve moves nothing: the section goes back as it came, its rows in the order a merge
        // left them.
        Map<String, Object> section = "frozen".equals(mode) ? sectionIn : LockSection.of(lockOut);
        Map<String, Object> reads = reads(ids);
        Object drifted = SnapshotDrift.of(
                M2Dirs.localRepository(),
                solved.values().stream().map(Resolved::lock).toList(),
                reads);
        if (drifted != null) diags.add(drifted);
        if (!"frozen".equals(mode)) {
            List<Lockfile> made =
                    ids.stream().map(lockOut::get).filter(Objects::nonNull).toList();
            Object lacking = lacking(made);
            if (lacking != null) diags.add(lacking);
            if (!leftOut.isEmpty() && !offline) diags.add(lackingTools(leftOut));
            Object elsewhere = ask.builds() ? null : elsewhere(made);
            if (elsewhere != null) diags.add(elsewhere);
            if (!leftOut.isEmpty()
                    || made.stream().anyMatch(l -> !l.unpublished().isEmpty()))
                reads.put("uncacheable", "what nobody publishes yet is asked for again");
        }
        if (!"frozen".equals(mode) && !guards.isEmpty()) section.put("guards", guards);
        // The section is the answer only where it is whole: not beside a member that did not resolve.
        long errors = diags.stream()
                .filter(d -> d instanceof Map<?, ?> m && "error".equals(m.get("severity")))
                .count();
        boolean whole = errors <= refused[0];
        Object behind = whole ? Behind.warning(Behind.of(hold, members, solved, lockIn)) : null;
        if (behind != null) diags.add(behind); // a section not written leaves nobody behind
        return J.obj(
                "packages",
                new ArrayList<Object>(packages.values()),
                "changes",
                changes.isEmpty() ? null : changes,
                "lock",
                whole && !section.isEmpty() ? section : null,
                "diagnostics",
                diags,
                "reads",
                reads);
    }

    private static Map<String, Object> info(String message) {
        return J.obj("severity", "info", "code", "java:lock", "message", message);
    }

    /** That no build on this machine may use {@code locks}, made for other platforms, or null: a build says it as its error. */
    private static @Nullable Map<String, Object> elsewhere(Collection<Lockfile> locks) {
        for (Lockfile lock : locks) {
            FrozenCoverage.Gap gap = FrozenCoverage.otherPlatforms(lock, Platform.host());
            if (gap != null)
                return info("a build on this machine is refused by this lock: " + gap.what() + "; " + gap.remedy());
        }
        return null;
    }

    /** The tools other platforms' rows go without, as {@link #lacking} says the artifacts. */
    private static Map<String, Object> lackingTools(Set<String> tools) {
        return info("nobody publishes the " + (tools.size() == 1 ? "tool " : "tools ") + String.join("; ", tools)
                + ": a step that runs it on that platform is refused; an online `jk lock` takes it if"
                + " somebody does by then");
    }

    /**
     * What builds on other platforms than this machine's lack in {@code locks}, one fact for the
     * agents' channels, or null: nobody here can act on it, and a build there is refused over it.
     * This machine's own is the solve's warning.
     */
    static @Nullable Map<String, Object> lacking(Collection<Lockfile> locks) {
        Platform host = Platform.host();
        Map<String, Set<String>> platforms = new TreeMap<>();
        for (Lockfile lock : locks) {
            for (Lockfile.Unpublished gap : lock.unpublished()) {
                PackageId id = PackageId.parse(gap.name());
                for (String platform : gap.platforms()) {
                    if (host != null && platform.equals(host.word())) continue;
                    platforms
                            .computeIfAbsent(
                                    id.ga() + " " + gap.version() + " (" + id.classifier() + ")", k -> new TreeSet<>())
                            .add(platform);
                }
            }
        }
        if (platforms.isEmpty()) return null;
        List<String> each = new ArrayList<>();
        platforms.forEach((what, where) -> each.add(what + " for " + String.join(", ", where)));
        return info("no repository publishes " + String.join("; ", each) + ": a build there is refused");
    }

    /** An observer that hands a solve's warnings to {@code warn}. */
    private static ResolveObserver warning(Consumer<String> warn) {
        return new ResolveObserver() {
            @Override
            public void onTotal(int total) {}

            @Override
            public void onPackage(String module, String version) {}

            @Override
            public void onWarning(String line) {
                warn.accept(line);
            }
        };
    }

    /**
     * {@link CompilerWarm}'s walk: each member's compilers whose versions its tool versions give,
     * resolved as its own pinning would (the same repositories, prior lock and tool versions as
     * its solve), one after another. A member this cannot read ahead is left to its turn.
     */
    private void warmCompilers(
            List<String> ids,
            Map<String, Lockfile> lockIn,
            Set<String> changed,
            UnaryOperator<String> modeOf,
            CompilerWarm warm)
            throws InterruptedException {
        Cas cas = JkStores.storeCas();
        for (String id : ids) {
            Members.Member m = members.get(id);
            if (m == null) continue;
            try {
                Lockfile previous = lockIn.get(id);
                JkBuild eff = asks(m, effective(m));
                RepoGroup repos = repositories(eff, cas, jkd, null);
                LanguageRuntimeInject.ToolVersions tools = LockPipeline.toolVersions(
                        eff, "update".equals(modeOf.apply(id)) ? null : previous, repos, LockPipeline.Progress.SILENT);
                for (CompilerPins.Compiler c : CompilerPins.beforeSolve(m, tools)) {
                    warm.closure(
                            m.id(), c, () -> CompilerPins.closure(c, changed.contains(id) ? null : previous, repos));
                }
            } catch (UserConfigParseException unparsed) {
                throw unparsed; // the walk ends; the member's own turn says it
            } catch (RuntimeException e) {
                Log.debug("compilers not started ahead for " + id, e);
            }
        }
    }

    /**
     * Each member's lock in the section request {@code p} brings ({@code lock}); one that cannot be
     * read is the request's failure, saying what to run.
     */
    static Map<String, Lockfile> locks(Map<String, Object> p) {
        try {
            return LockSection.members(J.map(p, "lock"));
        } catch (LockSection.Malformed e) {
            throw new Rpc.Failure(Rpc.REQUEST_FAILED, refused(e.getMessage()) + RELOCK);
        }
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
     * script there lists the script host's jars; and the source roots their manifests and plugins
     * name: the first source of a language there needs its compiler.
     */
    Map<String, Object> reads(List<String> ids) {
        List<Object> files = new ArrayList<>();
        for (Path f : MavenSettings.settingsFiles(BuildEnv.ambient())) {
            files.add(f.toAbsolutePath().normalize().toString());
        }
        files.add(JkDirs.userConfigFile().toAbsolutePath().normalize().toString());
        List<Object> trees = new ArrayList<>();
        for (String id : ids) {
            Members.Member m = members.get(id);
            if (m == null) continue;
            for (String root : Members.declaredRoots(m)) {
                Path p = SiblingGraph.norm(m.dir().resolve(root));
                (Files.isRegularFile(p) ? files : trees).add(p.toString());
            }
        }
        return J.obj("files", files, "trees", trees, "dirs", BuildLogic.readDirs(members, ids, null));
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
        // The root's BOMs and managed pins, and its catalog: a workspace reference no sibling answers
        // is its pin (what jk import writes for a parent POM's dependencyManagement).
        JkBuild root = members.root(m);
        if (!WorkspaceMerge.hasWorkspaceDeps(m.build()) && !Members.folds(root))
            return new WorkspaceMerge.Applied(m.build(), Set.of(), WorkspaceMerge.Lent.NONE);
        // A sibling's classes are read with its language's runtime. A language the member compiles
        // itself has that runtime from its own solve, at its own compiler's version.
        LanguageRuntimes own = LanguageRuntimes.of(m.build(), m.dir());
        Set<String> reached = new HashSet<>();
        for (Members.Member s : members.closure(m.id(), Members.EVERY)) reached.add(s.id());
        List<JkBuild> siblings = new ArrayList<>();
        for (Members.Member s : members.all().values()) {
            if (s.id().equals(m.id())) continue;
            siblings.add(reached.contains(s.id()) ? withRuntimes(s, own) : s.build());
        }
        return WorkspaceMerge.applyToModuleCarrying(root, m.build(), siblings);
    }

    /** {@code s}'s manifest with the runtimes its classes are read with, less those of {@code own}. */
    private static JkBuild withRuntimes(Members.Member s, LanguageRuntimes own) {
        LanguageRuntimes theirs = Langs.handedOut(s);
        LanguageRuntimes missing = new LanguageRuntimes(
                theirs.groovy() && !own.groovy(), theirs.kotlin() && !own.kotlin(), theirs.scala() && !own.scala());
        return LanguageRuntimeInject.withRuntimes(s.build(), missing, LockPipeline.exactTools(s.build()));
    }

    /** The member's resolution: from its lock alone (frozen), else solved now. */
    Resolved resolveMember(Members.Member m, @Nullable Lockfile locked, String mode, boolean offline) throws Exception {
        return resolveMember(m, locked, mode, offline, List.of());
    }

    /**
     * {@link #resolveMember(Members.Member, Lockfile, String, boolean)}; in {@code update} mode with
     * {@code update} named (maven:g:a, g:a or an artifact), only those packages move: their rows
     * leave the prior lock, which seeds the solve as preferences for everything else.
     */
    Resolved resolveMember(
            Members.Member m, @Nullable Lockfile locked, String mode, boolean offline, List<String> update)
            throws Exception {
        if (planningEarly()) {
            // An early plan uses the early resolutions or refuses: never a second solve of a member.
            throw new IllegalStateException("no early resolution of " + m.name());
        }
        Consumer<String> log = line -> Log.info("pack-host: " + line);
        return resolveMember(
                m,
                locked,
                false,
                LockAsk.question(mode, offline, update),
                CompilerWarm.OFF,
                null,
                new LockAsk.Said(log, log, tool -> {}));
    }

    /**
     * {@link #resolveMember(Members.Member, Lockfile, String, boolean, List)}; its compilers' closures
     * are {@code warm}'s when that walker started them ({@link CompilerWarm}), and {@code told} hears
     * what the person should know of the lock it pinned (a floating tool that passed over a
     * release no repository serves yet) and why a build may not use it. With {@code anew}, {@code locked}'s rows are not the ones jk
     * wrote: its versions are preferences, and the closures its plugins, tools and compilers run on
     * are resolved again, never copied, since a list that lost a line reads as a whole one.
     */
    private Resolved resolveMember(
            Members.Member m,
            @Nullable Lockfile locked,
            boolean anew,
            LockAsk ask,
            CompilerWarm warm,
            EarlyResolutions.@Nullable Keep keep,
            LockAsk.Said told)
            throws Exception {
        // Offline for this call alone (Rpc.scoped binds a request's own setting): installing it
        // on the process's session would leave every later request of this host offline.
        if (ask.offline() && !SessionContext.current().config().offlineOr(false)) {
            Session s = SessionContext.current();
            return SessionContext.where(
                    s.withConfig(s.config().withOffline(true)),
                    () -> resolveMember(m, locked, anew, ask.whileOffline(), warm, null, told));
        }
        // An update, as a forced lock, believes no version list from before it began: of a dependency, a compiler or a
        // tool. One asked since answers every member.
        if ((ask.updates() || ask.force() && !ask.frozen())
                && SessionContext.current().revalidate() == null) {
            return MavenMetadataCache.withRevalidation(
                    ask.begun(), () -> resolveMember(m, locked, anew, ask, warm, keep, told));
        }
        List<String> said = Collections.synchronizedList(new ArrayList<>());
        Set<String> leftOut = new TreeSet<>();
        Solved solved;
        try {
            solved = solve(m, locked, anew, ask, warm, keep, said::add, leftOut::add);
        } catch (Exception e) {
            said.forEach(told.warn());
            throw e;
        }
        Map<SourceDeps.Provider, Set<Scope>> reached = reached(m, solved.lock());
        if (!reached.isEmpty()) {
            // The graph reaches an included member through a published artifact: the member takes
            // it as a sibling (classes, dependencies) and resolves again with it. What this solve
            // warned of went with its lock.
            Members.Member with = members.reach(m.id(), reached);
            return resolveMember(with, locked, anew, ask, warm, keep, told);
        }
        FrozenCoverage.Gap gap = ask.builds() && !ask.frozen()
                ? FrozenCoverage.gap(solved.lock(), solved.manifest(), m.dir(), served(m))
                : null;
        if (gap != null) {
            said.removeIf(line -> FrozenCoverage.repeats(line, gap));
            told.refuse().accept(FrozenCoverage.refusal(m.name(), gap));
        }
        if (!ask.frozen()) {
            said.addAll(publishedMembers(m, solved.manifest(), solved.lock()));
            said.addAll(OfflineVersions.chosen(
                    solved.manifest(), m.dir(), solved.lock(), anew ? null : locked, repositories(m)));
        }
        said.forEach(told.warn());
        leftOut.forEach(told.leftOut());
        return rows(JkStores.storeCas(), solved.lock(), solved.manifest(), m);
    }

    /** A member's lock, and the manifest it was solved for. */
    private record Solved(Lockfile lock, JkBuild manifest) {}

    /**
     * What {@code jk lock} would hold of {@code m}'s dependencies, its exact pins read as floors with
     * {@code floors}: the import's question ({@link ImportPins}), which writes no lock and pins no tool.
     */
    Lockfile probe(Members.Member m, boolean floors) throws Exception {
        WorkspaceMerge.Applied applied = applied(m);
        JkBuild eff = asks(m, applied.manifest());
        RepoGroup repos = repositories(m);
        return MemberSolve.orchestrator(
                        repos,
                        m,
                        applied,
                        siblingModules(m),
                        MemberSolve.settings(members, m, eff),
                        MemberSolve.tools(eff, null, repos))
                .withPinsAsFloors(floors)
                .lock(Variants.unionDependencies(eff), List.of(), true, ResolveObserver.NOOP);
    }

    /** One solve of {@code m} as it stands, for {@link #resolveMember}, whose parameters these are. */
    private Solved solve(
            Members.Member m,
            @Nullable Lockfile locked,
            boolean anew,
            LockAsk ask,
            CompilerWarm warm,
            EarlyResolutions.@Nullable Keep keep,
            Consumer<String> warn,
            Consumer<String> leftOut)
            throws Exception {
        List<String> update = ask.update();
        Cas cas = JkStores.storeCas();
        WorkspaceMerge.Applied applied = applied(m);
        JkBuild eff = asks(m, applied.manifest());
        Lockfile lock;
        if (locked != null && ask.frozen()) {
            lock = locked;
            FrozenCoverage.Gap here = FrozenCoverage.platform(lock);
            FrozenCoverage.Gap gap =
                    here != null && ask.builds() ? here : FrozenCoverage.damaged(lock, eff, m.dir(), served(m));
            if (gap != null) throw new IllegalStateException(FrozenCoverage.refusal(m.name(), gap));
            if (here != null) warn.accept(FrozenCoverage.refusal(m.name(), here));
        } else {
            RepoGroup repos = repositories(eff, cas, jkd, null);
            // The lock a lock-mode solve keeps (its compiler and metadata pins included); none on update.
            Lockfile pins = ask.updates() ? null : locked;
            long started = PhaseTrace.start();
            LanguageRuntimeInject.ToolVersions tools = MemberSolve.tools(eff, pins, repos);
            PhaseTrace.mark("pack/resolve-tools", started, "member", m.id());
            started = PhaseTrace.start();
            LockOrchestrator lo = MemberSolve.orchestrator(
                    repos, m, applied, siblingModules(m), MemberSolve.settings(members, m, eff), tools);
            if (keep != null && !ask.updates()) {
                JkBuild solved = eff;
                lo.withMainDecided(rows -> {
                    // A lock no build here may follow is refused at its end: nothing starts on it.
                    if (FrozenCoverage.platform(rows) == null) keep.kept(m, solved, rows);
                });
            }
            boolean some = ask.updates() && !update.isEmpty();
            ResolveObserver warning = warning(warn);
            lo.withAskedSince(ask.begun());
            if (locked != null && !anew) lo.withReplaced(locked);
            try {
                if (locked != null && ("lock".equals(ask.mode()) || some)) {
                    Lockfile prior = locked;
                    if (some) {
                        List<Lockfile.Artifact> kept = new ArrayList<>();
                        for (Lockfile.Artifact a : prior.artifacts()) {
                            if (update.stream().noneMatch(q -> Deps.matches(a, q))) kept.add(a);
                        }
                        prior = prior.withArtifacts(kept);
                    }
                    if (!anew) lo.withHeldRows(prior);
                    lock = lo.lockConservative(Variants.unionDependencies(eff), prior, List.of(), true, warning);
                } else if (locked != null && ask.updates()) {
                    // jk update moves forward: the lock it replaces is a floor, never a preference, and
                    // the repositories' version lists are asked afresh (resolveMember).
                    lock = lo.lockFloating(Variants.unionDependencies(eff), locked, List.of(), true, warning);
                } else {
                    // Every variant value's dependencies at once: one lock serves each selection.
                    lock = lo.lock(Variants.unionDependencies(eff), List.of(), true, warning);
                }
            } catch (UnsatisfiableException e) {
                throw CompilerConflict.explained(
                        e,
                        tools,
                        eff.project(),
                        raised -> MemberSolve.orchestrator(
                                        repos,
                                        m,
                                        applied,
                                        siblingModules(m),
                                        MemberSolve.settings(members, m, eff),
                                        raised)
                                .withAskedSince(ask.begun())
                                .lock(Variants.unionDependencies(eff), List.of(), true, ResolveObserver.NOOP));
            }
            PhaseTrace.mark("pack/resolve-solve", started, "member", m.id());
            lock = MemberSolve.stamped(lock, tools);
            // The member's declared plugins: a plugin row per pinned jar with the closure it
            // forks with, each jar by its digest (data only: nothing of a plugin runs to lock it).
            // A pin the lock holds keeps its bytes; only jk update (all, or the plugin named) moves them.
            if (!eff.plugins().isEmpty()) {
                boolean updating = ask.updates();
                lock = ThirdPartyPlugins.pin(
                        lock,
                        locked,
                        d -> anew
                                || updating
                                        && (update.isEmpty() || update.stream().anyMatch(q -> names(d, q))),
                        m.dir(),
                        eff,
                        repos,
                        note -> Log.info("pack-host: " + note));
            }
            // The tools the member's plugin steps run (protoc, the ANTLR tool, …), pinned by
            // digest as jk lock pins them (tool rows), so a step fetches what the lock names.
            if (Plugins.anyActive(eff, m.dir()) || Bundles.minifiedActive(eff, m.dir())) {
                lock = ToolPins.pin(
                        lock,
                        locked,
                        anew,
                        m.dir(),
                        Map.of(m.dir(), eff),
                        (build, dir) -> repos,
                        ask.begun(),
                        new LockPipeline.Progress() {
                            @Override
                            public void warn(String code, String message) {
                                warn.accept(message);
                            }

                            @Override
                            public void leftOut(String tool) {
                                leftOut.accept(tool);
                            }
                        });
                // The closures a carried plugin resolves for the lock (Quarkus's extensions'
                // deployment closure), each file pinned by digest as jk lock pins it, read off the
                // tools just pinned; a row the previous lock holds for the same inputs is kept
                // without forking the plugin. Its forks load jk's classes: this host's JDK.
                if (PluginShapes.anyLockClosure(eff, m.dir())) {
                    // One member's plugin fork at a time: members solve together, and each fork is a JVM.
                    closureForks.lock();
                    try {
                        lock = closures(
                                lock,
                                anew ? null : locked,
                                m.dir(),
                                eff,
                                build -> repos,
                                PluginShapes.asker(this::sent),
                                ask.offline() || offlineByEnv(),
                                warn);
                    } finally {
                        closureForks.unlock();
                    }
                }
            }
            // What the member's compilers load, by digest (after the plugin tools, which replace the rows).
            started = PhaseTrace.start();
            lock = CompilerPins.pinAll(lock, anew ? null : locked, m, repos, warm, warn);
            PhaseTrace.mark("pack/resolve-compilers", started, "member", m.id());
            // The [java.native] metadata-repository pin (GraalVM's reachability metadata release), as
            // jk lock pins it for a member that builds a native image; none when it builds none.
            // A pin that cannot be resolved now (offline) is left out: the native image's plan says so.
            try {
                if (!ask.offline()) {
                    lock = LockPipeline.withNativePin(m.dir(), lock, pins, repos, LockPipeline.Progress.SILENT);
                } else if (pins != null && pins.nativeMetadata() != null) {
                    lock = lock.withNativeMetadata(pins.nativeMetadata());
                }
            } catch (RuntimeException e) {
                Log.debug("no [java.native] metadata-repository pin for " + m.name(), e);
            }
            // As the next build reads it back: a solve's own lock orders its rows and edges as the
            // solve met them, and a plan over that order (the POM's managed closure) would change its
            // keys once the written lock is read.
            lock = LockSection.canonical(lock);
        }
        return new Solved(lock, eff);
    }

    /**
     * {@code lock} with the closures {@code eff}'s plugins resolve for it, each asked through {@code
     * asker} unless {@code kept} answers it; what a plugin warns of meanwhile is said to {@code warn}.
     */
    static Lockfile closures(
            Lockfile lock,
            @Nullable Lockfile kept,
            Path dir,
            JkBuild eff,
            Function<JkBuild, RepoGroup> repositories,
            LockClosures.Asker asker,
            boolean offline,
            Consumer<String> warn) {
        return LockClosures.pin(
                lock,
                kept,
                false,
                dir,
                Map.of(dir, eff),
                (build, at) -> repositories.apply(build),
                asker,
                Path.of(System.getProperty("java.home")),
                offline,
                new LockPipeline.Progress() {
                    @Override
                    public void warn(String code, String message) {
                        warn.accept(code + ": " + message);
                    }
                });
    }

    /**
     * The classpaths whose packages a resolve lists for {@code m}: its own, and for a member with
     * build variants every value's at once (the lock's union), since a plan may select any of them.
     */
    private List<List<Pkg>> listed(Members.Member m, Resolved r) throws IOException {
        List<Resolved> all = new ArrayList<>(List.of(r));
        if (!m.build().variants().isEmpty())
            all.add(rows(JkStores.storeCas(), r.lock(), Variants.unionDependencies(effective(m)), m));
        List<List<Pkg>> out = new ArrayList<>();
        out.add(hostPackages(JkStores.storeCas(), from(m), BuildLogic.hostJars(m)));
        for (Resolved x : all) {
            out.addAll(List.of(
                    x.compileMain(),
                    x.compileTest(),
                    x.testRuntime(),
                    x.processors(),
                    x.testProcessors(),
                    x.runtime(),
                    x.launched()));
        }
        return out;
    }

    /**
     * The build-logic script host's jars as packages jkd fetches, each verified against its pin:
     * from jk's store or this machine's Maven repository when either holds the pinned bytes, else
     * from Maven Central, or the repository that claims its group, as {@code from} says.
     */
    static List<Pkg> hostPackages(Cas cas, RowRepositories from, List<BuildLogicGroovyHost.PinnedJar> jars)
            throws IOException {
        List<Pkg> out = new ArrayList<>();
        RepositorySpec central = RepositorySpec.MAVEN_CENTRAL;
        for (BuildLogicGroovyHost.PinnedJar jar : jars) {
            String rel =
                    jar.group().replace('.', '/') + "/" + jar.artifact() + "/" + jar.version() + "/" + jar.fileName();
            Path local = cas.pathFor(jar.sha256());
            Path m2 = M2Dirs.localRepository().resolve(rel);
            @Nullable String url;
            String realm = null;
            String unavailable = null;
            long size = 0;
            Path stored = stored(cas, central.name() + "+" + central.url(), rel, jar.sha256());
            if (Files.isRegularFile(local)) {
                url = local.toUri().toString();
                size = Files.size(local);
            } else if (Files.isRegularFile(m2) && jar.sha256().equals(digestOf(m2))) {
                url = m2.toUri().toString();
                size = Files.size(m2);
            } else if (stored != null) {
                url = stored.toUri().toString();
                size = Files.size(stored);
            } else {
                // Not offline's to refuse: the script host is jk's own runtime, fetched as jk's
                // engine fetches it, and the steps that run scripts say what they could not fetch.
                String module = jar.group() + ":" + jar.artifact();
                String source = central.name() + "+" + central.url();
                RowRepositories.From at = from.of(module, jar.version(), source);
                if (at == null) unavailable = from.refusal(module, source);
                url = at == null ? null : at.base() + rel;
                realm = at == null ? null : at.realm();
            }
            out.add(new Pkg(
                    "maven:" + jar.group() + ":" + jar.artifact(),
                    jar.version(),
                    central.name() + "+" + central.url(),
                    jar.fileName(),
                    url,
                    realm,
                    "sha256:" + jar.sha256(),
                    size,
                    unavailable));
        }
        return out;
    }

    /**
     * {@code base}'s lock with the classpaths of {@code m} as the request's variants fold it
     * ({@link VariantPick}): the lock solved every value's dependencies, and the selected value's
     * are its rows.
     */
    Resolved selected(Members.Member m, Resolved base) throws IOException {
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
        for (Members.Member s : members.closure(m.id(), Members.EVERY)) {
            String ga = coordinate(s);
            // As declared: a solve, and the lock it writes, is the same for a release and a snapshot.
            if (ga != null) out.putIfAbsent(ga, s.declaredVersion());
        }
        // An include stands in for its members' coordinates wherever the graph reaches them; one
        // the member does not reach yet joins its siblings once the solve shows it does (reached).
        for (SourceDeps.Provider p : members.providers(m.id()).values()) {
            Members.Member s = members.get(p.member());
            String version = s != null ? s.declaredVersion() : p.version();
            out.putIfAbsent(p.ga(), version == null ? "0.0.0" : version);
        }
        return out;
    }

    /**
     * The included members {@code lock}'s rows reach (an edge of a published artifact onto the
     * coordinate one stands in for) that {@code m} does not reach as a sibling yet, each with the
     * scopes that reach it.
     */
    private Map<SourceDeps.Provider, Set<Scope>> reached(Members.Member m, Lockfile lock) {
        Map<String, SourceDeps.Provider> provides = members.providers(m.id());
        Map<SourceDeps.Provider, Set<Scope>> out = new LinkedHashMap<>();
        if (provides.isEmpty()) return out;
        Set<String> have = new HashSet<>();
        for (Members.Member s : members.closure(m.id(), Members.EVERY)) have.add(s.id());
        // Its own dependencies (and those its siblings fold in) on a coordinate an include provides.
        for (Map.Entry<Scope, List<Dependency>> e :
                applied(m).manifest().dependencies().byScope().entrySet()) {
            for (Dependency d : e.getValue()) {
                if (d.isWorkspace() || d.isPath() || d.isGit() || d.isFile()) continue;
                SourceDeps.Provider p = provides.get(d.module());
                if (p == null || have.contains(p.member())) continue;
                Scope sc = e.getKey();
                if (Members.EVERY.contains(sc))
                    out.computeIfAbsent(p, k -> EnumSet.noneOf(Scope.class)).add(sc);
            }
        }
        for (Lockfile.Artifact a : lock.artifacts()) {
            for (String dep : a.deps()) {
                String[] parts = dep.split(":", 3);
                if (parts.length < 2) continue;
                SourceDeps.Provider p = provides.get(parts[0] + ":" + parts[1]);
                if (p == null || have.contains(p.member())) continue;
                out.computeIfAbsent(p, k -> EnumSet.noneOf(Scope.class)).addAll(a.scopes());
            }
        }
        out.replaceAll((p, scopes) -> edgesFor(scopes));
        return out;
    }

    /**
     * The scopes a member reached in {@code scopes} is a sibling in: main alone where that is on the
     * class paths of the others, the tests' for one only a processor reaches.
     */
    private static Set<Scope> edgesFor(Set<Scope> scopes) {
        if (scopes.contains(Scope.EXPORT)
                || scopes.contains(Scope.MAIN)
                || scopes.containsAll(Set.of(Scope.RUNTIME, Scope.PROVIDED))) return Set.of(Scope.MAIN);
        Set<Scope> out = EnumSet.copyOf(scopes);
        out.retainAll(Members.EVERY);
        return out.isEmpty() ? Set.of(Scope.TEST) : out;
    }

    /**
     * What to say of the members of this workspace whose published jars {@code lock} gives {@code m}: a
     * published artifact depends on them, and {@code m} does not reach them as siblings, so it runs
     * the release and not their sources. One {@code m} declares itself is its own choice, and one
     * that builds on {@code m} could not be reached.
     */
    List<String> publishedMembers(Members.Member m, JkBuild manifest, Lockfile lock) {
        Map<String, Lockfile.Artifact> rows = new HashMap<>();
        List<Lockfile.Artifact> classPath = lock.on(LockView.TEST).rows();
        for (Lockfile.Artifact a : classPath) rows.put(a.moduleGroup() + ":" + a.moduleArtifact(), a);
        for (List<Dependency> declared : manifest.dependencies().byScope().values()) {
            for (Dependency d : declared) rows.remove(d.module());
        }
        List<String> out = new ArrayList<>();
        for (Members.Member s : new TreeMap<>(members.all()).values()) {
            String ga = coordinate(s);
            Lockfile.Artifact row = ga == null ? null : rows.get(ga);
            if (row == null || s.id().equals(m.id()) || s.id().startsWith("@") || members.reaches(s.id(), m.id()))
                continue;
            String via = classPath.stream()
                    .filter(a -> a.deps().stream().anyMatch(d -> d.equals(ga) || d.startsWith(ga + ":")))
                    .map(a -> a.moduleGroup() + ":" + a.moduleArtifact())
                    .findFirst()
                    .orElse("a dependency");
            out.add(m.name() + " runs the published " + ga + " " + row.version() + " that " + via
                    + " depends on, not member " + s.id() + "; to run the member, write " + s.name()
                    + ".workspace = true in its dependencies");
        }
        return out;
    }

    /**
     * The {@code group:artifact}s the workspace serves {@code m}, which its lock has no row for: the
     * siblings it reaches, and its own (commons-text, a test dependency of commons-lang, depends
     * on commons-lang).
     */
    Set<String> served(Members.Member m) {
        Set<String> out = new HashSet<>(siblingModules(m).keySet());
        String own = coordinate(m);
        if (own != null) out.add(own);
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
        RowRepositories from = from(m);
        // A row a sibling serves (a lock written before siblings were substituted, kept frozen) is
        // the sibling's classes on these classpaths, never a published jar beside them; the
        // processor path runs published tools apart from the workspace and keeps it.
        Set<String> served = siblingModules(m).keySet();
        Function<List<Lockfile.Artifact>, List<Lockfile.Artifact>> own = rs -> {
            if (!served.isEmpty()) rs.removeIf(row -> served.contains(row.moduleGroup() + ":" + row.moduleArtifact()));
            return rs;
        };
        List<Pkg> main = pkgs(
                cas, from, own.apply(ClasspathResolver.moduleRows(lock, ClasspathResolver.COMPILE_MAIN, eff, m.dir())));
        List<Pkg> test = pkgs(
                cas, from, own.apply(ClasspathResolver.moduleRows(lock, ClasspathResolver.COMPILE_TEST, eff, m.dir())));
        List<Lockfile.Artifact> runRows =
                own.apply(ClasspathResolver.moduleRows(lock, ClasspathResolver.TEST, eff, m.dir()));
        runRows.removeIf(row -> eff.build().testExcludesDependency(row.moduleGroup(), row.moduleArtifact()));
        List<Pkg> run = pkgs(cas, from, runRows);
        List<Pkg> runner = pkgs(cas, from, runnerRows(lock, eff, m.dir(), runRows));
        List<Pkg> proc = processors(cas, from, lock, eff, m, false);
        List<Pkg> testProc = processors(cas, from, lock, eff, m, true);
        Unshipped unshipped = Unshipped.of(eff, m.dir(), lock);
        List<Pkg> runtime =
                pkgs(cas, from, own.apply(ClasspathResolver.moduleRows(lock, unshipped.ships(), eff, m.dir())));
        List<Pkg> launched = runsWithMore(eff, unshipped)
                ? pkgs(cas, from, own.apply(ClasspathResolver.moduleRows(lock, unshipped.launches(), eff, m.dir())))
                : runtime;
        List<Pkg> warLib = eff.build().war() == null
                ? List.of()
                : pkgs(cas, from, own.apply(ClasspathResolver.moduleRows(lock, unshipped.warLib(), eff, m.dir())));
        return new Resolved(
                lock,
                main,
                test,
                run,
                runner,
                proc,
                testProc,
                runtime,
                launched,
                warLib,
                ProcessorTables.declared(eff, false),
                ProcessorTables.declared(eff, true));
    }

    /** Whether {@code jk run} starts the program with entries of its own tables that it does not ship. */
    private static boolean runsWithMore(JkBuild eff, Unshipped unshipped) {
        for (Scope scope : unshipped.launches().scopes()) {
            for (Dependency d : eff.dependencies().of(scope)) {
                if (unshipped.launches().takes(scope, d) && !unshipped.ships().takes(scope, d)) return true;
            }
        }
        return false;
    }

    /** The packages of the main compile's processor path, or of the tests' ({@link ProcessorTables}). */
    private static List<Pkg> processors(
            Cas cas, RowRepositories from, Lockfile lock, JkBuild eff, Members.Member m, boolean tests)
            throws IOException {
        if (!ProcessorTables.any(eff, tests)) return List.of();
        return pkgs(cas, from, ClasspathResolver.moduleRows(lock, ProcessorTables.of(eff, tests), eff, m.dir()));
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
     * environment, Maven's {@code settings.xml} {@code <server>}, the forge's token (which jkd holds
     * too, {@link JkdFetch.Caller#forgeToken}); each name-keyed source only when something the project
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
        Found found = find(realm, url);
        // The registry refused it: a helper's value is dropped, so the helper prints another.
        if (J.bool(p, "refused")
                && CredentialHelpers.produced(found.login().secret())
                && CredentialHelpers.forget(found.login().secret())) {
            found = find(realm, url);
        }
        Set<Path> files = new LinkedHashSet<>(found.files());
        files.addAll(MavenSettings.loginFiles());
        files.add(JkDirs.userConfigFile());
        for (Members.Member m : members.all().values()) {
            Path root = members.workspaceDir(m.id());
            if (root != null) files.add(root.resolve(ManifestNames.MANIFEST));
            if (m.build().repositories().stream().anyMatch(r -> r.name().equals(realm))) {
                files.add(m.dir().resolve(ManifestNames.MANIFEST));
            }
        }
        Map<String, Object> out = answer(found);
        // jkd keeps the answer while none of these changes, one that is not there coming to be included.
        out.put("files", files.stream().map(f -> f.toAbsolutePath().toString()).toList());
        return out;
    }

    private static Map<String, Object> answer(Found found) {
        return switch (found.login()) {
            case RepoCredential.Basic b -> J.obj("scheme", "basic", "username", b.username(), "secret", b.password());
            case RepoCredential.Bearer b -> J.obj("scheme", "bearer", "secret", b.token());
            // One there is and that was not sent: the refusal that follows says so, not that there is none.
            case RepoCredential.Anonymous a -> found.unsent() == null ? J.obj() : J.obj("unsent", found.unsent());
        };
    }

    /**
     * The login jkd sends {@code url} under {@code realm}, its store's first: for a plugin whose own
     * client asks the repository. Without jkd, what this process finds.
     */
    private RepoCredential sent(@Nullable String realm, URI url) {
        JkdFetch.Caller through = jkd;
        return through == null ? login(realm, url) : through.login(realm, url);
    }

    /**
     * The login a request to {@code url} under {@code realm} needs, as {@link #credsLookup} says. One
     * that is declared and cannot be read (an unset {@code ${VAR}}, a file open to others) is thrown,
     * naming it: jkd says so when the repository then refuses the request.
     */
    RepoCredential login(@Nullable String realm, URI url) {
        return find(realm, url).login();
    }

    /**
     * A login, of an anonymous one the login found and not sent ({@link RepoCredentialResolver#unsent}),
     * and the secret files read for it.
     */
    private record Found(RepoCredential login, @Nullable String unsent, Set<Path> files) {}

    private Found find(@Nullable String realm, URI url) {
        // The caller's shell (bound as jk's request shell by the host), then this process's.
        Function<String, @Nullable String> env = BuildEnv.ambient();
        Optional<RepoCredential> inline = Optional.empty();
        if (realm != null) {
            List<RepositorySpec> declared = new ArrayList<>(members.reading());
            for (Members.Member m : members.all().values()) declared.addAll(asks(m).repositories());
            for (RepositorySpec r : declared) {
                if (r.name().equals(realm)
                        && RepositorySpec.sameOrigin(r.url(), url)
                        && r.credentialOpt().isPresent()) {
                    inline = r.credentialOpt();
                }
            }
        }
        JkdFetch.Caller through = jkd;
        ForgeTokens tokens = through == null ? ForgeTokens.NONE : through::forgeToken;
        RepoCredentialResolver resolver = RepoCredentialResolver.withEnv(env, tokens);
        RepoCredential login = resolver.resolve(realm, url, inline);
        return new Found(login, resolver.unsent(), resolver.files());
    }

    /**
     * Whether {@code jk update}'s {@code query} ({@code maven:g:a}, {@code g:a}, the alias) names
     * the plugin {@code d}.
     */
    static boolean names(PluginDeclaration d, String query) {
        String q = query.startsWith("maven:") ? query.substring("maven:".length()) : query;
        return q.equals(d.coordinate()) || q.equals(d.alias()) || q.equals(d.coordinateWithVersion());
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
     * {@code m}'s manifest naming every repository a request for the member is asked of, the
     * workspace root's first ({@link MemberSolve#repositories}). Its dependencies are as written: a
     * workspace reference nothing answers is no matter of its repositories.
     */
    JkBuild asks(Members.Member m) {
        return asks(m, m.build());
    }

    private JkBuild asks(Members.Member m, JkBuild eff) {
        return MemberSolve.repositories(members, m, eff);
    }

    /**
     * The repositories everything fetched for {@code m} is asked of: its dependencies, compilers,
     * plugins and their tools, rule packs. The one way from a member to a fetch, so a repository the
     * workspace root declares, and the groups it claims, count for each. They are merged as jk's
     * engine does ({@link RepoGroupBuilder}): the manifests' {@code [java.repositories]} ({@link
     * #asks}) over the user's config ({@code <jk home>/config.toml}) over jk's public baseline, each
     * routed through the mirror that stands in for it ({@code mirror-of} tables, {@code
     * settings.xml} mirrors), with their group bindings, policies and blocked entries, then this
     * machine's installs. Nothing here holds a credential: each remote request goes through jkd,
     * which adds its login for the repository's or mirror's id or host ({@link JkdFetch}); without
     * jkd's fetch, requests go out anonymously.
     */
    RepoGroup repositories(Members.Member m) {
        // A carried value reads as null, not unbound, on a pool thread no plan started.
        Map<Members.Member, RepoGroup> planned = PLANNED.isBound() ? PLANNED.get() : null;
        return planned == null ? repositories(m, null) : planned.computeIfAbsent(m, k -> repositories(k, null));
    }

    /**
     * The repositories of the members a plan being made has asked about, put together once
     * for all its actions; carried onto the pool threads the plan reaches.
     */
    private static final ScopedValue<Map<Members.Member, RepoGroup>> PLANNED = ScopedValue.newInstance();

    static {
        ContextPropagator.carry(PLANNED);
    }

    /** {@code plan}, with each member's {@link #repositories(Members.Member)} put together once. */
    static <T> T planning(Callable<T> plan) throws Exception {
        return ScopedValue.where(PLANNED, Collections.synchronizedMap(new IdentityHashMap<>()))
                .call(plan::call);
    }

    /** {@link #repositories(Members.Member)}, telling {@code stale} of a version list its repository did not answer for. */
    RepoGroup repositories(Members.Member m, JkdFetch.@Nullable StaleList stale) {
        return repositories(asks(m), JkStores.storeCas(), jkd, stale);
    }

    /** Where the files {@code m}'s lock rows pin are fetched from. */
    RowRepositories from(Members.Member m) {
        return new RowRepositories(() -> asks(m), eff -> repositories(eff, JkStores.storeCas(), jkd, null));
    }

    /**
     * What the declared plugins of a member still being read are fetched through: {@link
     * #repositories(Members.Member)} but for the other members' repositories, which may not be read yet.
     */
    static RepoGroup whileReading(Members members, String id, Path dir, JkBuild build) {
        JkBuild eff = MemberSolve.repositories(members, id, dir, build, false);
        members.reading(id, eff.repositories());
        return repositories(eff, JkStores.storeCas(), JkdHttp.caller(), null);
    }

    /**
     * What is looked up for a member about to be made in {@code dir} (a template's versions): the
     * repositories of the workspace it joins, whose manifest is the nearest one above, over the user's.
     */
    static RepoGroup forNewMember(Path dir, JkdFetch.@Nullable Caller through) {
        for (Path at = dir; at != null; at = at.getParent()) {
            Path manifest = at.resolve(ManifestNames.MANIFEST);
            if (!Files.isRegularFile(manifest)) continue;
            try {
                return repositories(JkBuildParser.parseShared(manifest), JkStores.storeCas(), through, null);
            } catch (IOException e) {
                throw new UncheckedIOException(e);
            }
        }
        return withoutMember(through);
    }

    /** The repositories a request with no member in hand is asked of: the user's over the public baseline. */
    static RepoGroup withoutMember(JkdFetch.@Nullable Caller through) {
        return declared(List.of(), through);
    }

    /** As {@link #withoutMember}, under {@code repositories}, which a plan carried to a worker. */
    static RepoGroup declared(List<RepositorySpec> repositories, JkdFetch.@Nullable Caller through) {
        JkBuild none = JkBuildParser.parseLocal(
                "name = \"tools\"\nversion = \"0.0.0\"\n", JkDirs.tmp().resolve(ManifestNames.MANIFEST));
        return repositories(none.withRepositories(repositories), JkStores.storeCas(), through, null);
    }

    private static RepoGroup repositories(
            JkBuild eff, Cas cas, JkdFetch.@Nullable Caller through, JkdFetch.@Nullable StaleList stale) {
        return RepoGroupBuilder.buildWithoutCredentials(
                eff,
                cas,
                JkdFetch.shell(through),
                (id, own) -> through == null || !(own instanceof HttpTransport)
                        ? own
                        : new JkdFetch(through, id, own, cas.root().resolve("metadata"), stale));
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
    private static List<Pkg> pkgs(Cas cas, RowRepositories from, List<Lockfile.Artifact> rows) throws IOException {
        List<Pkg> out = new ArrayList<>();
        for (Lockfile.Artifact a : rows) {
            String hex = a.checksumHex();
            if (hex == null || hex.length() != 64) continue;
            String g = a.moduleGroup();
            String n = a.moduleArtifact();
            RowFile row = RowFile.of(a);
            String classifier = row.classifier();
            String ext = row.ext();
            String named = row.name();
            String file = a.path() != null && !a.path().isBlank() ? a.path() : named;
            // A snapshot's build has a name of its own at its repository alone: here it is the version's.
            String here = Versions.isNonUniqueSnapshot(a.version()) ? named : file;
            String id = "maven:" + g + ":" + n + (classifier.isEmpty() ? "" : ":" + classifier);
            Path local = cas.pathFor(hex);
            @Nullable String url;
            String realm = null;
            String unavailable = null;
            long size = 0;
            if (Files.isRegularFile(local)) {
                url = local.toUri().toString();
                size = Files.size(local);
            } else {
                Path m2 = RowFile.dirIn(M2Dirs.localRepository(), a).resolve(here);
                Path stored =
                        stored(cas, a.source(), g.replace('.', '/') + "/" + n + "/" + a.version() + "/" + here, hex);
                if (Files.isRegularFile(m2) && hex.equals(digestOf(m2))) {
                    url = m2.toUri().toString();
                    size = Files.size(m2);
                } else if (stored != null) {
                    url = stored.toUri().toString();
                    size = Files.size(stored);
                } else {
                    // Through the mirror this machine declares for it, as the solve was.
                    RowRepositories.From at = from.of(g + ":" + n, a.version(), a.source());
                    if (at == null) {
                        url = null;
                        unavailable = from.refusal(g + ":" + n, a.source());
                    } else if (RepoTransports.objectStore(URI.create(at.base()))) {
                        // Its requests are signed here, not by jkd: fetched now, for jkd to take from this machine.
                        try {
                            Path got = from.fetched(
                                    new Coordinate(g, n, a.version(), classifier.isEmpty() ? null : classifier, ext),
                                    hex);
                            url = got.toUri().toString();
                            size = Files.size(got);
                        } catch (IOException e) {
                            url = null;
                            unavailable = e.getMessage();
                        }
                    } else {
                        url = reachable(at.base() + g.replace('.', '/') + "/" + n + "/" + a.version() + "/" + file);
                        realm = at.realm();
                    }
                    if (Rpc.TIMINGS) {
                        Log.info("pack-host: " + id + "@" + a.version() + " from " + SafeUri.forMessage(url)
                                + " (not in the store; " + m2
                                + (Files.isRegularFile(m2) ? " has another digest)" : " absent)"));
                    }
                }
            }
            out.add(new Pkg(id, a.version(), a.source(), file, url, realm, "sha256:" + hex, size, unavailable));
        }
        return out;
    }

    /**
     * The copy jk's store keeps of {@code rel} from the repository {@code source} (a lock row's
     * {@code <name>+<url>}) when it holds {@code sha256}, else null: a jar a resolve fetched, or a
     * store seeded by copying, whose bytes the content store does not hold under their digest.
     */
    static @Nullable Path stored(Cas cas, String source, String rel, String sha256) throws IOException {
        Optional<Path> copy = RepoArtifactStore.forSource(cas.root(), source).locate(rel);
        return copy.isPresent() && sha256.equalsIgnoreCase(digestOf(copy.get())) ? copy.get() : null;
    }

    /**
     * {@code url}, or null while {@link #OFFLINE_ENV} keeps the pack off the network and it is not
     * a loopback repository's (as {@link JkdFetch} refuses it): a package with no URL is fetched by
     * no one, and the step that takes it fails there, naming it.
     */
    static @Nullable String reachable(String url) {
        if (!offlineByEnv()) return url;
        try {
            return RepositorySpec.loopback(URI.create(url).getHost()) ? url : null;
        } catch (IllegalArgumentException e) {
            return null;
        }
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

    private record Digested(String stamp, String hex) {}

    /**
     * sha256 of files outside the CAS (Maven's repository), remembered while the file keeps its
     * {@link FileStamp} (a same-size rewrite with its modification time put back does not keep it),
     * and only from a stamp that was not racy.
     */
    private static final Map<Path, Digested> DIGESTS = new ConcurrentHashMap<>();

    static String digestOf(Path file) throws IOException {
        return digestOf(file, Clock.SYSTEM.millis(), FileStamp.CHANGE_TIMES);
    }

    /** {@link #digestOf(Path)} at {@code now}, with the stamp read by change time or, without, by content. */
    static String digestOf(Path file, long now, boolean changeTimes) throws IOException {
        FileStamp st = FileStamp.of(file, now, changeTimes);
        String content = st.sha256();
        if (content != null) return content;
        Digested d = DIGESTS.get(file);
        if (d != null && d.stamp().equals(st.text())) return d.hex();
        String hex = Hashing.sha256Hex(file);
        if (st.racy()) DIGESTS.remove(file);
        else DIGESTS.put(file, new Digested(st.text(), hex));
        return hex;
    }
}
