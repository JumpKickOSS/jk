// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.Versions;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/** A row for a build whose Lombok does not start in the javac jk compiles with whatever JDK the build names. */
public final class ImportedLombok {

    private static final String LOMBOK = "org.projectlombok:lombok";

    /** The JDK whose javac jk compiles with, whatever [java] jdk names, and the first Lombok that runs in its javac. */
    private static final int JDK = 25;

    private static final String FIRST = "1.18.40";

    private ImportedLombok() {}

    /** {@code resolved} gives a managed one's version. */
    public static void tooOld(
            Map<Scope, List<Dependency>> deps, Map<String, String> resolved, ImportReport.Builder report) {
        for (List<Dependency> declared : deps.values()) {
            for (Dependency d : declared) {
                if (!d.module().equals(LOMBOK)) continue;
                String version = !d.isPlatformManaged() && d.version() instanceof VersionSelector.Exact pin
                        ? pin.version()
                        : resolved.get(LOMBOK);
                String row = version == null ? null : tooOld(version);
                if (row == null) continue;
                report.warning(row);
                return;
            }
        }
    }

    /** The row for a Lombok at {@code version}; null when it runs. */
    public static @Nullable String tooOld(String version) {
        if (Versions.compare(version, FIRST) >= 0) return null;
        return "Lombok " + version + " does not run in the javac of JDK " + JDK
                + ", which JumpKick compiles with whatever [java] jdk names: write " + LOMBOK + " " + FIRST
                + " or later";
    }
}
