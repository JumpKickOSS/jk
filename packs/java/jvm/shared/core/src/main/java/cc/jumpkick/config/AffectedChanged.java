// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;

/**
 * Per-invocation, cross-module carrier for {@code --affected} runs: the changed production types
 * each dirty module classified at compile time ({@code FQC → "ABI" | "BODY"}), readable by every
 * dependent module's test ranking. Shared by every copy of one {@link Session} — the same
 * lifetime discipline as {@link IoLedger}.
 *
 * <p>Ordering: a dependent's {@code run-tests} runs after its dependencies' compiles (their
 * artifacts gate its compile-test), so every classification a module's tests can name is present
 * before that module ranks. Kinds are plain strings so this can live in shared config without a
 * dependency on the engine's class-file types.
 */
public final class AffectedChanged {

    public static final String KIND_ABI = "ABI";
    public static final String KIND_BODY = "BODY";

    private final ConcurrentHashMap<String, String> kinds = new ConcurrentHashMap<>();

    /** Record one changed production type. ABI wins over BODY when both modules vote. */
    public void put(String fqc, String kind) {
        if (fqc == null || fqc.isBlank() || kind == null) return;
        kinds.merge(fqc, kind, (a, b) -> KIND_ABI.equals(a) || KIND_ABI.equals(b) ? KIND_ABI : KIND_BODY);
    }

    /** Immutable view of everything classified so far. */
    public Map<String, String> snapshot() {
        return Map.copyOf(kinds);
    }
}
