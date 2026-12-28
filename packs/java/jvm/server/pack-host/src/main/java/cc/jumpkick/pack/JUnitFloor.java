// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.resolver.JupiterLine;
import cc.jumpkick.version.Versions;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * A module whose class path has a JUnit older than jk's test runner is written to: said when its
 * dependencies are known, by the import and by the plan that would run the tests, and not after the
 * compile by the test JVM that cannot start.
 */
final class JUnitFloor {

    private JUnitFloor() {}

    private static final String PLATFORM = "org.junit.platform:junit-platform-engine";

    /** What to say of the module {@code name} on the tests' packages {@code tests}; null when jk runs them. */
    static @Nullable String tooOld(String name, List<Resolutions.Pkg> tests) {
        for (Resolutions.Pkg p : tests) if (p.id().equals("maven:" + PLATFORM)) return tooOld(name, p.version());
        return null;
    }

    /**
     * As above, of an imported module that solves to {@code lock}. One without tests, or that names
     * its JUnit itself, which the import has judged, has nothing to say.
     */
    static @Nullable String imported(Members.Member m, Lockfile lock) {
        if (CaseLaunches.testSources(m) == 0
                || m.build().dependencies().of(Scope.TEST).stream()
                        .anyMatch(d -> d.group().startsWith("org.junit"))) return null;
        return tooOld(m.name(), platform(lock));
    }

    private static @Nullable String tooOld(String name, @Nullable String platform) {
        String oldest = JupiterLine.platformVersion(JupiterLine.OLDEST + ".0");
        if (platform == null || Versions.compare(platform, oldest) >= 0) return null;
        return name + ": jk test cannot run these tests: they are on JUnit Platform " + platform
                + ", and jk needs JUnit Jupiter " + JupiterLine.OLDEST + " (Platform 1.8) or later, which Spring Boot"
                + " manages from 2.6. Declare a newer one: junit-jupiter = \"5.8.2\" in [java.test-dependencies]";
    }

    /** The JUnit Platform that {@code lock} holds, null for none. */
    private static @Nullable String platform(Lockfile lock) {
        for (Lockfile.Artifact row : lock.artifacts()) {
            if (PLATFORM.equals(row.moduleGroup() + ":" + row.moduleArtifact())) return row.version();
        }
        return null;
    }
}
