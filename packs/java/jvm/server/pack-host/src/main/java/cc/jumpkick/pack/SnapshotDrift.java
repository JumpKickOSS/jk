// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The snapshots installed on this machine since the lock was written ({@code jk install}, {@code mvn
 * install}). The lock is what a build uses, so it goes on with the bytes it pins; that the Maven
 * local repository now holds others under the same version is said, or an edit to a library seems
 * to do nothing.
 */
final class SnapshotDrift {

    private SnapshotDrift() {}

    /**
     * The warning naming each snapshot row of {@code locks} whose file in {@code repository} is not
     * the one its row pins, or null. Each such file is added to {@code reads} (the answer's
     * PlanReads), there or not, so jkd's plan cache costs an unchanged one a stat and asks again
     * after an install.
     */
    static @Nullable Map<String, Object> of(Path repository, Collection<Lockfile> locks, Map<String, Object> reads)
            throws IOException {
        Map<Path, Lockfile.Artifact> rows = new LinkedHashMap<>();
        for (Lockfile lock : locks) {
            for (Lockfile.Artifact row : lock.artifacts()) {
                if (row.checksumHex() == null || !Versions.isNonUniqueSnapshot(row.version())) continue;
                Path dir = RowFile.dirIn(repository, row);
                rows.putIfAbsent(
                        dir.resolve(RowFile.of(row).name()).toAbsolutePath().normalize(), row);
            }
        }
        if (rows.isEmpty()) return null;
        List<Object> files = new ArrayList<>(J.strs(reads, "files"));
        Map<String, Object> digests = J.obj();
        TreeSet<String> drifted = new TreeSet<>();
        for (Map.Entry<Path, Lockfile.Artifact> e : rows.entrySet()) {
            Path file = e.getKey();
            Lockfile.Artifact row = e.getValue();
            files.add(file.toString());
            if (!Files.exists(file)) continue;
            String held;
            try {
                held = Resolutions.digestOf(file);
            } catch (NoSuchFileException removed) {
                continue; // an install replaces it now: the stamp jkd takes next sees that
            }
            digests.put(file.toString(), "sha256:" + held);
            if (!held.equalsIgnoreCase(row.checksumHex()))
                drifted.add(row.moduleGroup() + ":" + row.moduleArtifact() + ":" + row.version());
        }
        reads.put("files", files);
        reads.put("digests", digests);
        if (drifted.isEmpty()) return null;
        List<String> all = List.copyOf(drifted);
        return J.obj(
                "severity",
                "warning",
                "code",
                "java:snapshot",
                "message",
                Resolutions.some(all, 3) + (all.size() == 1 ? " was" : " were")
                        + " installed on this machine again since jk-lock.toml was written; the locked "
                        + (all.size() == 1 ? "build is" : "builds are")
                        + " used until you run `jk lock`",
                "data",
                J.obj("packages", new ArrayList<Object>(all)));
    }
}
