// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import cc.jumpkick.resolver.JupiterLine;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;

/** A row for a build whose tests are on a JUnit older than jk's test runner: they compile, and do not run. */
public final class ImportedJUnit {

    private ImportedJUnit() {}

    public static void tooOld(Map<Scope, List<Dependency>> deps, ImportReport.Builder report) {
        Set<String> old = new TreeSet<>();
        for (List<Dependency> declared : deps.values()) {
            for (Dependency d : declared) {
                if (JupiterLine.tooOld(d))
                    old.add(d.module() + " " + d.version().raw());
            }
        }
        if (old.isEmpty()) return;
        report.warning(String.join(", ", old) + ": jk test needs JUnit Jupiter " + JupiterLine.OLDEST
                + " or later; raise it before the tests can run");
    }
}
