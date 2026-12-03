// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.IoLedger;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.ManifestOverlay;
import cc.jumpkick.config.Request;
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
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadError;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.rules.RuleSet;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.model.GuardsConfig;
import cc.jumpkick.run.JkThreads;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.BasicFileAttributes;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Future;
import java.util.concurrent.Semaphore;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * jk's house-rule guards over a guard root ({@link Quality#guard} plans it): the rules jk's {@link
 * GuardRules} loads from {@code jk-guards.toml} (and the packs it extends), judged by jk's {@link
 * LaneRun} lane by lane as jk's engine judges them ({@code PlannerGuards}): the model lane, each
 * member's module lane over the facts of the classes its compile made, the workspace lane over
 * all of them, then the tree lane and its bite evidence. Each red site is an error diagnostic whose
 * {@code data} is jkd's neutral finding (kind {@code rule}); {@code target/jk-guards.sarif} and the
 * per-lane files under {@code target/jk-guards/} are written as jk's are. Every manifest is read as
 * jk's flat text ({@link ManifestOverlay}), as the host reads it.
 *
 * <p>Not done here: the output lane (packaged artefacts and coverage reports in jk's layout), a
 * module's {@code src/guard} suite, baseline tightening, and the engine validations.
 */
final class GuardRun {

    private GuardRun() {}

    /** One member of the root as the spec names it: where it is, its classes and classpath roles. */
    record Module(String rel, Path dir, @Nullable Path classes, List<Path> classpath) {}

    /** Guard runs in this process, each one jk request: what jk derives once per job is derived once per run. */
    private static final AtomicLong RUNS = new AtomicLong(1L << 40); // apart from the host's (one process when merged)

    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Map<String, Object> spec) throws Exception {
        Map<Path, String> texts = new LinkedHashMap<>();
        J.map(spec, "manifests").forEach((k, v) -> texts.put(Path.of(k), String.valueOf(v)));
        // jkd's lock as jk's (Quality.lockView): every lock read of the guard's rules reads these facts.
        String lock = J.str(spec, "lock");
        if (lock != null) {
            Path root = Path.of(J.str(spec, "root", "."));
            // Where the loader looks for the lock, found as it finds it: through the manifests' text.
            Path owned = ManifestOverlay.reading(Map.copyOf(texts), () -> LockPaths.lockFile(root));
            texts.put(root.resolve(ManifestNames.LOCK), lock);
            texts.put(owned, lock);
        }
        // A job request, as jk's engine runs a guard (and the host reads manifests, Manifests.reading):
        // RequestScope then keeps a workspace's member index, units and models for the run, apart
        // for its overlay, instead of deriving them again for every rule and class.
        Request request = Request.of(RUNS.incrementAndGet(), new IoLedger());
        // The diagnostics go to the action's report (Quality.GUARD_DIAGNOSTICS), so a replay of a
        // cached judgement says them again.
        Path report = x.optionalOutput("diagnostics");
        if (report != null) x.spoolDiagnostics();
        try {
            return request.call(() -> ManifestOverlay.reading(texts, () -> judge(x, spec)));
        } finally {
            if (report != null) x.writeDiagnostics(report);
        }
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
        if (J.bool(ask, "explain")) return printed(x, GuardExplain.explain(root, cfg, blankToNull(J.str(ask, "rule"))));

        // jk's own tree declares built-in plugins' tables ([intellij]): registered as the host does,
        // and every manifest parsed again, so no parse another op on this worker made before the
        // registration (one that refused the table) answers for the rules.
        JavaWorkspace.registerFirstPartyPlugins(root);
        JkBuildParser.dropMemos();
        // The starter packs this pack ships, where the loader finds a pinned one by its digest.
        GuardPins.stage(JkDirs.store());
        LoadResult load = GuardRules.load(root, cfg, JkDirs.store());
        for (LoadError w : load.warnings()) diag(x, "warning", "guards", w.render(), null, null);
        if (load.hasErrors()) {
            StringBuilder sb = new StringBuilder("jk-guards.toml did not load; no guard ran");
            for (LoadError e : load.errors()) sb.append("\n  ").append(e.render());
            diag(x, "error", "guards", sb.toString(), null, null);
            return new PackWorkerMain.Outcome(
                    "failed", 1, List.of(), load.errors().size());
        }
        List<Module> modules = modules(x, spec);
        Map<String, FactsIndexing.Ensured> facts = moduleFacts(modules);
        List<Path> moduleDirs = modules.stream().map(Module::dir).toList();

        if (J.bool(ask, "freeze")) return freeze(x, root, ask, modules, facts, moduleDirs);

        Baseline baseline = BaselineFile.read(GuardsPresence.baselineFile(root));
        // The files the text rules can read and the directories they sit in, walked once: the
        // lane verdicts' key below and the reads jkd keys the result over (reads) both cover them.
        TreeCorpus.Scan tree = TreeCorpus.scan(root);
        // jk's lane verdicts (PlannerGuards): a lane that came back green over the same inputs is
        // not judged again; a red one always is. The inputs here are one key for every lane: the
        // rules and baseline, every manifest's text and the lock, every member's facts and the
        // action's inputs, and the tree's corpus (each file's stat, each directory's names).
        Verdicts verdicts = Verdicts.open(x.stateDir(), worldKey(root, spec, load, facts, x.params, tree));
        int red = 0;
        int rules = 0;
        List<String> labels = new ArrayList<>();
        // The model lane: manifests and the lock, no classes.
        Lane[] rootLanes = {Lane.MODEL};
        for (Lane lane : rootLanes) {
            Judged j =
                    lane(x, root, lane, "guard:model", rootContext(lane, root, moduleDirs), load, baseline, verdicts);
            red += j.red;
            rules += j.rules;
            if (j.label != null) labels.add(j.label);
        }
        for (Judged j : moduleLanes(x, root, modules, facts, load, baseline, verdicts)) {
            red += j.red;
            rules += j.rules;
            if (j.label != null && j.red > 0) labels.add(j.label);
        }
        // The workspace lane over every member's facts, then the tree lane (sources) and its bite.
        Map<String, FactsIndexing.Ensured> all = facts;
        EvalContext workspace = new EvalContext(
                Lane.WORKSPACE, root, "", null, moduleDirs, EvalContext.lazy(() -> merged(all)), () -> null, List::of);
        for (Judged j : List.of(
                lane(x, root, Lane.WORKSPACE, "guard:workspace", workspace, load, baseline, verdicts),
                lane(
                        x,
                        root,
                        Lane.TREE,
                        "guard:tree",
                        rootContext(Lane.TREE, root, moduleDirs),
                        load,
                        baseline,
                        verdicts))) {
            red += j.red;
            rules += j.rules;
            if (j.label != null) labels.add(j.label);
        }
        verdicts.save();
        int noBite = missingBites(x, root, load);
        writeSarif(x, root, load);
        int failing = red + noBite;
        String summary = "guards: " + rules + (rules == 1 ? " rule" : " rules") + " over " + modules.size()
                + (modules.size() == 1 ? " member" : " members") + ", "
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

    /** Each member's facts index, where jk's engine keeps it; a member with no classes has none. */
    private static Map<String, FactsIndexing.Ensured> moduleFacts(List<Module> modules) throws Exception {
        Map<String, FactsIndexing.Ensured> facts = new LinkedHashMap<>();
        for (Module m : modules) {
            if (m.classes() == null || !Files.isDirectory(m.classes())) continue;
            // Where jk's engine keeps a module's facts index, so the rules that look an owner up in
            // another module's index (WorkspaceFacts) find it.
            Path dir = BuildLayout.moduleTargetDir(m.dir());
            FactsIndexing.Ensured main = FactsIndexing.ensure(m.classes(), FactsIndexing.indexPath(dir, "main"));
            // A member with no classes (resources only) has nothing to examine, as under jk's engine.
            if (main.tier() != FactsIndexing.Ensured.Tier.ABSENT && main.classes() > 0) facts.put(m.rel(), main);
        }
        return facts;
    }

    /**
     * Each member's module lane over its facts, at most four at once (jk's engine bounds them the
     * same way: each holds a text pass beside its facts); the verdicts in the members' order.
     */
    private static List<Judged> moduleLanes(
            PackWorkerMain.Exec x,
            Path root,
            List<Module> modules,
            Map<String, FactsIndexing.Ensured> facts,
            LoadResult load,
            Baseline baseline,
            Verdicts verdicts)
            throws Exception {
        Semaphore lanes = new Semaphore(4);
        List<Future<Judged>> futures = new ArrayList<>();
        for (Module m : modules) {
            FactsIndexing.Ensured main = facts.get(m.rel());
            if (main == null) continue;
            EvalContext ectx = new EvalContext(
                    Lane.MODULE,
                    root,
                    m.rel().equals(".") ? "" : m.rel(),
                    m.dir(),
                    List.of(m.dir()),
                    EvalContext.lazy(() -> FactsIndexing.load(main)),
                    () -> null,
                    m::classpath,
                    List::of,
                    RuleSet.EMPTY);
            // The run's overlay and request ride onto the pool's thread (ContextPropagator): one
            // overlay for every lane, so RequestScope shares what the lanes derive alike.
            futures.add(JkThreads.platform().submit(() -> {
                lanes.acquire();
                try {
                    return lane(x, root, Lane.MODULE, "guard:module:" + m.rel(), ectx, load, baseline, verdicts);
                } finally {
                    lanes.release();
                }
            }));
        }
        List<Judged> out = new ArrayList<>();
        for (Future<Judged> f : futures) out.add(f.get());
        return out;
    }

    /** A diagnostic for each rule with no evidence that it bites (BiteEvidence); how many. */
    private static int missingBites(PackWorkerMain.Exec x, Path root, LoadResult load) throws IOException {
        int noBite = 0;
        for (BiteEvidence.Missing m : BiteEvidence.missing(root, load.rules())) {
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

    /** What one lane ended with: its red rules, how many rules it judged, its summary. */
    private record Judged(int red, int rules, @Nullable String label) {}

    /**
     * One lane, as jk's engine runs it ({@code PlannerGuards.evaluateLane}): a verdict {@code
     * verdicts} holds for it (green over the same inputs, its evidence files still in place) is
     * replayed, its warnings said again; else it is judged, and a green judgement is kept.
     */
    private static Judged lane(
            PackWorkerMain.Exec x,
            Path root,
            Lane lane,
            String taskId,
            EvalContext bare,
            LoadResult load,
            Baseline baseline,
            Verdicts verdicts)
            throws IOException {
        List<Rule> rules = new ArrayList<>(LaneRun.rulesFor(lane, load.rules(), bare.module()));
        // Like jk guard, this compiles no tests: a rule over test classes waits for a build that does.
        if (lane == Lane.MODULE) rules.removeIf(Evaluators::readsTestClasses);
        if (!LaneRun.judges(lane, rules)) return new Judged(0, 0, null);
        Verdicts.Green kept = verdicts.green(taskId, root);
        if (kept != null) {
            for (List<String> w : kept.warnings()) diag(x, "warning", w.get(0), w.get(1), null, w.get(0));
            return new Judged(0, kept.rules(), kept.label());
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
        String label = GuardMessages.summary(result, rules.size());
        if (result.redReports().isEmpty()) verdicts.keep(taskId, root, rules.size(), label, warnings);
        return new Judged(result.redReports().size(), rules.size(), label);
    }

    /**
     * The guard's inputs as one digest (see {@link #judge}): what a kept green verdict was judged
     * over. Stats, not contents, for the corpus's files, as jk's lane keys stamp sources; the
     * directories the walk entered, so a file added there judges again.
     */
    static String worldKey(
            Path root,
            Map<String, Object> spec,
            LoadResult load,
            Map<String, FactsIndexing.Ensured> facts,
            Map<String, Object> params,
            TreeCorpus.Scan tree)
            throws IOException {
        MessageDigest md = Hashing.newSha256();
        Consumer<String> feed = v -> {
            md.update(v.getBytes(StandardCharsets.UTF_8));
            md.update((byte) 0);
        };
        feed.accept("guard-verdicts/1");
        feed.accept(String.valueOf(J.map(spec, "guard")));
        new TreeMap<>(load.rules().sourceDigests()).forEach((k, v) -> feed.accept("rules:" + k + ":" + v));
        Path baselineFile = GuardsPresence.baselineFile(root);
        feed.accept("baseline:" + (Files.isRegularFile(baselineFile) ? Hashing.sha256Hex(baselineFile) : "-"));
        new TreeMap<>(J.map(spec, "manifests")).forEach((k, v) -> feed.accept("manifest:" + k + ":" + v));
        feed.accept("lock:" + J.str(spec, "lock", "-"));
        new TreeMap<>(facts).forEach((k, v) -> feed.accept("facts:" + k + ":" + v.bodyDigest()));
        for (Map<String, Object> in : J.maps(params, "inputs")) {
            feed.accept("input:" + J.str(in, "role", "") + ":" + J.str(in, "name", "") + ":" + J.str(in, "digest", ""));
        }
        Path abs = root.toAbsolutePath().normalize();
        tree.files()
                .forEach((f, a) -> feed.accept("file:" + abs.relativize(f) + ":" + a.size() + ":"
                        + a.lastModifiedTime().toMillis()));
        tree.dirs().forEach((d, skipped) -> feed.accept("dir:" + abs.relativize(d) + ":" + skipped));
        return Hashing.hex(md.digest());
    }

    /**
     * The green verdicts of the last run over the same inputs, in the action's state directory
     * ({@code guard-verdicts.json}): each lane's rule count, label and skipped-rule warnings, and
     * the evidence files it left (its jsonl and summary) with their digests, which must still be
     * there for the verdict to stand. Any other key starts empty.
     */
    static final class Verdicts {
        record Green(int rules, String label, List<List<String>> warnings) {}

        private final @Nullable Path file;
        private final String key;
        private final Map<String, Object> held;
        private final Map<String, Object> now = new ConcurrentHashMap<>();

        private Verdicts(@Nullable Path file, String key, Map<String, Object> held) {
            this.file = file;
            this.key = key;
            this.held = held;
        }

        static Verdicts open(@Nullable Path stateDir, String key) {
            Path file = stateDir == null ? null : stateDir.resolve("guard-verdicts.json");
            Map<String, Object> held = Map.of();
            if (file != null && Files.isRegularFile(file)) {
                try {
                    Map<String, Object> m = Rpc.asMap(MiniJson.parse(Files.readString(file)));
                    if (key.equals(J.str(m, "key"))) held = J.map(m, "lanes");
                } catch (IOException | RuntimeException unreadable) {
                    // judged afresh
                }
            }
            return new Verdicts(file, key, held);
        }

        @Nullable
        Green green(String taskId, Path root) {
            Map<String, Object> v = J.map(held, taskId);
            if (v.isEmpty()) return null;
            for (Map.Entry<String, Object> e : J.map(v, "evidence").entrySet()) {
                if (!String.valueOf(e.getValue()).equals(digestOrAbsent(Path.of(e.getKey())))) return null;
            }
            List<List<String>> warnings = new ArrayList<>();
            for (Object w : v.get("warnings") instanceof List<?> l ? l : List.of()) {
                if (w instanceof List<?> p && p.size() == 2)
                    warnings.add(List.of(String.valueOf(p.get(0)), String.valueOf(p.get(1))));
            }
            now.put(taskId, v);
            return new Green((int) J.num(v, "rules", 0), J.str(v, "label", ""), warnings);
        }

        void keep(String taskId, Path root, int rules, String label, List<List<String>> warnings) {
            Map<String, Object> evidence = new LinkedHashMap<>();
            Path jsonl = RuleSummaries.dir(root).resolve(taskId.replaceAll("[^A-Za-z0-9._-]", "_") + ".jsonl");
            for (Path f : List.of(jsonl, RuleSummaries.file(root, taskId))) {
                evidence.put(f.toString(), digestOrAbsent(f));
            }
            List<Object> ws = new ArrayList<>(warnings);
            now.put(taskId, J.obj("rules", (long) rules, "label", label, "warnings", ws, "evidence", evidence));
        }

        /** Writes what this run kept and replayed (red lanes drop out), under this run's key. */
        void save() {
            if (file == null) return;
            try {
                Files.createDirectories(file.getParent());
                AtomicWrites.replace(file, MiniJson.write(J.obj("key", key, "lanes", new TreeMap<>(now))));
            } catch (IOException e) {
                // the next run judges afresh
            }
        }

        private static String digestOrAbsent(Path f) {
            try {
                return Files.isRegularFile(f) ? Hashing.sha256Hex(f) : "absent";
            } catch (IOException | RuntimeException e) {
                return "unreadable";
            }
        }
    }

    /** jk's site message without its leading {@code file:line:}, which the diagnostic's location carries. */
    static String siteMessage(RuleReport r, Observation o) {
        String m = GuardMessages.site(r, o);
        if (o.file() == null) return m;
        String at = o.file() + (o.line() > 0 ? ":" + o.line() : "") + ": ";
        return m.startsWith(at) ? m.substring(at.length()) : m;
    }

    private static EvalContext rootContext(Lane lane, Path root, List<Path> modules) {
        return new EvalContext(lane, root, "", null, modules, () -> FactsIndex.EMPTY, () -> null, List::of);
    }

    /** Every member's main facts read as one index: the workspace lane's view. */
    private static FactsIndex merged(Map<String, FactsIndexing.Ensured> facts) throws IOException {
        Map<String, ClassFacts> classes = new LinkedHashMap<>();
        for (FactsIndexing.Ensured e : facts.values()) {
            if (e.tier() == FactsIndexing.Ensured.Tier.ABSENT) continue;
            classes.putAll(FactsIndexing.load(e).classes());
        }
        return new FactsIndex(classes, Map.of(), "");
    }

    /**
     * {@code jk guard freeze <rule> -W <why>}, {@code --retire}, {@code --accept-scope}: jk's {@link
     * Freezer}, judging a module-lane rule over the classes the compiles this plan ran made.
     */
    private static PackWorkerMain.Outcome freeze(
            PackWorkerMain.Exec x,
            Path root,
            Map<String, Object> ask,
            List<Module> modules,
            Map<String, FactsIndexing.Ensured> facts,
            List<Path> moduleDirs)
            throws IOException {
        String rule = J.str(ask, "rule", "");
        if (rule.isBlank()) {
            diag(x, "error", "guards", "jk guard freeze names the rule: jk guard freeze <rule> -W \"why\"", null, null);
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 1);
        }
        Freezer.Result r = Freezer.freeze(
                root,
                rule,
                blankToNull(J.str(ask, "reason")),
                J.bool(ask, "retire"),
                J.bool(ask, "acceptScope"),
                (at, lane, which) -> {
                    if (lane != Lane.MODULE) return Freezer.contexts(at, lane, which);
                    List<EvalContext> out = new ArrayList<>();
                    for (Module m : modules) {
                        String rel = m.rel().equals(".") ? "" : m.rel();
                        FactsIndexing.Ensured main = facts.get(m.rel());
                        if (main == null || !which.applies(rel)) continue;
                        out.add(new EvalContext(
                                lane,
                                at,
                                rel,
                                m.dir(),
                                List.of(m.dir()),
                                EvalContext.lazy(() -> FactsIndexing.load(main)),
                                () -> null,
                                m::classpath));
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
                    x.inputs("classpath:" + rel)));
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
        Path file = RuleSummaries.dir(root).resolve(taskId.replaceAll("[^A-Za-z0-9._-]", "_") + ".jsonl");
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
        diag(x, "info", "guards", r.text().stripTrailing(), null, null);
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
