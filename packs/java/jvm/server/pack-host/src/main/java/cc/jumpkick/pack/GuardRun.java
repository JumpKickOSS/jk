// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.ReleaseVerb;
import cc.jumpkick.config.Request;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.guard.baseline.Baseline;
import cc.jumpkick.guard.baseline.BaselineFile;
import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.eval.EvalContext;
import cc.jumpkick.guard.eval.Evaluators;
import cc.jumpkick.guard.eval.Freezer;
import cc.jumpkick.guard.eval.GuardMessages;
import cc.jumpkick.guard.eval.LaneRun;
import cc.jumpkick.guard.eval.Outcome;
import cc.jumpkick.guard.eval.RuleReport;
import cc.jumpkick.guard.eval.TreeCorpus;
import cc.jumpkick.guard.explain.BiteEvidence;
import cc.jumpkick.guard.explain.GuardExplain;
import cc.jumpkick.guard.explain.RuleSummaries;
import cc.jumpkick.guard.explain.SarifWriter;
import cc.jumpkick.guard.extract.FactsIndexing;
import cc.jumpkick.guard.extract.WorkspaceFacts;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadError;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.HeldLock;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.GuardsConfig;
import cc.jumpkick.run.JkThreads;
import java.io.IOException;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Future;
import java.util.concurrent.Semaphore;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * jk's house-rule guards over a guard root ({@link Quality#guard} plans it): the rules jk's {@link
 * GuardRules} loads from {@code jk-guards.toml} (and the packs it extends), judged by jk's {@link
 * LaneRun} lane by lane as jk's engine judges them: the model lane, each
 * member's module lane over the facts of the classes its compile made, the workspace lane over
 * all of them, then the tree lane and its bite evidence. Each red site is an error diagnostic whose
 * {@code data} is jkd's neutral finding (kind {@code rule}); {@code target/jk-guards.sarif} and the
 * per-lane files under {@code target/jk-guards/} are written as jk's are. The spec
 * holds the digest of every manifest, which are read from the tree.
 *
 * <p>Not done here: the output lane (packaged artefacts and coverage reports in jk's layout), commit
 * rules and rules over test classes, each a warning per run ({@link Evaluators#unjudged}), a module's
 * {@code src/guard} suite (the plan warns of one: {@link Quality#warnSuites}), baseline tightening,
 * and the engine validations.
 */
final class GuardRun {

    private GuardRun() {}

    /** The input role, before the member's path, of a directory of sources the build generated for its compile. */
    static final String GENERATED = "generated:";

    /** One member of the root as the spec names it: where it is, its classes and classpath roles. */
    record Module(String rel, Path dir, @Nullable Path classes, List<Path> classpath, List<Path> generated) {
        /** The module as rules and baseline entries name it. */
        String name() {
            return rel.equals(".") ? "" : rel;
        }
    }

    /**
     * What a guard run judges: the root, its modules, and what this plan's compiles made of them
     * ({@code facts}, by module; one with no classes is not in it). A judging run and a freeze take
     * their contexts from here alike.
     */
    private record Tree(
            Path root, List<Module> modules, Map<String, FactsIndexing.Ensured> facts, WorkspaceFacts workspace) {

        List<Path> dirs() {
            return modules.stream().map(Module::dir).toList();
        }

        /** The context of a lane over the whole root; the workspace lane reads every module's classes. */
        EvalContext over(Lane lane) {
            Supplier<FactsIndex> classes =
                    lane == Lane.WORKSPACE ? EvalContext.lazy(() -> workspace.merged(dirs())) : () -> FactsIndex.EMPTY;
            return new EvalContext(lane, root, "", null, dirs(), classes, () -> null, this::classpath)
                    .withWorkspace(workspace);
        }

        /** The context of {@code m}'s module lane, or null when its compile made no classes. */
        @Nullable
        EvalContext of(Module m) {
            FactsIndexing.Ensured main = facts.get(m.rel());
            if (main == null) return null;
            return new EvalContext(
                            Lane.MODULE,
                            root,
                            m.name(),
                            m.dir(),
                            List.of(m.dir()),
                            EvalContext.lazy(() -> FactsIndexing.load(main)),
                            () -> null,
                            m::classpath)
                    .withWorkspace(workspace);
        }

        /** Every module's classes and classpath, each entry once: what a rule's fixture compiles against. */
        List<Path> classpath() {
            Set<Path> out = new LinkedHashSet<>();
            for (Module m : modules) if (m.classes() != null) out.add(m.classes());
            for (Module m : modules) out.addAll(m.classpath());
            return List.copyOf(out);
        }
    }

    /** Guard runs in this process, each one jk request: what jk derives once per job is derived once per run. */
    private static final AtomicLong RUNS = new AtomicLong(1L << 40); // apart from the host's (one process when merged)

    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        // A job request, as jk's engine runs a guard (and the host reads manifests, Manifests.reading):
        // RequestScope then keeps a workspace's member index, units and models for the run instead of
        // deriving them again for every rule and class.
        Request request = Request.of(RUNS.incrementAndGet(), new IoLedger());
        // The diagnostics go to the action's report (Quality.GUARD_DIAGNOSTICS), so a replay of a
        // cached judgement says them again.
        Path report = x.optionalOutput("diagnostics");
        if (report != null) x.spoolDiagnostics();
        try {
            // What every rule that reads the workspace's lock reads.
            Lockfile lock = GuardLock.read(J.map(spec, "lock"));
            Session session = SessionContext.current()
                    .withReleaseVerb(J.bool(spec, "release") ? ReleaseVerb.RELEASE : ReleaseVerb.NONE);
            return request.call(() -> RequestShell.where(
                    shell(x), () -> SessionContext.where(session, () -> HeldLock.holding(lock, () -> judge(x, spec)))));
        } finally {
            if (report != null) x.writeDiagnostics(report);
        }
    }

    /**
     * The caller's environment, as far as the guard is keyed on it. {@code CI} is always there: unset
     * would read this worker's own, which is the daemon's.
     */
    private static Map<String, String> shell(PackWorkerMain.Exec x) {
        Map<String, String> env = new LinkedHashMap<>(x.env());
        env.putIfAbsent("CI", "");
        return env;
    }

    private static PackWorkerMain.Outcome judge(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Path root = Path.of(J.str(spec, "root", "."));
        Map<String, Object> ask = J.map(spec, "guard");
        GuardsConfig cfg;
        try {
            cfg = JkBuildParser.guardsConfig(root.resolve(ManifestNames.MANIFEST));
        } catch (RuntimeException e) {
            cfg = GuardsConfig.ABSENT;
        }
        String schema = J.str(ask, "schema");
        if (schema != null && !schema.isBlank()) return printed(x, GuardExplain.schema(schema));
        // The starter packs this pack ships, where the loader finds a pinned one by its digest.
        GuardPins.stage(JkDirs.store());
        if (J.bool(ask, "explain")) {
            return printed(x, GuardExplain.explain(root, cfg, blankToNull(J.str(ask, "rule")), JkDirs.store()));
        }

        LoadResult load = GuardRules.load(root, cfg, JkDirs.store());
        for (LoadError w : load.warnings()) diag(x, "warning", "guards", w.render(), null, null);
        if (load.hasErrors()) {
            StringBuilder sb = new StringBuilder("jk-guards.toml did not load; no guard ran");
            for (LoadError e : load.errors()) sb.append("\n  ").append(e.render());
            diag(x, "error", "guards", sb.toString(), null, null);
            return new PackWorkerMain.Outcome(
                    "failed", 1, List.of(), load.errors().size());
        }
        Tree at = tree(x, root, modules(x, spec));
        if (J.bool(ask, "freeze")) return freeze(x, ask, at);

        // Said on every run: whoever wrote the rule believes it holds.
        for (Rule r : load.rules().rules().values()) {
            String why = Evaluators.unjudged(r);
            if (why != null) diag(x, "warning", r.id(), "not judged: " + why, null, r.id());
        }
        Baseline baseline = BaselineFile.read(GuardsPresence.baselineFile(root));
        // The files the text rules can read and the directories they sit in, walked once: the
        // lane verdicts' key below and the reads jkd keys the result over (reads) both cover them.
        TreeCorpus.Scan tree = TreeCorpus.scan(root);
        // jk's lane verdicts: a lane that came back green over the same inputs is
        // not judged again; a red one always is. The inputs here are one key for every lane: the
        // rules and baseline, every manifest's text and the lock, every member's facts and the
        // action's inputs, and the tree's corpus (each file's stat, each directory's names).
        GuardVerdicts verdicts =
                GuardVerdicts.open(x.stateDir(), GuardVerdicts.worldKey(root, spec, load, at.facts(), x, tree));
        Lanes lanes = new Lanes(x, root, load, baseline, verdicts, ConcurrentHashMap.newKeySet());
        int red = 0;
        int rules = 0;
        List<Judged> judged = new ArrayList<>();
        // The model lane: manifests and the lock, no classes.
        judged.add(lanes.judge("guard:model", at.over(Lane.MODEL)));
        judged.addAll(moduleLanes(lanes, at));
        // The workspace lane over every member's facts, then the tree lane (sources) and its bite.
        judged.add(lanes.judge("guard:workspace", at.over(Lane.WORKSPACE)));
        judged.add(lanes.judge("guard:tree", at.over(Lane.TREE)));
        for (Judged j : judged) {
            red += j.red;
            rules += j.rules;
        }
        verdicts.save();
        RuleSummaries.keep(root, lanes.ran());
        int noBite = missingBites(x, at, load);
        writeSarif(x, root, load);
        int failing = red + noBite;
        String summary = "guards: " + rules + (rules == 1 ? " rule" : " rules") + " over "
                + at.modules().size()
                + (at.modules().size() == 1 ? " member" : " members") + ", "
                + (failing == 0 ? "clean" : failing + " red");
        QualityOps.summary(x, "guards", summary);
        if (failing > 0) return new PackWorkerMain.Outcome("failed", 1, List.of(), failing);
        // A corpus file added, removed or written while the lanes ran may be one they did not
        // read as it is now: the result is not kept (jkd also refuses a read file written since
        // the run began, but not a listing that moved).
        if (!sameTree(tree, TreeCorpus.scan(root))) {
            return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0, "the tree changed while the guards ran");
        }
        x.reads = reads(root, tree);
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    /**
     * What a judgement read beyond its key, as jkd's {@code ExecuteResult.reads}: every file the
     * corpus walk met (by content: the text rules' corpus, and the binaries beside it, which an
     * {@code api} rule may read), the listing of every directory the corpus walk entered less the child
     * directories it skipped (so a file added anywhere the text rules look moves the key), the
     * baseline and the rules file (absent counts), and the listing of the lane evidence the no-bite
     * judgement reads ({@link RuleSummaries#dir}), so a run after {@code target} is gone judges
     * again and writes it back.
     */
    static Map<String, Object> reads(Path root, TreeCorpus.Scan tree) {
        List<Object> files = new ArrayList<>();
        for (Path f : tree.files().keySet()) files.add(f.toString());
        Path baseline = GuardsPresence.baselineFile(root).toAbsolutePath().normalize();
        Path rules = GuardsPresence.rulesFile(root).toAbsolutePath().normalize();
        if (!tree.files().containsKey(baseline)) files.add(baseline.toString());
        if (!tree.files().containsKey(rules)) files.add(rules.toString());
        List<Object> dirs = new ArrayList<>();
        tree.dirs()
                .forEach((d, skipped) -> dirs.add(J.obj(
                        "path", d.toString(), "except", skipped.isEmpty() ? null : new ArrayList<Object>(skipped))));
        dirs.add(J.obj(
                "path", RuleSummaries.dir(root).toAbsolutePath().normalize().toString()));
        return J.obj("files", files, "dirs", dirs);
    }

    /**
     * Whether two walks of the corpus saw the same files, at the same size and time, in the same
     * directories. A skipped directory that came or went is no change of the corpus (the run itself
     * makes the root's {@code target}).
     */
    static boolean sameTree(TreeCorpus.Scan before, TreeCorpus.Scan after) {
        if (!before.dirs().keySet().equals(after.dirs().keySet())
                || !before.files().keySet().equals(after.files().keySet())) return false;
        for (Map.Entry<Path, BasicFileAttributes> e : before.files().entrySet()) {
            BasicFileAttributes a = e.getValue();
            BasicFileAttributes b = after.files().get(e.getKey());
            if (a.size() != b.size() || !a.lastModifiedTime().equals(b.lastModifiedTime())) return false;
        }
        return true;
    }

    /**
     * The modules and their facts: an index per module of the classes its compile made, kept in the
     * action's state so an unchanged module is not read again. A module with no classes (resources
     * only) has none, and nothing to examine.
     */
    private static Tree tree(PackWorkerMain.Exec x, Path root, List<Module> modules) throws IOException {
        Path state = x.stateDir();
        if (state == null) throw new Rpc.Failure(Rpc.INVALID_PARAMS, "the guard was given no state directory");
        Map<String, FactsIndexing.Ensured> facts = new LinkedHashMap<>();
        Map<Path, WorkspaceFacts.Compiled> compiled = new LinkedHashMap<>();
        for (Module m : modules) {
            if (m.classes() == null || !Files.isDirectory(m.classes())) continue;
            Path index = state.resolve("facts").resolve(URLEncoder.encode(m.rel(), StandardCharsets.UTF_8) + ".idx");
            FactsIndexing.Ensured main = FactsIndexing.ensure(m.classes(), index);
            if (main.classes() == 0) continue;
            facts.put(m.rel(), main);
            compiled.put(m.dir(), new WorkspaceFacts.Compiled(main, m.generated()));
        }
        return new Tree(root, modules, facts, new WorkspaceFacts(compiled));
    }

    /**
     * Each member's module lane over its facts, at most four at once (jk's engine bounds them the
     * same way: each holds a text pass beside its facts); the verdicts in the members' order.
     */
    private static List<Judged> moduleLanes(Lanes lanes, Tree at) throws Exception {
        Semaphore room = new Semaphore(4);
        List<Future<Judged>> futures = new ArrayList<>();
        for (Module m : at.modules()) {
            EvalContext ctx = at.of(m);
            if (ctx == null) continue;
            // The run's lock and request ride onto the pool's thread (ContextPropagator), so
            // RequestScope shares what the lanes derive alike.
            futures.add(JkThreads.platform().submit(() -> {
                room.acquire();
                try {
                    return lanes.judge("guard:module:" + m.rel(), ctx);
                } finally {
                    room.release();
                }
            }));
        }
        List<Judged> out = new ArrayList<>();
        for (Future<Judged> f : futures) out.add(f.get());
        return out;
    }

    /**
     * A diagnostic for each rule with no evidence that it bites ({@link BiteEvidence}), and how many;
     * a warning for each signature no module resolved.
     */
    private static int missingBites(PackWorkerMain.Exec x, Tree at, LoadResult load) throws IOException {
        int noBite = 0;
        BiteEvidence evidence = BiteEvidence.of(at.root(), load.rules(), at::classpath);
        for (BiteEvidence.Unresolved u : evidence.unresolved()) {
            diag(
                    x,
                    "warning",
                    u.rule().id(),
                    "not judged: " + u.signature() + " names a type no module, dependency or JDK class has; "
                            + "correct it, or take it out of `signatures`",
                    null,
                    u.rule().id());
        }
        for (BiteEvidence.Missing m : evidence.missing()) {
            noBite++;
            diag(
                    x,
                    "error",
                    m.rule().id(),
                    GuardMessages.noBite(m.rule(), m.note()),
                    null,
                    m.rule().id());
        }
        return noBite;
    }

    /** The run's SARIF report beside jk's; a write that fails is a warning, not a red guard. */
    private static void writeSarif(PackWorkerMain.Exec x, Path root, LoadResult load) {
        try {
            SarifWriter.write(root, load.rules(), BaselineFile.read(GuardsPresence.baselineFile(root)));
        } catch (IOException e) {
            diag(
                    x,
                    "warning",
                    "guards",
                    "could not write " + SarifWriter.SARIF_FILE + ": " + e.getMessage(),
                    null,
                    null);
        }
    }

    /** What one lane ended with: its red rules, and how many rules it judged. */
    private record Judged(int red, int rules) {}

    /** The lanes of one run: what each judges with, and the task ids of those that judged or were replayed. */
    private record Lanes(
            PackWorkerMain.Exec x,
            Path root,
            LoadResult load,
            Baseline baseline,
            GuardVerdicts verdicts,
            Set<String> ran) {

        /**
         * One lane, as jk's engine runs it: a verdict {@code verdicts} holds for it (green over the same
         * inputs, its evidence files still in place) is replayed, its warnings said again; else it is
         * judged, and a green judgement is kept.
         */
        Judged judge(String taskId, EvalContext bare) throws IOException {
            Lane lane = bare.lane();
            List<Rule> rules = new ArrayList<>(LaneRun.rulesFor(lane, load.rules(), bare.module()));
            rules.removeIf(r -> Evaluators.unjudged(r) != null);
            if (!LaneRun.judges(lane, rules)) return new Judged(0, 0);
            ran.add(taskId);
            GuardVerdicts.Green kept = verdicts.green(taskId, rules);
            if (kept != null) {
                for (List<String> w : kept.warnings()) diag(x, "warning", w.get(0), w.get(1), null, w.get(0));
                return new Judged(0, rules.size());
            }
            EvalContext ectx = bare.withRules(load.rules());
            LaneRun.Result result;
            try {
                result = LaneRun.run(lane, rules, ectx, baseline);
            } finally {
                ectx.closeHierarchy();
            }
            writeJsonl(root, taskId, result);
            for (RuleReport r : result.redReports()) {
                if (r.outcome() == Outcome.VIOLATIONS) {
                    for (Observation o : r.fresh()) diag(x, root, "error", r.id(), siteMessage(r, o), o, r.id());
                } else {
                    diag(x, "error", r.id(), GuardMessages.outcome(r), null, r.id());
                }
            }
            List<List<String>> warnings = new ArrayList<>();
            for (RuleReport r : result.skippedReports()) {
                diag(x, "warning", r.id(), GuardMessages.outcome(r), null, r.id());
                warnings.add(List.of(r.id(), GuardMessages.outcome(r)));
            }
            if (result.redReports().isEmpty()) verdicts.keep(taskId, root, rules, warnings);
            return new Judged(result.redReports().size(), rules.size());
        }
    }

    /** jk's site message without its leading {@code file:line:}, which the diagnostic's location carries. */
    static String siteMessage(RuleReport r, Observation o) {
        String m = GuardMessages.site(r, o);
        if (o.file() == null) return m;
        String at = o.file() + (o.line() > 0 ? ":" + o.line() : "") + ": ";
        return m.startsWith(at) ? m.substring(at.length()) : m;
    }

    /**
     * {@code jk guard freeze <rule> -W <why>}, {@code --retire}, {@code --accept-scope}: jk's {@link
     * Freezer}, judging the rule in the contexts the run above judges it in.
     */
    private static PackWorkerMain.Outcome freeze(PackWorkerMain.Exec x, Map<String, Object> ask, Tree at)
            throws IOException {
        String rule = J.str(ask, "rule", "");
        if (rule.isBlank()) {
            diag(x, "error", "guards", "jk guard freeze names the rule: jk guard freeze <rule> -W \"why\"", null, null);
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        }
        Freezer.Result r = Freezer.freeze(
                at.root(),
                rule,
                blankToNull(J.str(ask, "reason")),
                J.bool(ask, "retire"),
                J.bool(ask, "acceptScope"),
                (root, lane, which) -> {
                    if (Evaluators.unjudged(which) != null) return List.of();
                    if (lane != Lane.MODULE) return List.of(at.over(lane));
                    List<EvalContext> out = new ArrayList<>();
                    for (Module m : at.modules()) {
                        EvalContext ctx = which.applies(m.name()) ? at.of(m) : null;
                        if (ctx != null) out.add(ctx);
                    }
                    return out;
                });
        if (r.error() != null) {
            diag(x, "error", "guards", r.error(), null, rule);
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        }
        String what = J.bool(ask, "retire")
                ? "retired " + r.accepted() + " baseline entries of " + rule
                : r.accepted() == 0 && r.rebased() == 0
                        ? rule + ": nothing new to accept"
                        : "accepted " + r.accepted() + " sites of " + rule
                                + (r.rebased() > 0 ? ", " + r.rebased() + " populations rebased" : "");
        QualityOps.summary(x, "guards", what + " (" + r.total() + " baseline entries)");
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    private static List<Module> modules(PackWorkerMain.Exec x, Map<String, Object> spec) {
        List<Module> out = new ArrayList<>();
        for (Map<String, Object> m : J.maps(spec, "modules")) {
            String rel = J.str(m, "rel", ".");
            List<Path> classes = x.inputs("classes:" + rel);
            out.add(new Module(
                    rel,
                    Path.of(J.str(m, "dir", ".")),
                    classes.isEmpty() ? null : classes.getFirst(),
                    x.inputs("classpath:" + rel),
                    x.inputs(GENERATED + rel)));
        }
        return out;
    }

    /** The lane's observations as jk writes them ({@code target/jk-guards/<lane>.jsonl}), and its summary. */
    private static void writeJsonl(Path root, String taskId, LaneRun.Result result) throws IOException {
        Files.createDirectories(RuleSummaries.dir(root));
        StringBuilder sb = new StringBuilder();
        for (RuleReport r : result.reports()) {
            for (Observation o : r.fresh())
                sb.append(GuardMessages.jsonl(r, o, true)).append('\n');
            for (Observation o : r.baselined())
                sb.append(GuardMessages.jsonl(r, o, false)).append('\n');
        }
        Path file = RuleSummaries.observations(root, taskId);
        if (sb.length() == 0) {
            Files.deleteIfExists(file);
        } else {
            AtomicWrites.replace(file, sb.toString());
        }
        RuleSummaries.write(root, taskId, result);
    }

    private static PackWorkerMain.Outcome printed(PackWorkerMain.Exec x, GuardExplain.Result r) {
        if (r.error() != null) {
            diag(x, "error", "guards", r.error(), null, null);
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        }
        diag(x, "notice", "guards", r.text().stripTrailing(), null, null); // the answer asked for
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }

    private static void diag(
            PackWorkerMain.Exec x,
            String severity,
            String code,
            String message,
            @Nullable Observation o,
            @Nullable String rule) {
        diag(x, Path.of("."), severity, code, message, o, rule);
    }

    /** A diagnostic; a site's file ({@code o}) is relative to {@code root}. */
    private static void diag(
            PackWorkerMain.Exec x,
            Path root,
            String severity,
            String code,
            String message,
            @Nullable Observation o,
            @Nullable String rule) {
        Map<String, Object> d = J.obj("severity", severity, "code", "guard:" + code, "message", message);
        if (o != null && o.file() != null) {
            String file = Path.of(o.file()).isAbsolute()
                    ? o.file()
                    : root.resolve(o.file()).normalize().toString();
            d.put("location", o.line() > 0 ? J.obj("file", file, "line", o.line()) : J.obj("file", file));
        }
        if (rule != null) d.put("data", J.obj("kind", "rule", "id", rule, "summary", o == null ? null : o.detail()));
        x.event("diagnostic", J.obj("diagnostic", d));
    }

    private static @Nullable String blankToNull(@Nullable String s) {
        return s == null || s.isBlank() ? null : s;
    }
}
