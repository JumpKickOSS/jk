// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.InstalledRelease;
import cc.jumpkick.repo.M2Dirs;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;

/**
 * The verb {@code uninstall}, which {@code jk release --undo} sends: each member's jar, POM and
 * library pair at the version its manifest declares taken back out of the Maven local repository
 * by jk's {@link InstalledRelease#withdraw}, only where {@code jk install} wrote them and they
 * still hold its bytes (its install memo); a slot jk did not write is left and named. No compile:
 * the action reads nothing of the build.
 */
final class Uninstall {

    static final String VERB = "uninstall";

    private Uninstall() {}

    static Map<String, Object> plan(Map<String, Object> p, Members members, String code) throws Exception {
        List<Object> actions = new ArrayList<>();
        Path m2 = M2Dirs.localRepository();
        for (Map<String, Object> in : J.maps(p, "members")) {
            String id = J.str(in, "member", ".");
            Path dir = Path.of(J.str(in, "dir", ".")).toAbsolutePath().normalize();
            Members.Member m = members.require(id, dir);
            Map<String, Object> coord = J.obj("group", m.group(), "name", m.name(), "version", m.version());
            actions.add(J.obj(
                    "id",
                    Planner.prefix(m) + "java:uninstall",
                    "member",
                    m.id(),
                    "kind",
                    Shipping.KIND_INSTALL,
                    "label",
                    "uninstall " + m.group() + ":" + m.name() + ":" + m.version(),
                    "stage",
                    "publish",
                    "inputs",
                    J.list(),
                    "outputs",
                    J.list(),
                    "key",
                    Planner.key(code, "op", "uninstall", "m2", m2.toString()),
                    "cacheable",
                    false,
                    "run",
                    J.obj(
                            "worker",
                            J.obj(
                                    "pool",
                                    PackWorkerMain.POOL_JAVAC,
                                    "spec",
                                    J.obj("op", "uninstall", "coordinate", coord, "m2", m2.toString())))));
        }
        return J.obj("actions", actions, "diagnostics", J.list());
    }

    /** The worker's half: withdraw the coordinate from the Maven local repository. */
    static PackWorkerMain.Outcome run(PackWorkerMain.Exec x, Coordinate coord, Path m2) throws Exception {
        InstalledRelease.Withdrawn w = InstalledRelease.withdraw(JkStores.store(), m2, List.of(coord));
        for (Path left : w.foreign()) {
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity", "warning",
                                    "code", "java:uninstall-foreign",
                                    "message", "left " + left + ": jk install did not write what is there")));
        }
        x.event(
                "label",
                J.obj(
                        "text",
                        (w.removed().isEmpty() ? "nothing installed for " : "uninstalled ")
                                + coord.toGav()
                                + (w.removed().isEmpty()
                                        ? ""
                                        : " (" + w.removed().size() + " files) from " + m2)));
        return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
    }
}
