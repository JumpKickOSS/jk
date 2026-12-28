// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.resolver.JupiterLine;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/** A row for a build whose tests are on a JUnit older than jk's test runner: they compile, and do not run. */
public final class ImportedJUnit {

    private ImportedJUnit() {}

    /** The BOM that manages both of JUnit's groups at one release. */
    private static final String BOM = "org.junit:junit-bom";

    /**
     * Judges the version each JUnit dependency has: its own, or for one a BOM manages what the build
     * resolved it to ({@code resolved}, module to version), else its declared {@code junit-bom}'s. One
     * managed at a version the import does not know is not judged: the lock resolves it, and
     * the run says when it is too old.
     */
    public static void tooOld(
            Map<Scope, List<Dependency>> deps, Map<String, String> resolved, ImportReport.Builder report) {
        String bom = bomVersion(deps);
        Set<String> old = new TreeSet<>();
        for (Map.Entry<Scope, List<Dependency>> declared : deps.entrySet()) {
            for (Dependency d : declared.getValue()) {
                String managed = !d.isPlatformManaged() ? null : managed(d.module(), resolved, bom);
                if (d.isPlatformManaged() && managed == null) continue;
                Dependency judged = managed == null ? d : d.withVersion(VersionSelector.parse("=" + managed));
                if (JupiterLine.tooOld(judged))
                    old.add(d.module() + " " + (managed == null ? d.version().raw() : managed));
            }
        }
        if (old.isEmpty()) return;
        report.warning(String.join(", ", old) + ": jk test needs JUnit Jupiter " + JupiterLine.OLDEST
                + " or later; raise it before the tests can run");
    }

    private static @Nullable String managed(String module, Map<String, String> resolved, @Nullable String bom) {
        String known = resolved.get(module);
        if (known != null || bom == null) return known;
        if (module.startsWith("org.junit.jupiter:")) return bom;
        return module.startsWith("org.junit.platform:") ? JupiterLine.platformVersion(bom) : null;
    }

    private static @Nullable String bomVersion(Map<Scope, List<Dependency>> deps) {
        for (Dependency d : deps.getOrDefault(Scope.PLATFORM, List.of())) {
            if (d.module().equals(BOM) && d.version() instanceof VersionSelector.Exact v) return v.version();
        }
        return null;
    }
}
