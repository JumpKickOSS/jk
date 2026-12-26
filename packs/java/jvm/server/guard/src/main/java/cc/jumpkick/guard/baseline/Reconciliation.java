// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.baseline;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import org.jspecify.annotations.Nullable;

/**
 * One rule's observations against its baseline.
 *
 * <p>Sites: an observed fingerprint with an entry is {@code baselined}; without one it is {@code
 * fresh} (red); an entry nobody observed is {@code stale} and is dropped on tightening. Several
 * observations of one fingerprint (a lambda folded onto its method, one {@code depend} site per ban
 * pattern) are one site and one entry, never a duplicate block. Metrics: a
 * unit that has not moved past its entry in the bad direction is baselined, and the entry follows
 * a move in the good direction; past it is fresh; a unit with no entry and no bound breach is
 * nothing. Which direction is bad, and how far a unit may drift either way and still hold, is the
 * rule's {@link Tolerance}. Population: recorded when the rule ran
 * clean-or-baselined; a run examining under 80 % of it is {@code scope-shrunk} and the baseline is
 * left alone — a shrink is a question, not a fact.
 */
public record Reconciliation(
        String ruleId,
        String lane,
        List<Observation> fresh,
        List<Observation> baselined,
        List<Entry> stale,
        RuleBaseline tightened,
        boolean tighteningNeeded,
        @Nullable String scopeShrunk,
        Map<String, Long> observedPopulation,
        RuleBaseline before) {

    static final double SCOPE_FLOOR = 0.8;

    /** The whole-rule lane. */
    public static Reconciliation of(
            String ruleId, RuleBaseline before, List<Observation> observed, Map<String, Long> population) {
        return of(ruleId, before, observed, population, "");
    }

    /**
     * Lane {@code lane}'s observations against its own slice of the rule's baseline: the other
     * lanes' entries and populations are carried through untouched.
     */
    public static Reconciliation of(
            String ruleId, RuleBaseline before, List<Observation> observed, Map<String, Long> population, String lane) {
        return of(ruleId, before, observed, population, lane, Tolerance.CAP);
    }

    /** As above, reading metric entries through {@code tolerance}. */
    public static Reconciliation of(
            String ruleId,
            RuleBaseline before,
            List<Observation> observed,
            Map<String, Long> population,
            String lane,
            Tolerance tolerance) {
        String shrunk = scopeShrunk(before.population(lane), population);
        Map<String, Entry> byKey = new LinkedHashMap<>();
        List<Entry> slice = before.entries(lane);
        for (Entry e : slice) byKey.put(e.key(), e);
        Map<String, Observation> distinct = new LinkedHashMap<>();
        // Two units may share a key (equal-arity overloads, same-named methods in nested classes of
        // one file): the worst of them is the one the entry is judged by, never just the first.
        for (Observation o : observed) {
            distinct.merge(
                    o.key(),
                    o,
                    (was, now) ->
                            was.isMetric() && now.isMetric() && tolerance.worse(value(now), value(was)) ? now : was);
        }
        List<Observation> fresh = new ArrayList<>();
        List<Observation> baselined = new ArrayList<>();
        List<Entry> kept = new ArrayList<>();
        Set<String> seen = distinct.keySet();
        for (Observation o : distinct.values()) {
            Entry e = byKey.get(o.key());
            if (e == null) {
                fresh.add(o);
            } else if (o.isMetric() && e instanceof Entry.Metric m) {
                double v = o.value() == null ? 0 : o.value();
                if (tolerance.worse(v, m.value())) {
                    fresh.add(o);
                    kept.add(m);
                } else {
                    baselined.add(o);
                    kept.add(tolerance.better(v, m.value()) ? new Entry.Metric(m.unit(), v, m.reason()) : m);
                }
            } else {
                baselined.add(o);
                kept.add(e);
            }
        }
        List<Entry> stale = new ArrayList<>();
        for (Entry e : slice) if (!seen.contains(e.key())) stale.add(e);
        // The population is the floor a shrunken scope is judged against, not a measurement to keep
        // current: a tightening may raise it and never lowers it (shrinks under the floor's 20 % would
        // add up unseen), growth alone does not write it, and only a freeze accepts a smaller one.
        boolean entriesChanged = !stale.isEmpty()
                || !before.withLane(lane, before.population(lane), kept)
                        .entries(lane)
                        .equals(slice);
        boolean unrecorded = before.population(lane).isEmpty() && !population.isEmpty();
        boolean tightening = shrunk == null && (entriesChanged || unrecorded);
        RuleBaseline after = before.withLane(
                lane, tightening ? raised(before.population(lane), population) : before.population(lane), kept);
        return new Reconciliation(ruleId, lane, fresh, baselined, stale, after, tightening, shrunk, population, before);
    }

    /** {@code recorded}, each unit at least what was observed {@code now}. */
    private static Map<String, Long> raised(Map<String, Long> recorded, Map<String, Long> now) {
        Map<String, Long> out = new TreeMap<>(recorded);
        now.forEach((unit, n) -> out.merge(unit, n, Math::max));
        return out;
    }

    private static double value(Observation o) {
        return o.value() == null ? 0 : o.value();
    }

    private static @Nullable String scopeShrunk(Map<String, Long> recorded, Map<String, Long> now) {
        for (var e : recorded.entrySet()) {
            long was = e.getValue();
            long is = now.getOrDefault(e.getKey(), 0L);
            if (was > 0 && is < Math.ceil(was * SCOPE_FLOOR)) return e.getKey() + ": " + was + " → " + is;
        }
        return null;
    }

    /**
     * What {@code freeze} writes: the baseline as it was recorded, grown by every fresh observation
     * in this lane with {@code reason} — a metric unit past its entry replaces it. Nothing else moves:
     * stale entries, followed metrics and populations are the engine's tightening, not the freeze's.
     * The lane's population becomes what was observed when none was recorded, or with {@code
     * acceptScope}, as the new floor.
     */
    public RuleBaseline frozen(String reason, boolean acceptScope) {
        Map<String, Entry> byKey = new LinkedHashMap<>();
        for (Entry e : before.entries(lane)) byKey.put(e.key(), e);
        for (Observation o : fresh) {
            byKey.put(
                    o.key(),
                    o.isMetric()
                            ? new Entry.Metric(o.key(), o.value() == null ? 0 : o.value(), reason, lane)
                            : new Entry.Site(o.key(), reason, lane));
        }
        Map<String, Long> recorded = before.population(lane);
        Map<String, Long> population = acceptScope || recorded.isEmpty() ? new TreeMap<>(observedPopulation) : recorded;
        return before.withLane(lane, population, new ArrayList<>(byKey.values()));
    }

    /**
     * This verdict with the baseline left as it was and the scope floor unjudged: a lane whose view
     * cannot prove an entry gone, or a population smaller, reports the same sites and writes nothing.
     */
    public Reconciliation withheld() {
        if (!tighteningNeeded && scopeShrunk == null) return this;
        return new Reconciliation(
                ruleId, lane, fresh, baselined, stale, before, false, null, observedPopulation, before);
    }

    public boolean red() {
        return !fresh.isEmpty() || scopeShrunk != null;
    }
}
