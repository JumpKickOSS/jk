// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver.pubgrub;

import cc.jumpkick.jsonl.MiniJson;
import java.util.ArrayDeque;
import java.util.Collections;
import java.util.Deque;
import java.util.IdentityHashMap;
import java.util.Optional;
import java.util.Set;

/**
 * Raised when PubGrub determines that no version assignment satisfies the supplied constraints.
 * Carries the root-level incompatibility that fired so the diagnostics renderer can walk back
 * through the cause DAG and produce a human-readable explanation.
 */
public final class UnsatisfiableException extends RuntimeException {

    private final Incompatibility rootCause;

    public UnsatisfiableException(Incompatibility rootCause) {
        super("no satisfying assignment found");
        this.rootCause = rootCause;
    }

    public UnsatisfiableException(String message, Incompatibility rootCause) {
        super(message);
        this.rootCause = rootCause;
    }

    public Incompatibility rootCause() {
        return rootCause;
    }

    /** The failure as data: the facts it derives from and the declarations behind it. */
    public Conflict conflict() {
        return Conflict.of(rootCause);
    }

    /**
     * A version the failure rests on that metadata lists but no repository serves ({@link
     * Incompatibility.Cause.Unavailable}), as {@code package@version}, or empty when the failure
     * is the constraints' alone: a caller that chose that version's line can retreat from it.
     */
    public Optional<String> unavailable() {
        Set<Incompatibility> seen = Collections.newSetFromMap(new IdentityHashMap<>());
        Deque<Incompatibility> todo = new ArrayDeque<>();
        todo.push(rootCause);
        while (!todo.isEmpty()) {
            Incompatibility at = todo.pop();
            if (!seen.add(at)) continue;
            switch (at.cause()) {
                case Incompatibility.Cause.Unavailable u -> {
                    return Optional.of(u.pkg() + "@" + u.version());
                }
                case Incompatibility.Cause.Derived d -> {
                    todo.push(d.b());
                    todo.push(d.a());
                }
                default -> {}
            }
        }
        return Optional.empty();
    }

    /** {@link #conflict()} as one JSON object, the form a diagnostic carries it in. */
    public String conflictJson() {
        return MiniJson.write(conflict().toMap());
    }
}
