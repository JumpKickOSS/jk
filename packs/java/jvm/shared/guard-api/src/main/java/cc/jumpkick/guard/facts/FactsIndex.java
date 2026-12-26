// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.facts;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;

/**
 * One source set's facts, keyed by class. Built by the engine's extractor, written and read through
 * {@link FactsFormat}, queried by rules and guard tests. Immutable.
 *
 * @param bodyDigest sha256 of the serialized class table — content-derived and portable, the
 *     material a lane's action key is built from
 * @param stamps per class file {@code relPath → size:mtimeNanos}, the local change detector that
 *     lets an unchanged module skip every read
 */
public record FactsIndex(Map<String, ClassFacts> classes, Map<String, String> stamps, String bodyDigest) {

    public static final FactsIndex EMPTY = new FactsIndex(Map.of(), Map.of(), "");

    public FactsIndex {
        classes = Collections.unmodifiableMap(new TreeMap<>(classes));
        stamps = Collections.unmodifiableMap(new TreeMap<>(stamps));
    }

    public Optional<ClassFacts> classNamed(String internalName) {
        return Optional.ofNullable(classes.get(internalName));
    }

    /** Sorted class facts. */
    public List<ClassFacts> classList() {
        return new ArrayList<>(classes.values());
    }

    /** Packages declared by this index's classes. */
    public Set<String> packages() {
        Set<String> out = new TreeSet<>();
        for (ClassFacts c : classes.values()) out.add(c.packageName());
        return out;
    }

    public FactsIndex withStamps(Map<String, String> newStamps, String digest) {
        return new FactsIndex(classes, newStamps, digest);
    }
}
