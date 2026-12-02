// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import java.util.ArrayList;
import java.util.List;

/** What a migration says of a version the translated lock moved from the Java jk's lock. */
final class LockMoves {

    private LockMoves() {}

    /** {@code row}'s move from the old lock's {@code was}, with its {@linkplain #reason reason}. */
    static String line(Lockfile now, Lockfile.Artifact row, Lockfile.Artifact was) {
        return row.name() + " " + was.version() + " -> " + row.version() + " (" + reason(now, row) + ")";
    }

    /**
     * Why the translated lock holds {@code row} at its version rather than the old lock's: the
     * platform that manages it, else the packages whose dependency on it the new lock records (each
     * at its version, the version it asked for being the row's), else the manifest's own word.
     */
    static String reason(Lockfile now, Lockfile.Artifact row) {
        if (row.pinnedBy() != null && !row.pinnedBy().isBlank()) return "managed at this version by " + row.pinnedBy();
        String coord = row.name() + "@" + row.version();
        List<String> askers = new ArrayList<>();
        for (Lockfile.Artifact a : now.artifacts()) {
            if (a.deps().contains(coord)) askers.add(a.moduleGroup() + ":" + a.moduleArtifact() + " " + a.version());
        }
        if (askers.isEmpty()) return "the manifest asks for this version";
        int shown = Math.min(3, askers.size());
        return "what " + String.join(", ", askers.subList(0, shown))
                + (askers.size() > shown ? " and " + (askers.size() - shown) + " more" : "")
                + (askers.size() == 1 ? " depends on" : " depend on")
                + "; nothing kept the old version";
    }
}
