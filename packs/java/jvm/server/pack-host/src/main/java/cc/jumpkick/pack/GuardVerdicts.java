// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.guard.eval.TreeCorpus;
import cc.jumpkick.guard.explain.RuleSummaries;
import cc.jumpkick.guard.extract.FactsIndexing;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.jsonl.MiniJson;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * The green verdicts of the guard's last run over the same inputs, in the action's state directory
 * ({@code guard-verdicts.json}): the rules each lane judged, its skipped-rule warnings, and the
 * evidence files it left (its jsonl and summary) with their digests, which must still be there
 * for the verdict to stand. Any other key starts empty.
 */
final class GuardVerdicts {

    /** What a kept verdict says again. */
    record Green(List<List<String>> warnings) {}

    private final @Nullable Path file;
    private final String key;
    private final Map<String, Object> held;
    private final Map<String, Object> now = new ConcurrentHashMap<>();

    private GuardVerdicts(@Nullable Path file, String key, Map<String, Object> held) {
        this.file = file;
        this.key = key;
        this.held = held;
    }

    static GuardVerdicts open(@Nullable Path stateDir, String key) {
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
        return new GuardVerdicts(file, key, held);
    }

    /** The verdict kept of {@code taskId} when it judged {@code rules}, no more and no fewer; null to judge. */
    @Nullable
    Green green(String taskId, List<Rule> rules) {
        Map<String, Object> v = J.map(held, taskId);
        if (v.isEmpty() || !J.strs(v, "rules").equals(ids(rules))) return null;
        for (Map.Entry<String, Object> e : J.map(v, "evidence").entrySet()) {
            if (!String.valueOf(e.getValue()).equals(digestOrAbsent(Path.of(e.getKey())))) return null;
        }
        List<List<String>> warnings = new ArrayList<>();
        for (Object w : v.get("warnings") instanceof List<?> l ? l : List.of()) {
            if (w instanceof List<?> p && p.size() == 2)
                warnings.add(List.of(String.valueOf(p.get(0)), String.valueOf(p.get(1))));
        }
        now.put(taskId, v);
        return new Green(warnings);
    }

    void keep(String taskId, Path root, List<Rule> rules, List<List<String>> warnings) {
        Map<String, Object> evidence = new LinkedHashMap<>();
        Path jsonl = RuleSummaries.observations(root, taskId);
        for (Path f : List.of(jsonl, RuleSummaries.file(root, taskId))) {
            evidence.put(f.toString(), digestOrAbsent(f));
        }
        List<Object> ws = new ArrayList<>(warnings);
        now.put(taskId, J.obj("rules", ids(rules), "warnings", ws, "evidence", evidence));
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

    private static List<Object> ids(List<Rule> rules) {
        return new ArrayList<>(rules.stream().map(Rule::id).toList());
    }

    private static String digestOrAbsent(Path f) {
        try {
            return Files.isRegularFile(f) ? Hashing.sha256Hex(f) : "absent";
        } catch (IOException | RuntimeException e) {
            return "unreadable";
        }
    }

    /**
     * The guard's inputs as one digest: what a kept green verdict was judged over, and the code that
     * judged and kept it ({@code code} of the spec, this pack's own). Stats, not contents, for the
     * corpus's files, as jk's lane keys stamp sources; the directories the walk entered, so a file
     * added there judges again.
     */
    static String worldKey(
            Path root,
            Map<String, Object> spec,
            LoadResult load,
            Map<String, FactsIndexing.Ensured> facts,
            PackWorkerMain.Exec x,
            TreeCorpus.Scan tree)
            throws IOException {
        MessageDigest md = Hashing.newSha256();
        Consumer<String> feed = v -> {
            md.update(v.getBytes(StandardCharsets.UTF_8));
            md.update((byte) 0);
        };
        feed.accept("code:" + J.str(spec, "code", ""));
        feed.accept(String.valueOf(J.map(spec, "guard")));
        feed.accept("release:" + J.bool(spec, "release"));
        new TreeMap<>(x.env()).forEach((k, v) -> feed.accept("env:" + k + "=" + v));
        new TreeMap<>(load.rules().sourceDigests()).forEach((k, v) -> feed.accept("rules:" + k + ":" + v));
        Path baselineFile = GuardsPresence.baselineFile(root);
        feed.accept("baseline:" + (Files.isRegularFile(baselineFile) ? Hashing.sha256Hex(baselineFile) : "-"));
        new TreeMap<>(J.map(spec, "manifests")).forEach((k, v) -> feed.accept("manifest:" + k + ":" + v));
        feed.accept("lock:" + MiniJson.write(J.map(spec, "lock")));
        new TreeMap<>(facts).forEach((k, v) -> feed.accept("facts:" + k + ":" + v.bodyDigest()));
        for (Map<String, Object> in : J.maps(x.params, "inputs")) {
            feed.accept("input:" + J.str(in, "role", "") + ":" + J.str(in, "name", "") + ":" + J.str(in, "digest", ""));
        }
        Path abs = root.toAbsolutePath().normalize();
        tree.files()
                .forEach((f, a) -> feed.accept("file:" + abs.relativize(f) + ":" + a.size() + ":"
                        + a.lastModifiedTime().toMillis()));
        tree.dirs().forEach((d, skipped) -> feed.accept("dir:" + abs.relativize(d) + ":" + skipped));
        return Hashing.hex(md.digest());
    }
}
