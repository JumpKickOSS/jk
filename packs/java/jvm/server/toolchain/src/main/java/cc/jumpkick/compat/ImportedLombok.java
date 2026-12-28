// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.Versions;
import java.util.List;
import java.util.Map;

/** A row for a build whose Lombok does not start in the javac jk compiles with when the build names no JDK. */
public final class ImportedLombok {

    private static final String LOMBOK = "org.projectlombok:lombok";

    /** The JDK jk compiles with unless told, and the first Lombok that runs in its javac. */
    private static final int JDK = 25;

    private static final String FIRST = "1.18.40";

    private ImportedLombok() {}

    /** {@code jdk} is the line the build names, 0 when it names none; {@code resolved} gives a managed one's version. */
    public static void tooOld(
            Map<Scope, List<Dependency>> deps, Map<String, String> resolved, int jdk, ImportReport.Builder report) {
        if (jdk > 0 && jdk < JDK) return;
        for (List<Dependency> declared : deps.values()) {
            for (Dependency d : declared) {
                if (!d.module().equals(LOMBOK)) continue;
                String version = !d.isPlatformManaged() && d.version() instanceof VersionSelector.Exact pin
                        ? pin.version()
                        : resolved.get(LOMBOK);
                if (version == null || Versions.compare(version, FIRST) >= 0) continue;
                report.warning("Lombok " + version + " does not run in the javac of JDK " + JDK
                        + ", which JumpKick compiles with here: write " + LOMBOK + " " + FIRST
                        + " or later, or name an older JDK in [java] jdk");
                return;
            }
        }
    }
}
