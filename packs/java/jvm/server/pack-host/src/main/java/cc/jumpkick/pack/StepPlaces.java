// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.repo.M2Dirs;
import cc.jumpkick.runtime.TaskDecl;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/**
 * The places a step's {@code location} input ({@code In.location()}) stands for: this checkout, jk's
 * stores and the step's tools on this machine. Any file such a step was handed lies below one of
 * them, so an output that names those files by absolute path is replayed only where every one of
 * them is where it was.
 */
final class StepPlaces {

    private StepPlaces() {}

    /** The input as a plugin declares it. */
    static final String INPUT = "location";

    /**
     * Adds to {@code keyed} the places of {@code step}, if it reads them: those of the member at
     * {@code dir} in the workspace at {@code root}, and of {@code tools}.
     */
    static void into(TaskDecl step, Path root, Path dir, Map<String, Object> tools, List<String> keyed) {
        if (!step.inputs().contains(INPUT)) return;
        List<String> places = new ArrayList<>();
        for (Path p : List.of(
                root, dir, JkDirs.home(), JkDirs.store(), JkDirs.cache(), JkDirs.state(), M2Dirs.localRepository())) {
            places.add(p.toAbsolutePath().normalize().toString());
        }
        new TreeMap<>(tools).forEach((name, path) -> places.add(name + "=" + path));
        keyed.add(INPUT + "=" + String.join("|", places));
    }
}
