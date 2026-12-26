// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.guard.explain.RuleSummaries;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.jsonl.MiniJson;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/**
 * The green verdicts of the guard's last run over the same inputs, in the action's state directory
 * ({@code guard-verdicts.json}): each lane's key ({@link LaneKeys}: what it was judged over), the
 * rules it judged, its skipped-rule warnings, and the evidence files it left (its jsonl and
 * summary) with their digests, which must still be there for the verdict to stand.
 */
final class GuardVerdicts {

    /** What a kept verdict says again. */
    record Green(List<List<String>> warnings) {}

    private final @Nullable Path file;
    private final Map<String, Object> held;
    private final Map<String, Object> now = new ConcurrentHashMap<>();

    private GuardVerdicts(@Nullable Path file, Map<String, Object> held) {
        this.file = file;
        this.held = held;
    }

    static GuardVerdicts open(@Nullable Path stateDir) {
        Path file = stateDir == null ? null : stateDir.resolve("guard-verdicts.json");
        Map<String, Object> held = Map.of();
        if (file != null && Files.isRegularFile(file)) {
            try {
                held = Rpc.asMap(MiniJson.parse(Files.readString(file)));
            } catch (IOException | RuntimeException unreadable) {
                // judged afresh
            }
        }
        return new GuardVerdicts(file, held);
    }

    /** The verdict kept of {@code taskId} when it judged {@code rules}, no more and no fewer, over {@code key}; null to judge. */
    @Nullable
    Green green(String taskId, String key, List<Rule> rules) {
        Map<String, Object> v = J.map(held, taskId);
        if (!key.equals(J.str(v, "key")) || !J.strs(v, "rules").equals(ids(rules))) return null;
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

    void keep(String taskId, String key, Path root, List<Rule> rules, List<List<String>> warnings) {
        Map<String, Object> evidence = new LinkedHashMap<>();
        Path jsonl = RuleSummaries.observations(root, taskId);
        for (Path f : List.of(jsonl, RuleSummaries.file(root, taskId))) {
            evidence.put(f.toString(), digestOrAbsent(f));
        }
        List<Object> ws = new ArrayList<>(warnings);
        now.put(taskId, J.obj("key", key, "rules", ids(rules), "warnings", ws, "evidence", evidence));
    }

    /** Writes what this run kept and replayed (red lanes drop out). */
    void save() {
        if (file == null) return;
        try {
            Files.createDirectories(file.getParent());
            AtomicWrites.replace(file, MiniJson.write(new TreeMap<>(now)));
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
}
